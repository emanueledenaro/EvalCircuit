package main

import (
	"context"
	"encoding/json"
	"evalcircuit/internal/eval"
	"evalcircuit/internal/mcpserver"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"time"
)

func read(path string, dst any) error {
	f, e := os.Open(path)
	if e != nil {
		return e
	}
	defer f.Close()
	return eval.Decode(f, dst)
}
func write(path string, data any) error {
	b, e := json.MarshalIndent(data, "", "  ")
	if e != nil {
		return e
	}
	b = append(b, '\n')
	if path == "-" {
		_, e = os.Stdout.Write(b)
		return e
	}
	return os.WriteFile(path, b, 0600)
}
func main() { os.Exit(run()) }
func run() int {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "evalcircuit validate | run | serve | batch | calibrate | mcp")
		return 1
	}
	f := flag.NewFlagSet(os.Args[1], flag.ContinueOnError)
	config := f.String("config", "examples/orders.json", "suite JSON")
	reportPath := f.String("report", "", "existing report for judge calibration")
	judgeID := f.String("judge", "", "grader ID for calibration")
	batchResults := f.String("batch-results", "", "import official Messages batch JSONL results")
	requireReal := f.Bool("require-real", false, "reject replay in production gate")
	out := f.String("out", "-", "report path")
	split := f.String("split", "holdout", "dev, holdout, all, live")
	variant := f.String("variant", "", "only one variant")
	allow := f.Bool("allow-network", false, "allow actual paid API calls")
	data := f.Bool("include-data", false, "include raw outputs and judge reasons")
	baseline := f.String("baseline", "", "previous report")
	reviews := f.String("reviews", "", "human review JSON")
	sample := f.Int("sample", 0, "deterministic sample size, 0 all")
	seed := f.String("seed", "42", "sample seed")
	dir := f.String("ui", "ui/dist", "built dashboard directory")
	if e := f.Parse(os.Args[2:]); e != nil {
		return 1
	}
	fail := func(e error) int { fmt.Fprintln(os.Stderr, e); return 1 }
	if os.Args[1] == "calibrate" {
		var report eval.Report
		var labels map[string]eval.Review
		if e := read(*reportPath, &report); e != nil {
			return fail(e)
		}
		if e := read(*reviews, &labels); e != nil {
			return fail(e)
		}
		c, e := eval.Calibrate(report, *judgeID, labels)
		if e != nil {
			return fail(e)
		}
		if e = write(*out, c); e != nil {
			return fail(e)
		}
		return 0
	}
	if os.Args[1] == "mcp" {
		if e := mcpserver.Serve(context.Background()); e != nil {
			return fail(e)
		}
		return 0
	}
	if os.Args[1] == "serve" {
		server := &http.Server{Addr: "127.0.0.1:8080", Handler: dashboard(*dir), ReadHeaderTimeout: 5 * time.Second}
		fmt.Println("Dashboard: http://127.0.0.1:8080")
		return fail(server.ListenAndServe())
	}
	var s eval.Suite
	if e := read(*config, &s); e != nil {
		return fail(e)
	}
	if e := eval.Valid(s); e != nil {
		return fail(e)
	}
	switch os.Args[1] {
	case "validate":
		fmt.Println("Suite valida")
		return 0
	case "batch":
		b, e := eval.BatchPayload(s, *split, *variant)
		if e != nil {
			return fail(e)
		}
		if e = write(*out, b); e != nil {
			return fail(e)
		}
		return 0
	case "run":
		if *requireReal {
			if *batchResults != "" {
				return fail(fmt.Errorf("batch import non certifica la provenienza; usa una release gate real-time"))
			}
			if *split != "holdout" || !*allow || *variant == "" || *baseline == "" {
				return fail(fmt.Errorf("release gate richiede holdout, --allow-network, --variant e baseline approvata"))
			}
			for _, v := range s.Variants {
				if v.ID == *variant && v.Provider == "replay" {
					return fail(fmt.Errorf("replay non ammesso per il rilascio"))
				}
			}
		}
		opt := eval.Options{Split: *split, Variant: *variant, AllowNetwork: *allow, IncludeData: *data, Sample: *sample, Seed: *seed}
		if *batchResults != "" {
			f, e := os.Open(*batchResults)
			if e != nil {
				return fail(e)
			}
			opt.BatchResults, e = eval.ImportBatchResults(f, s)
			f.Close()
			if e != nil {
				return fail(e)
			}
		}
		if *baseline != "" {
			opt.Baseline = &eval.Report{}
			if e := read(*baseline, opt.Baseline); e != nil {
				return fail(e)
			}
		}
		if *reviews != "" {
			if e := read(*reviews, &opt.Reviews); e != nil {
				return fail(e)
			}
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		report, e := eval.Run(ctx, s, opt)
		if e != nil {
			return fail(e)
		}
		if e = write(*out, report); e != nil {
			return fail(e)
		}
		for _, v := range report.Stats {
			fmt.Fprintf(os.Stderr, "%s: %.1f%% (%d/%d) | gate=%v\n", v.Variant, v.Accuracy, v.Correct, v.Total, v.Passed)
		}
		if !report.GatePassed {
			return 2
		}
		return 0
	default:
		return fail(fmt.Errorf("comando non supportato"))
	}
}

func dashboard(dir string) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/", http.FileServer(http.Dir(dir)))
	mux.HandleFunc("/api/run", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.Header.Get("Origin") != "http://127.0.0.1:8080" {
			http.Error(w, "local origin required", http.StatusForbidden)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 4<<20)
		var arg struct {
			Suite eval.Suite `json:"suite"`
			Split string     `json:"split"`
		}
		if e := eval.Decode(r.Body, &arg); e != nil {
			http.Error(w, "invalid JSON", 400)
			return
		}
		for _, v := range arg.Suite.Variants {
			if v.Provider != "replay" {
				http.Error(w, "solo replay dalla dashboard; usa la CLI per API reali", 400)
				return
			}
		}
		if len(arg.Suite.Cases)*len(arg.Suite.Variants)*arg.Suite.Repeats > 5000 {
			http.Error(w, "max 5000 trial", 400)
			return
		}
		report, e := eval.Run(r.Context(), arg.Suite, eval.Options{Split: arg.Split})
		if e != nil {
			http.Error(w, e.Error(), 400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(report)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "127.0.0.1:8080" {
			http.Error(w, "local host required", 403)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		mux.ServeHTTP(w, r)
	})
}
