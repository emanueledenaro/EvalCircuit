package main

import (
	"evalcircuit/internal/eval"
	"evalcircuit/internal/store"
	"flag"
	"fmt"
	"os"
)

func cmdCheckDataset(args []string) int {
	fs := flag.NewFlagSet("check-dataset", flag.ContinueOnError)
	config := fs.String("config", "examples/orders.json", "suite JSON path")
	strict := fs.Bool("strict", false, "exit non-zero if leakage or critical-only-in-dev errors are found")
	out := fs.String("out", "-", "output path")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	s, err := loadValidatedSuite(*config)
	if err != nil {
		return failCLI(err)
	}
	q := eval.CheckDatasetQuality(s)
	if err := writeJSONFile(*out, q); err != nil {
		return failCLI(err)
	}
	if *strict && !q.Healthy {
		fmt.Fprintln(os.Stderr, "dataset quality errors detected")
		return 2
	}
	return 0
}

func cmdHistory(args []string) int {
	fs := flag.NewFlagSet("history", flag.ContinueOnError)
	storeDir := fs.String("store-dir", "", "local store directory")
	suite := fs.String("suite", "", "filter by suite name")
	split := fs.String("split", "", "filter by split")
	limit := fs.Int("limit", 20, "max recent entries (0 = all)")
	out := fs.String("out", "-", "output path")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if *storeDir == "" {
		return failCLI(fmt.Errorf("--store-dir is required"))
	}
	st, err := store.Open(*storeDir)
	if err != nil {
		return failCLI(err)
	}
	entries, err := st.ListRuns(*suite, *split, *limit)
	if err != nil {
		return failCLI(err)
	}
	if err := writeJSONFile(*out, entries); err != nil {
		return failCLI(err)
	}
	return 0
}

func cmdDrift(args []string) int {
	fs := flag.NewFlagSet("drift", flag.ContinueOnError)
	storeDir := fs.String("store-dir", "", "local store directory")
	suite := fs.String("suite", "", "filter by suite name")
	split := fs.String("split", "holdout", "filter by split")
	variant := fs.String("variant", "", "variant ID to check for drift")
	maxDrop := fs.Float64("max-drop-pp", 5.0, "max allowed accuracy drop in percentage points vs rolling mean")
	window := fs.Int("window", 10, "rolling window of prior comparable runs (0 = all)")
	out := fs.String("out", "-", "output path")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if *storeDir == "" || *variant == "" {
		return failCLI(fmt.Errorf("--store-dir and --variant are required"))
	}
	st, err := store.Open(*storeDir)
	if err != nil {
		return failCLI(err)
	}
	entries, err := st.ListRuns(*suite, *split, 0)
	if err != nil {
		return failCLI(err)
	}
	rep, err := store.DetectDriftWindow(entries, *variant, *maxDrop, *window)
	if err != nil {
		return failCLI(err)
	}
	if err := writeJSONFile(*out, rep); err != nil {
		return failCLI(err)
	}
	if rep.DriftDetected {
		return 2
	}
	return 0
}
