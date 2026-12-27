package main

import (
	"context"
	"encoding/json"
	"errors"
	"evalcircuit/internal/audit"
	"evalcircuit/internal/eval"
	"evalcircuit/ui"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path"
	"strings"
	"sync"
	"time"
)

const (
	maxParallelRuns      = 4
	maxRunBytes          = 4 << 20
	maxRunTime           = 50 * time.Second // Less than the write timeout, so the caller gets an answer.
	anonymousLogsPerMin  = 60
	minBearerTokenLength = 16
)

type serveOptions struct {
	Listen         string
	UIDir          string
	AuthTokenEnv   string
	RBACConfigPath string
	AuditLogPath   string
	AllowUnauth    bool
	AllowedHosts   []string
	AllowedOrigins []string
}

type serveConfig struct {
	Listen         string
	UIDir          string
	AuthToken      string
	Authorizer     *Authorizer
	AuditLogger    *audit.Logger
	AllowedHosts   map[string]bool
	AllowedOrigins map[string]bool
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func buildServeConfig(listen, uiDir, authTokenEnv string, allowUnauth bool, allowedHosts, allowedOrigins []string) (serveConfig, error) {
	return buildServeConfigWithOptions(serveOptions{
		Listen:         listen,
		UIDir:          uiDir,
		AuthTokenEnv:   authTokenEnv,
		AllowUnauth:    allowUnauth,
		AllowedHosts:   allowedHosts,
		AllowedOrigins: allowedOrigins,
	})
}

func buildServeConfigWithOptions(opt serveOptions) (serveConfig, error) {
	host, port, err := net.SplitHostPort(opt.Listen)
	if err != nil || port == "" {
		return serveConfig{}, fmt.Errorf("invalid --listen address %q: expected host:port", opt.Listen)
	}

	if opt.AuthTokenEnv != "" && opt.RBACConfigPath != "" {
		return serveConfig{}, fmt.Errorf("specify either --auth-token-env or --rbac-config, not both")
	}

	var token string
	var authz *Authorizer
	if opt.RBACConfigPath != "" {
		authz, err = LoadRBACConfig(opt.RBACConfigPath, os.Getenv)
		if err != nil {
			return serveConfig{}, err
		}
	} else if opt.AuthTokenEnv != "" {
		token = os.Getenv(opt.AuthTokenEnv)
		if token == "" {
			return serveConfig{}, fmt.Errorf("auth token env var %s is empty or unset", opt.AuthTokenEnv)
		}
		if err := checkTokenLength(opt.AuthTokenEnv, token); err != nil {
			return serveConfig{}, err
		}
		authz = NewSingleTokenAuthorizer(token)
	}

	if !isLoopbackHost(host) && !authz.Enabled() && !opt.AllowUnauth {
		return serveConfig{}, fmt.Errorf("refusing to bind non-loopback address %q without --auth-token-env or --rbac-config (or explicit --allow-unauthenticated-bind)", opt.Listen)
	}

	var auditLogger *audit.Logger
	if opt.AuditLogPath != "" {
		auditLogger, err = audit.Open(opt.AuditLogPath)
		if err != nil {
			return serveConfig{}, err
		}
	}

	hosts := map[string]bool{}
	origins := map[string]bool{}
	if len(opt.AllowedHosts) > 0 {
		for _, h := range opt.AllowedHosts {
			hosts[strings.ToLower(h)] = true
		}
	} else if isLoopbackHost(host) {
		hosts["127.0.0.1:"+port] = true
		hosts["localhost:"+port] = true
		hosts["[::1]:"+port] = true
	} else {
		hosts[strings.ToLower(opt.Listen)] = true
	}

	if len(opt.AllowedOrigins) > 0 {
		for _, o := range opt.AllowedOrigins {
			origins[strings.TrimRight(strings.ToLower(o), "/")] = true
		}
	} else {
		for h := range hosts {
			origins["http://"+h] = true
		}
	}

	return serveConfig{
		Listen:         opt.Listen,
		UIDir:          opt.UIDir,
		AuthToken:      token,
		Authorizer:     authz,
		AuditLogger:    auditLogger,
		AllowedHosts:   hosts,
		AllowedOrigins: origins,
	}, nil
}

// noDirListingFS wraps http.FileSystem to block directory listings on folders lacking index.html.
type noDirListingFS struct {
	root http.FileSystem
}

func (n noDirListingFS) Open(name string) (http.File, error) {
	f, err := n.root.Open(name)
	if err != nil {
		return nil, err
	}
	stat, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if stat.IsDir() {
		indexPath := path.Join(name, "index.html")
		idx, err := n.root.Open(indexPath)
		if err != nil {
			_ = f.Close()
			return nil, fs.ErrNotExist
		}
		_ = idx.Close()
	}
	return f, nil
}

// dashboardFiles is the folder asked for, or the dashboard inside the program when none is.
func dashboardFiles(dir string) http.FileSystem {
	if dir == "" && ui.Files != nil {
		return http.FS(ui.Files)
	}
	return http.Dir(dir)
}

// anonymousAudit records refused callers without letting them fill the disk:
// past the limit they are counted, and the count goes in the next entry.
type anonymousAudit struct {
	log     *audit.Logger
	now     func() time.Time
	mu      sync.Mutex
	start   time.Time
	written int
	skipped int
}

func (a *anonymousAudit) deny(action, reason string) {
	if a.log == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if now := a.now(); now.Sub(a.start) >= time.Minute {
		a.start, a.written = now, 0
	}
	if a.written >= anonymousLogsPerMin {
		a.skipped++
		return
	}
	a.written++
	details := map[string]any{"reason": reason}
	if a.skipped > 0 {
		details["not_recorded_before"] = a.skipped
		a.skipped = 0
	}
	recordAuditBestEffort(a.log, audit.Event{Actor: "anonymous", Action: action, Outcome: "deny", Details: details})
}

func recordAuditBestEffort(l *audit.Logger, ev audit.Event) {
	if l == nil {
		return
	}
	if _, err := l.Append(ev); err != nil {
		fmt.Fprintf(os.Stderr, "audit log append error: %v\n", err)
	}
}

func newDashboardHandler(cfg serveConfig) http.Handler {
	authz := cfg.Authorizer
	if authz == nil && cfg.AuthToken != "" {
		authz = NewSingleTokenAuthorizer(cfg.AuthToken)
	}

	anonymous := &anonymousAudit{log: cfg.AuditLogger, now: time.Now}
	running := make(chan struct{}, maxParallelRuns)

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	mux.Handle("/", http.FileServer(noDirListingFS{root: dashboardFiles(cfg.UIDir)}))

	mux.HandleFunc("/api/audit/verify", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		principal, ok := authz.Authenticate(r.Header.Get("Authorization"))
		if !ok {
			anonymous.deny("api.audit_verify", "unauthorized")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if !principal.Role.CanVerifyAudit() {
			recordAuditBestEffort(cfg.AuditLogger, audit.Event{
				Actor:   principal.ID,
				Role:    string(principal.Role),
				Action:  "api.audit_verify",
				Outcome: "deny",
				Details: map[string]any{"reason": "insufficient_role"},
			})
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if cfg.AuditLogger == nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"audit log not configured"}`))
			return
		}
		res, err := audit.VerifyFile(cfg.AuditLogger.Path())
		w.Header().Set("Content-Type", "application/json")
		if err != nil || !res.Valid {
			w.WriteHeader(http.StatusConflict)
		}
		_ = json.NewEncoder(w).Encode(res)
	})

	// Tells the panel who it is talking as. It asks for nothing and reveals nothing without a valid token.
	mux.HandleFunc("/api/session", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var session struct {
			Access string `json:"access"`
			Role   Role   `json:"role,omitempty"`
			CanRun bool   `json:"can_run"`
		}
		switch header := r.Header.Get("Authorization"); {
		case !authz.Enabled():
			session.Access, session.CanRun = "open", true
		case header == "":
			session.Access = "token"
		default:
			principal, ok := authz.Authenticate(header)
			if !ok {
				anonymous.deny("api.session", "unauthorized")
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			session.Access, session.Role, session.CanRun = "token", principal.Role, principal.Role.CanRun()
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(session)
	})

	mux.HandleFunc("/api/run", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		origin := strings.TrimRight(strings.ToLower(r.Header.Get("Origin")), "/")
		if origin == "" || !cfg.AllowedOrigins[origin] {
			anonymous.deny("api.run", "origin_not_allowed")
			http.Error(w, "allowed origin required", http.StatusForbidden)
			return
		}
		principal, ok := authz.Authenticate(r.Header.Get("Authorization"))
		if !ok {
			anonymous.deny("api.run", "unauthorized")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if !principal.Role.CanRun() {
			recordAuditBestEffort(cfg.AuditLogger, audit.Event{
				Actor:   principal.ID,
				Role:    string(principal.Role),
				Action:  "api.run",
				Outcome: "deny",
				Details: map[string]any{"reason": "insufficient_role"},
			})
			http.Error(w, fmt.Sprintf("forbidden: role %s cannot execute evaluations", principal.Role), http.StatusForbidden)
			return
		}
		ct := strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("Content-Type"), ";")[0]))
		if ct != "application/json" {
			http.Error(w, "Content-Type must be application/json", http.StatusUnsupportedMediaType)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxRunBytes)
		var arg struct {
			Suite    eval.Suite   `json:"suite"`
			Split    string       `json:"split"`
			Baseline *eval.Report `json:"baseline,omitempty"`
		}
		if err := eval.Decode(r.Body, &arg); err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				http.Error(w, "test larger than 4 MB; use the CLI", http.StatusRequestEntityTooLarge)
				return
			}
			http.Error(w, "invalid JSON", http.StatusBadRequest)
			return
		}
		for _, v := range arg.Suite.Variants {
			if v.Provider != "replay" {
				http.Error(w, "dashboard allows replay variants only; use CLI for live API calls", http.StatusBadRequest)
				return
			}
		}
		if arg.Suite.Judge != nil {
			http.Error(w, "dashboard cannot call external LLM judge endpoints; use CLI for judge runs", http.StatusBadRequest)
			return
		}
		if len(arg.Suite.Cases)*len(arg.Suite.Variants)*arg.Suite.Repeats > 5000 {
			http.Error(w, "max 5000 trials in dashboard", http.StatusBadRequest)
			return
		}
		select {
		case running <- struct{}{}:
			defer func() { <-running }()
		default:
			w.Header().Set("Retry-After", "5")
			http.Error(w, "too many tests running, try again in a few seconds", http.StatusServiceUnavailable)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), maxRunTime)
		defer cancel()
		report, err := eval.Run(ctx, arg.Suite, eval.Options{
			Split:    arg.Split,
			Baseline: arg.Baseline,
		})
		if err != nil {
			recordAuditBestEffort(cfg.AuditLogger, audit.Event{
				Actor:    principal.ID,
				Role:     string(principal.Role),
				Action:   "api.run",
				Resource: arg.Suite.Name,
				Outcome:  "error",
				Details:  map[string]any{"split": arg.Split, "error_kind": string(eval.ErrorKindOf(err))},
			})
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if cfg.AuditLogger != nil {
			outcome := "pass"
			if !report.GatePassed {
				outcome = "blocked"
			}
			if _, aerr := cfg.AuditLogger.Append(audit.Event{
				Actor:    principal.ID,
				Role:     string(principal.Role),
				Action:   "api.run",
				Resource: report.Suite,
				Outcome:  outcome,
				Details: map[string]any{
					"split":        report.Split,
					"gate_passed":  report.GatePassed,
					"failure_kind": string(report.FailureKind),
					"dataset_hash": report.DatasetHash,
					"policy_hash":  report.PolicyHash,
				},
			}); aerr != nil {
				http.Error(w, "audit logging failed", http.StatusInternalServerError)
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(report)
	})

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			if !cfg.AllowedHosts[strings.ToLower(r.Host)] {
				http.Error(w, "host not allowed", http.StatusForbidden)
				return
			}
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		mux.ServeHTTP(w, r)
	})
}
