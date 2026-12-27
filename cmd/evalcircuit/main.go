package main

import (
	"context"
	"encoding/json"
	"evalcircuit/internal/audit"
	"evalcircuit/internal/eval"
	"evalcircuit/internal/mcpserver"
	"evalcircuit/internal/netsec"
	"evalcircuit/internal/store"
	"evalcircuit/internal/telemetry"
	"evalcircuit/ui"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type stringSliceFlag []string

func (f *stringSliceFlag) String() string { return strings.Join(*f, ",") }
func (f *stringSliceFlag) Set(val string) error {
	for _, part := range strings.Split(val, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			*f = append(*f, part)
		}
	}
	return nil
}

func readJSONFile(path string, dst any) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return eval.Decode(f, dst)
}

func writeJSONFile(path string, data any) error {
	b, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	if path == "-" {
		_, err = os.Stdout.Write(b)
		return err
	}
	return os.WriteFile(path, b, 0600)
}

func main() { os.Exit(execute(os.Args[1:])) }

func execute(args []string) int {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: evalcircuit validate | check-dataset | run | serve | batch | calibrate | history | drift | audit-verify | mcp | version")
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch args[0] {
	case "validate":
		return cmdValidate(args[1:])
	case "check-dataset":
		return cmdCheckDataset(args[1:])
	case "run":
		return cmdRun(ctx, args[1:])
	case "batch":
		return cmdBatch(args[1:])
	case "calibrate":
		return cmdCalibrate(args[1:])
	case "history":
		return cmdHistory(args[1:])
	case "drift":
		return cmdDrift(args[1:])
	case "audit-verify":
		return cmdAuditVerify(args[1:])
	case "mcp":
		return cmdMCP(ctx, args[1:])
	case "version", "--version":
		fmt.Println("evalcircuit " + eval.Version)
		return 0
	case "serve":
		return cmdServe(ctx, args[1:])
	default:
		fmt.Fprintf(os.Stderr, "unsupported command: %s\n", args[0])
		return 1
	}
}

func failCLI(err error) int {
	fmt.Fprintln(os.Stderr, err)
	return 1
}

func loadValidatedSuite(path string) (eval.Suite, error) {
	var s eval.Suite
	if err := readJSONFile(path, &s); err != nil {
		return s, err
	}
	if err := eval.Valid(s); err != nil {
		return s, err
	}
	return s, nil
}

func cmdValidate(args []string) int {
	fs := flag.NewFlagSet("validate", flag.ContinueOnError)
	config := fs.String("config", "examples/orders.json", "suite JSON path")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if _, err := loadValidatedSuite(*config); err != nil {
		return failCLI(err)
	}
	fmt.Println("Suite valid")
	return 0
}

func cmdBatch(args []string) int {
	fs := flag.NewFlagSet("batch", flag.ContinueOnError)
	config := fs.String("config", "examples/orders.json", "suite JSON path")
	split := fs.String("split", "holdout", "dev, holdout, all, live")
	variant := fs.String("variant", "", "only one variant")
	out := fs.String("out", "-", "output path")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	s, err := loadValidatedSuite(*config)
	if err != nil {
		return failCLI(err)
	}
	payload, err := eval.BatchPayload(s, *split, *variant)
	if err != nil {
		return failCLI(err)
	}
	if err := writeJSONFile(*out, payload); err != nil {
		return failCLI(err)
	}
	return 0
}

func cmdCalibrate(args []string) int {
	fs := flag.NewFlagSet("calibrate", flag.ContinueOnError)
	reportPath := fs.String("report", "", "existing report JSON for judge calibration")
	judgeID := fs.String("judge", "", "judge grader ID for calibration")
	reviewsPath := fs.String("reviews", "", "human review labels JSON")
	out := fs.String("out", "-", "output path")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if *reportPath == "" || *judgeID == "" || *reviewsPath == "" {
		return failCLI(fmt.Errorf("--report, --judge, and --reviews are required"))
	}
	var report eval.Report
	var labels map[string]eval.Review
	if err := readJSONFile(*reportPath, &report); err != nil {
		return failCLI(err)
	}
	if err := readJSONFile(*reviewsPath, &labels); err != nil {
		return failCLI(err)
	}
	cal, err := eval.Calibrate(report, *judgeID, labels)
	if err != nil {
		return failCLI(err)
	}
	if err := writeJSONFile(*out, cal); err != nil {
		return failCLI(err)
	}
	return 0
}

