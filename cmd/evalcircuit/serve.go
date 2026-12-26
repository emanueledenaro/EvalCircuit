package main

import (
	"crypto/subtle"
	"encoding/json"
	"evalcircuit/internal/eval"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path"
	"strings"
)

type serveConfig struct {
	Listen         string
	UIDir          string
	AuthToken      string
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
	host, port, err := net.SplitHostPort(listen)
	if err != nil || port == "" {
		return serveConfig{}, fmt.Errorf("invalid --listen address %q: expected host:port", listen)
	}

	var token string
	if authTokenEnv != "" {
		token = os.Getenv(authTokenEnv)
		if token == "" {
			return serveConfig{}, fmt.Errorf("auth token env var %s is empty or unset", authTokenEnv)
		}
	}

	if !isLoopbackHost(host) && token == "" && !allowUnauth {
		return serveConfig{}, fmt.Errorf("refusing to bind non-loopback address %q without --auth-token-env (or explicit --allow-unauthenticated-bind)", listen)
	}

	hosts := map[string]bool{}
	origins := map[string]bool{}
	if len(allowedHosts) > 0 {
		for _, h := range allowedHosts {
			hosts[strings.ToLower(h)] = true
		}
	} else if isLoopbackHost(host) {
		hosts["127.0.0.1:"+port] = true
		hosts["localhost:"+port] = true
		hosts["[::1]:"+port] = true
	} else {
		hosts[strings.ToLower(listen)] = true
	}

	if len(allowedOrigins) > 0 {
		for _, o := range allowedOrigins {
			origins[strings.TrimRight(strings.ToLower(o), "/")] = true
		}
	} else {
		for h := range hosts {
			origins["http://"+h] = true
		}
	}

	return serveConfig{
		Listen:         listen,
		UIDir:          uiDir,
		AuthToken:      token,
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

func newDashboardHandler(cfg serveConfig) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	mux.Handle("/", http.FileServer(noDirListingFS{root: http.Dir(cfg.UIDir)}))
	mux.HandleFunc("/api/run", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		origin := strings.TrimRight(strings.ToLower(r.Header.Get("Origin")), "/")
		if origin == "" || !cfg.AllowedOrigins[origin] {
			http.Error(w, "allowed origin required", http.StatusForbidden)
			return
		}
		if cfg.AuthToken != "" {
			got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			if !ok || subtle.ConstantTimeCompare([]byte(got), []byte(cfg.AuthToken)) != 1 {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
		}
		ct := strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("Content-Type"), ";")[0]))
		if ct != "application/json" {
			http.Error(w, "Content-Type must be application/json", http.StatusUnsupportedMediaType)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 4<<20)
		var arg struct {
			Suite    eval.Suite   `json:"suite"`
			Split    string       `json:"split"`
			Baseline *eval.Report `json:"baseline,omitempty"`
		}
		if err := eval.Decode(r.Body, &arg); err != nil {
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
		report, err := eval.Run(r.Context(), arg.Suite, eval.Options{
			Split:    arg.Split,
			Baseline: arg.Baseline,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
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
