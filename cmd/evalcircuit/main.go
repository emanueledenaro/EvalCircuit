package main

import (
	"context"
	"encoding/json"
	"evalcircuit/internal/eval"
	"evalcircuit/internal/mcpserver"
	"evalcircuit/internal/netsec"
	"evalcircuit/internal/store"
	"evalcircuit/internal/telemetry"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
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
		fmt.Fprintln(os.Stderr, "usage: evalcircuit validate | check-dataset | run | serve | batch | calibrate | history | drift | mcp")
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
	case "mcp":
		return cmdMCP(ctx, args[1:])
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
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if err := mcpserver.Serve(ctx); err != nil && ctx.Err() == nil {
		return failCLI(err)
	}
	return 0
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

	var allowHosts stringSliceFlag
	var allowCIDRs stringSliceFlag
	var bindKeys stringSliceFlag
	fs.Var(&allowHosts, "allow-host", "authorized target host[:port] (repeatable or comma-separated)")
	fs.Var(&allowCIDRs, "allow-cidr", "explicitly authorized IP CIDR (repeatable or comma-separated)")
	fs.Var(&bindKeys, "bind-key", "explicit credential binding <ref>[@<host[:port]>]=<ENV_VAR> (repeatable)")
	allowOfficialAnthropic := fs.Bool("allow-official-anthropic", false, "explicitly allow official https://api.anthropic.com/v1/messages")
	allowLoopback := fs.Bool("allow-loopback", false, "explicitly allow loopback destinations")
	allowPrivateNet := fs.Bool("allow-private-net", false, "explicitly allow private RFC1918/ULA destinations")
	allowInsecureLoopback := fs.Bool("allow-insecure-http-loopback", false, "explicitly allow plaintext HTTP on loopback")
	if err := fs.Parse(args); err != nil {
		return 1
	}

	if *maxRetries < 0 || *maxRetries > 10 {
		return failCLI(fmt.Errorf("--max-retries must be between 0 and 10"))
	}

	s, err := loadValidatedSuite(*config)
	if err != nil {
		return failCLI(err)
	}

	effectiveRequireSigned := *requireSigned
	if *requireReal {
		if *batchResults != "" {
			return failCLI(fmt.Errorf("batch import cannot certify provenance; use a real-time release gate"))
		}
		if *allowInsecureLoopback {
			return failCLI(fmt.Errorf("--allow-insecure-http-loopback is not allowed with --require-real"))
		}
		if *split != "holdout" || !*allow || *variant == "" || *baseline == "" {
			return failCLI(fmt.Errorf("release gate requires --split holdout, --allow-network, --variant, and --baseline"))
		}
		if !*allowUnsignedBaseline {
			effectiveRequireSigned = true
		}
		for _, v := range s.Variants {
			if v.ID == *variant && v.Provider == "replay" {
				return failCLI(fmt.Errorf("replay variant is not allowed for release gate"))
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
	}

	if *maxBudget != "" {
		b, err := strconv.ParseFloat(*maxBudget, 64)
		if err != nil {
			return failCLI(fmt.Errorf("invalid --max-budget-usd: %w", err))
		}
		opt.MaxBudgetUSD = &b
	}

	if *allow {
		cidrs, err := netsec.ParseCIDRs(allowCIDRs)
		if err != nil {
			return failCLI(err)
		}
		bindings, err := netsec.ParseCredentialBindings(bindKeys)
		if err != nil {
			return failCLI(err)
		}
		policy, err := netsec.NewPolicy(netsec.PolicyConfig{
			AllowHosts:                allowHosts,
			AllowOfficialAnthropic:    *allowOfficialAnthropic,
			AllowLoopback:             *allowLoopback,
			AllowPrivateNet:           *allowPrivateNet,
			AllowCIDRs:                cidrs,
			AllowInsecureHTTPLoopback: *allowInsecureLoopback,
		})
		if err != nil {
			return failCLI(err)
		}
		opt.NetworkPolicy = policy
		opt.Credentials = netsec.NewEnvCredentialResolver(policy, bindings, os.Getenv)
	}

	if *batchResults != "" {
		f, err := os.Open(*batchResults)
		if err != nil {
			return failCLI(err)
		}
		opt.BatchResults, err = eval.ImportBatchResults(f, s)
		f.Close()
		if err != nil {
			return failCLI(err)
		}
	}

	if *baseline != "" {
		opt.Baseline = &eval.Report{}
		if err := readJSONFile(*baseline, opt.Baseline); err != nil {
			return failCLI(err)
		}
	}
	if *baselineKeyEnv != "" {
		val := os.Getenv(*baselineKeyEnv)
		if val == "" {
			return failCLI(fmt.Errorf("baseline signing key env var %s is empty or unset", *baselineKeyEnv))
		}
		opt.BaselineHMACKey = []byte(val)
	} else if effectiveRequireSigned {
		return failCLI(fmt.Errorf("signed baseline verification requires --baseline-key-env (or explicit --allow-unsigned-baseline)"))
	}

	if *reviews != "" {
		if err := readJSONFile(*reviews, &opt.Reviews); err != nil {
			return failCLI(err)
		}
	}

	report, err := eval.Run(ctx, s, opt)
	if err != nil {
		return failCLI(err)
	}

	if *signKeyEnv != "" {
		val := os.Getenv(*signKeyEnv)
		if val == "" {
			return failCLI(fmt.Errorf("report signing key env var %s is empty or unset", *signKeyEnv))
		}
		sig, err := eval.SignReport(report, []byte(val))
		if err != nil {
			return failCLI(err)
		}
		report.Signature = sig
	}

	if err := writeJSONFile(*out, report); err != nil {
		return failCLI(err)
	}
	if *storeDir != "" {
		st, err := store.Open(*storeDir)
		if err != nil {
			return failCLI(err)
		}
		if _, err := st.SaveRun(s, report); err != nil {
			return failCLI(err)
		}
	}
	if *otelOut != "" {
		if err := telemetry.WriteOTLPJSON(*otelOut, report); err != nil {
			return failCLI(err)
		}
	}
	if report.BudgetLimitUSD != nil && !report.BudgetGuaranteed && report.BudgetGuaranteeNote != "" {
		fmt.Fprintf(os.Stderr, "warning: budget cap is best-effort only: %s\n", report.BudgetGuaranteeNote)
	}
	for _, v := range report.Stats {
		fmt.Fprintf(os.Stderr, "%s: %.1f%% (%d/%d) | gate=%v\n", v.Variant, v.Accuracy, v.Correct, v.Total, v.Passed)
	}
	if !report.GatePassed {
		if report.FailureKind != eval.ErrorKindNone && report.FailureKind != eval.ErrorKindQuality {
			fmt.Fprintf(os.Stderr, "failure_kind=%s\n", report.FailureKind)
			return 1
		}
		return 2
	}
	return 0
}

func cmdServe(ctx context.Context, args []string) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	listen := fs.String("listen", "127.0.0.1:8080", "address to bind (host:port)")
	dir := fs.String("ui", "ui/dist", "built dashboard directory")
	authTokenEnv := fs.String("auth-token-env", "", "env var containing Bearer token required for API requests")
	allowUnauth := fs.Bool("allow-unauthenticated-bind", false, "allow binding a non-loopback address without auth token")
	var allowedHosts stringSliceFlag
	var allowedOrigins stringSliceFlag
	fs.Var(&allowedHosts, "allowed-hosts", "comma-separated Host header allowlist")
	fs.Var(&allowedOrigins, "allowed-origins", "comma-separated Origin header allowlist")
	if err := fs.Parse(args); err != nil {
		return 1
	}

	cfg, err := buildServeConfig(*listen, *dir, *authTokenEnv, *allowUnauth, allowedHosts, allowedOrigins)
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