func cmdMCP(ctx context.Context, args []string) int {
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	dir := fs.String("dir", "", "the only folder where the assistant can read and save .json files; none by default")
	allow := fs.Bool("allow-network", false, "let the assistant run tests on real models, which costs money")
	maxBudget := fs.Float64("max-budget-usd", 0, "maximum spend in USD for as long as the server runs; required with --allow-network")
	var models stringSliceFlag
	fs.Var(&models, "model", "allowed model with its price, <model>=<input>/<output> in USD per million tokens (repeatable); required with --allow-network")
	network := addNetworkFlags(fs)
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if fs.NArg() > 0 {
		return failCLI(fmt.Errorf("unexpected argument %q", fs.Arg(0)))
	}
	cfg := mcpserver.Config{Dir: *dir}
	if *allow {
		prices, err := mcpserver.ParseModelPrices(models)
		if err != nil {
			return failCLI(err)
		}
		// The assistant writes the suite, so it chooses the address. A key has to name the only one it can reach.
		for _, binding := range network.bindKeys {
			if ref, _, _ := strings.Cut(binding, "="); !strings.Contains(ref, "@") {
				return failCLI(fmt.Errorf("--bind-key %q needs the address it is for: <name>@<host>=<ENV_VAR>", binding))
			}
		}
		policy, credentials, err := network.build()
		if err != nil {
			return failCLI(err)
		}
		cfg.Live = &mcpserver.LiveConfig{Policy: policy, Credentials: credentials, Models: prices, BudgetUSD: *maxBudget}
	} else if len(models) > 0 || *maxBudget != 0 {
		return failCLI(fmt.Errorf("--model and --max-budget-usd need --allow-network"))
	}
	if err := mcpserver.Serve(ctx, cfg); err != nil && ctx.Err() == nil {
		return failCLI(err)
	}
	return 0
}

// networkFlags are the destinations and credentials a person authorizes. The
// run and mcp commands share them, so both follow the same rules.
type networkFlags struct {
	hosts, cidrs, bindKeys                                 stringSliceFlag
	officialAnthropic, loopback, privateNet, insecureLocal *bool
}

func addNetworkFlags(fs *flag.FlagSet) *networkFlags {
	n := &networkFlags{}
	fs.Var(&n.hosts, "allow-host", "authorized target host[:port] (repeatable or comma-separated)")
	fs.Var(&n.cidrs, "allow-cidr", "explicitly authorized IP CIDR (repeatable or comma-separated)")
	fs.Var(&n.bindKeys, "bind-key", "explicit credential binding <ref>[@<host[:port]>]=<ENV_VAR> (repeatable)")
	n.officialAnthropic = fs.Bool("allow-official-anthropic", false, "explicitly allow official https://api.anthropic.com/v1/messages")
	n.loopback = fs.Bool("allow-loopback", false, "explicitly allow loopback destinations")
	n.privateNet = fs.Bool("allow-private-net", false, "explicitly allow private RFC1918/ULA destinations")
	n.insecureLocal = fs.Bool("allow-insecure-http-loopback", false, "explicitly allow plaintext HTTP on loopback")
	return n
}

func (n *networkFlags) build() (netsec.NetworkPolicy, netsec.CredentialResolver, error) {
	cidrs, err := netsec.ParseCIDRs(n.cidrs)
	if err != nil {
		return nil, nil, err
	}
	bindings, err := netsec.ParseCredentialBindings(n.bindKeys)
	if err != nil {
		return nil, nil, err
	}
	policy, err := netsec.NewPolicy(netsec.PolicyConfig{
		AllowHosts:                n.hosts,
		AllowOfficialAnthropic:    *n.officialAnthropic,
		AllowLoopback:             *n.loopback,
		AllowPrivateNet:           *n.privateNet,
		AllowCIDRs:                cidrs,
		AllowInsecureHTTPLoopback: *n.insecureLocal,
	})
	if err != nil {
		return nil, nil, err
	}
	return policy, netsec.NewEnvCredentialResolver(policy, bindings, os.Getenv), nil
}

