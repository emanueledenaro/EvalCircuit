package store

import (
	"evalcircuit/internal/eval"
	"testing"
	"time"
)

func TestLocalStore_SaveListDatasetVersioningAndDrift(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	suite := eval.Suite{
		Version: 1, Name: "orders", Objective: "extract fields", Floor: 80,
		Repeats: 1, Workers: 1, TimeoutSeconds: 10,
		Variants: []eval.Variant{{ID: "cand", Provider: "replay"}},
		Graders:  []eval.Grader{{ID: "exact", Type: "exact"}},
		Cases:    []eval.Case{{ID: "c1", Split: "holdout", Category: "ord", Critical: true, Input: "a", Expected: "b"}},
	}

	h1, rel1, err := st.SaveDatasetVersion(suite)
	if err != nil {
		t.Fatal(err)
	}
	h2, rel2, err := st.SaveDatasetVersion(suite)
	if err != nil || h1 != h2 || rel1 != rel2 {
		t.Fatalf("expected content-addressed dedup: %s/%s vs %s/%s err=%v", h1, rel1, h2, rel2, err)
	}

	t0 := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	for i, acc := range []float64{100, 100, 75} {
		crit := 0
		if i == 2 {
			crit = 1
		}
		rep := eval.Report{
			Version: 1, Suite: "orders", Split: "holdout",
			DatasetHash: "dh", GradingHash: "gh", PolicyHash: "ph",
			Timestamp:  t0.Add(time.Duration(i) * time.Minute),
			GatePassed: crit == 0,
			Stats: []eval.Stats{{
				Variant: "cand", Provider: "replay", Accuracy: acc, Total: 4,
				CriticalFailures: crit, P95MS: float64(100 + i*100), Passed: crit == 0,
			}},
		}
		if _, err := st.SaveRun(suite, rep); err != nil {
			t.Fatal(err)
		}
	}

	runs, err := st.ListRuns("orders", "holdout", 0)
	if err != nil || len(runs) != 3 {
		t.Fatalf("expected 3 runs, got %d err=%v", len(runs), err)
	}
	drift, err := DetectDrift(runs, "cand", 5)
	if err != nil {
		t.Fatal(err)
	}
	if !drift.DriftDetected || len(drift.Reasons) < 2 {
		t.Fatalf("expected accuracy, critical, and latency drift detected: %+v", drift)
	}
	if _, err := DetectDrift(runs[:1], "cand", 5); err == nil {
		t.Fatal("expected error with fewer than 2 runs")
	}
}