func cmdRun(ctx context.Context, args []string) int {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	config := fs.String("config", "examples/orders.json", "suite JSON path")
	out := fs.String("out", "-", "report output path")
	split := fs.String("split", "holdout", "dev, holdout, all, live")
	variant := fs.String("variant", "", "only one variant")
	allow := fs.Bool("allow-network", false, "allow actual network/paid API calls")
	data := fs.Bool("include-data", false, "include raw outputs and judge reasons")
	baseline := fs.String("baseline", "", "previous approved report JSON")
	reviews := fs.String("reviews", "", "human review JSON")
	batchResults := fs.String("batch-results", "", "import official Messages batch JSONL results")
	requireReal := fs.Bool("require-real", false, "reject replay and batch imports for release gate")
	sample := fs.Int("sample", 0, "deterministic sample size, 0 all")
	seed := fs.String("seed", "42", "sample seed")
	maxRetries := fs.Int("max-retries", 2, "bounded retries (0-10) on HTTP 429/502/503/504")
	maxBudget := fs.String("max-budget-usd", "", "optional maximum spend cap in USD")
	signKeyEnv := fs.String("sign-key-env", "", "optional env var holding HMAC key to sign output report")
	baselineKeyEnv := fs.String("baseline-key-env", "", "optional env var holding HMAC key to verify baseline report")
	requireSigned := fs.Bool("require-signed-baseline", false, "reject unsigned baseline reports")
	allowUnsignedBaseline := fs.Bool("allow-unsigned-baseline", false, "explicitly allow unsigned baseline with --require-real")
	storeDir := fs.String("store-dir", "", "optional local store directory for run history and dataset versioning")
	otelOut := fs.String("otel-out", "", "optional path to write redacted OpenTelemetry OTLP/JSON spans and metrics")
	auditLogPath := fs.String("audit-log", "", "optional path to tamper-evident JSONL audit log")

	failOnRegression := fs.Bool("fail-on-regression", false, "with --baseline, block when any case that was right is now wrong, even if the score is the same")
	summaryPath := fs.String("summary", "", "optional path to write the result as Markdown, for a pull request")
	summaryLang := fs.String("summary-lang", "en", "language of the summary: en, it")

	network := addNetworkFlags(fs)
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if !slices.Contains(eval.SummaryLanguages, *summaryLang) {
		return failCLI(fmt.Errorf("--summary-lang must be en or it"))
	}
	// A pull request has to say why there is no result, not only that there is none.
	failRun := func(err error) int {
		if *summaryPath != "" {
			if writeErr := os.WriteFile(*summaryPath, []byte(eval.SummaryOfError(err, *summaryLang)), 0600); writeErr != nil {
				fmt.Fprintln(os.Stderr, writeErr)
			}
		}
		return failCLI(err)
	}
	if *failOnRegression && *baseline == "" {
		return failRun(fmt.Errorf("--fail-on-regression needs --baseline"))
	}

	var auditLogger *audit.Logger
	if *auditLogPath != "" {
		var err error
		auditLogger, err = audit.Open(*auditLogPath)
		if err != nil {
			return failRun(err)
		}
	}

	if *maxRetries < 0 || *maxRetries > 10 {
		return failRun(fmt.Errorf("--max-retries must be between 0 and 10"))
	}

	s, err := loadValidatedSuite(*config)
	if err != nil {
		return failRun(err)
	}

	effectiveRequireSigned := *requireSigned
	if *requireReal {
		if *batchResults != "" {
			return failRun(fmt.Errorf("batch import cannot certify provenance; use a real-time release gate"))
		}
		if *network.insecureLocal {
			return failRun(fmt.Errorf("--allow-insecure-http-loopback is not allowed with --require-real"))
		}
		if *split != "holdout" || !*allow || *variant == "" || *baseline == "" {
			return failRun(fmt.Errorf("release gate requires --split holdout, --allow-network, --variant, and --baseline"))
		}
		if !*allowUnsignedBaseline {
			effectiveRequireSigned = true
		}
		for _, v := range s.Variants {
			if v.ID == *variant && v.Provider == "replay" {
				return failRun(fmt.Errorf("replay variant is not allowed for release gate"))
			}
		}
	}

	opt := eval.Options{
		Split:                 *split,
		Variant:               *variant,
		AllowNetwork:          *allow,
		IncludeData:           *data,
		Sample:                *sample,
		Seed:                  *seed,
		MaxRetries:            *maxRetries,
		RequireSignedBaseline: effectiveRequireSigned,
		FailOnRegression:      *failOnRegression,
	}

	if *maxBudget != "" {
		b, err := strconv.ParseFloat(*maxBudget, 64)
		if err != nil {
			return failRun(fmt.Errorf("invalid --max-budget-usd: %w", err))
		}
		opt.MaxBudgetUSD = &b
	}

	if *allow {
		policy, credentials, err := network.build()
		if err != nil {
			return failRun(err)
		}
		opt.NetworkPolicy = policy
		opt.Credentials = credentials
	}

	if *batchResults != "" {
		f, err := os.Open(*batchResults)
		if err != nil {
			return failRun(err)
		}
		opt.BatchResults, err = eval.ImportBatchResults(f, s)
		f.Close()
		if err != nil {
			return failRun(err)
		}
	}

	if *baseline != "" {
		opt.Baseline = &eval.Report{}
		if err := readJSONFile(*baseline, opt.Baseline); err != nil {
			return failRun(err)
		}
	}
	if *baselineKeyEnv != "" {
		val := os.Getenv(*baselineKeyEnv)
		if val == "" {
			return failRun(fmt.Errorf("baseline signing key env var %s is empty or unset", *baselineKeyEnv))
		}
		opt.BaselineHMACKey = []byte(val)
	} else if effectiveRequireSigned {
		return failRun(fmt.Errorf("signed baseline verification requires --baseline-key-env (or explicit --allow-unsigned-baseline)"))
	}

	if *reviews != "" {
		if err := readJSONFile(*reviews, &opt.Reviews); err != nil {
			return failRun(err)
		}
	}

	report, err := eval.Run(ctx, s, opt)
	if err != nil {
		if auditLogger != nil {
			recordAuditBestEffort(auditLogger, audit.Event{
				Actor:    cliActor(),
				Action:   "cli.run",
				Resource: s.Name,
				Outcome:  "error",
				Details:  map[string]any{"split": *split, "variant": *variant, "error_kind": string(eval.ErrorKindOf(err))},
			})
		}
		return failRun(err)
	}

	if *signKeyEnv != "" {
		val := os.Getenv(*signKeyEnv)
		if val == "" {
			return failRun(fmt.Errorf("report signing key env var %s is empty or unset", *signKeyEnv))
		}
		sig, err := eval.SignReport(report, []byte(val))
		if err != nil {
			return failRun(err)
		}
		report.Signature = sig
	}

	if err := writeJSONFile(*out, report); err != nil {
		return failRun(err)
	}
	if *summaryPath != "" {
		if err := os.WriteFile(*summaryPath, []byte(eval.Summary(report, *summaryLang)), 0600); err != nil {
			return failRun(err)
		}
	}
	if *storeDir != "" {
		st, err := store.Open(*storeDir)
		if err != nil {
			return failRun(err)
		}
		if _, err := st.SaveRun(s, report); err != nil {
			return failRun(err)
		}
	}
	if *otelOut != "" {
		if err := telemetry.WriteOTLPJSON(*otelOut, report); err != nil {
			return failRun(err)
		}
	}
	if report.BudgetLimitUSD != nil && !report.BudgetGuaranteed && report.BudgetGuaranteeNote != "" {
		fmt.Fprintf(os.Stderr, "warning: budget cap is best-effort only: %s\n", report.BudgetGuaranteeNote)
	}
	for _, v := range report.Stats {
		fmt.Fprintf(os.Stderr, "%s: %.1f%% (%d/%d) | gate=%v\n", v.Variant, v.Accuracy, v.Correct, v.Total, v.Passed)
	}
	exitCode := 0
	outcome := "pass"
	if !report.GatePassed {
		outcome = "blocked"
		if report.FailureKind != eval.ErrorKindNone && report.FailureKind != eval.ErrorKindQuality {
			fmt.Fprintf(os.Stderr, "failure_kind=%s\n", report.FailureKind)
			exitCode = 1
		} else {
			exitCode = 2
		}
	}
	if auditLogger != nil {
		if _, err := auditLogger.Append(audit.Event{
			Actor:    cliActor(),
			Action:   "cli.run",
			Resource: report.Suite,
			Outcome:  outcome,
			Details: map[string]any{
				"split":        report.Split,
				"variant":      *variant,
				"require_real": *requireReal,
				"gate_passed":  report.GatePassed,
				"failure_kind": string(report.FailureKind),
				"dataset_hash": report.DatasetHash,
				"policy_hash":  report.PolicyHash,
				"exit_code":    exitCode,
			},
		}); err != nil {
			return failRun(err)
		}
	}
	return exitCode
}

func cliActor() string {
	if actor := strings.TrimSpace(os.Getenv("EVALCIRCUIT_ACTOR")); actor != "" {
		return actor
	}
	return "cli"
}

func cmdAuditVerify(args []string) int {
	fs := flag.NewFlagSet("audit-verify", flag.ContinueOnError)
	auditLogPath := fs.String("audit-log", "", "path to tamper-evident JSONL audit log")
	out := fs.String("out", "-", "output path")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if *auditLogPath == "" {
		return failCLI(fmt.Errorf("--audit-log is required"))
	}
	res, err := audit.VerifyFile(*auditLogPath)
	if writeErr := writeJSONFile(*out, res); writeErr != nil {
		return failCLI(writeErr)
	}
	if err != nil || !res.Valid {
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
		return 1
	}
	return 0
}

func cmdServe(ctx context.Context, args []string) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	listen := fs.String("listen", "127.0.0.1:8080", "address to bind (host:port)")
	dir := fs.String("ui", "", "built dashboard directory; by default the one inside the program, or ui/dist")
	authTokenEnv := fs.String("auth-token-env", "", "env var containing Bearer token required for API requests")
	rbacConfig := fs.String("rbac-config", "", "optional JSON path declaring RBAC principals (id, role, token_env)")
	auditLogPath := fs.String("audit-log", "", "optional path to tamper-evident JSONL audit log")
	allowUnauth := fs.Bool("allow-unauthenticated-bind", false, "allow binding a non-loopback address without auth token")
	var allowedHosts stringSliceFlag
	var allowedOrigins stringSliceFlag
	fs.Var(&allowedHosts, "allowed-hosts", "comma-separated Host header allowlist")
	fs.Var(&allowedOrigins, "allowed-origins", "comma-separated Origin header allowlist")
	if err := fs.Parse(args); err != nil {
		return 1
	}

	if *dir == "" && ui.Files == nil {
		*dir = "ui/dist"
	}
	cfg, err := buildServeConfigWithOptions(serveOptions{
		Listen:         *listen,
		UIDir:          *dir,
		AuthTokenEnv:   *authTokenEnv,
		RBACConfigPath: *rbacConfig,
		AuditLogPath:   *auditLogPath,
		AllowUnauth:    *allowUnauth,
		AllowedHosts:   allowedHosts,
		AllowedOrigins: allowedOrigins,
	})
	if err != nil {
		return failCLI(err)
	}

	server := &http.Server{
		Addr:              cfg.Listen,
		Handler:           newDashboardHandler(cfg),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		fmt.Fprintf(os.Stderr, "Dashboard listening on http://%s\n", cfg.Listen)
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		if err != nil {
			return failCLI(err)
		}
		return 0
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
		return 0
	}
}
