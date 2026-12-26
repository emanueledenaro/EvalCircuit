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

func TestDrift_CriticalSpikeIncompatibleFilterAndCostDrift(t *testing.T) {
	cLow := 0.01
	cHigh := 0.05
	t0 := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	entries := []RunEntry{
		// Incompatible dataset hash -> must be skipped.
		{ID: "0", Timestamp: t0, DatasetHash: "OLD_DH", GradingHash: "gh", PolicyHash: "ph", Variants: []VariantSummary{{Variant: "v", Provider: "openai", Accuracy: 10, CriticalFailures: 99}}},
		// Operational failure -> must be skipped.
		{ID: "1", Timestamp: t0.Add(time.Minute), DatasetHash: "dh", GradingHash: "gh", PolicyHash: "ph", FailureKind: eval.ErrorKindProvider, Variants: []VariantSummary{{Variant: "v", Provider: "openai", Accuracy: 0}}},
		// Comparable series [crit=1, crit=0, crit=10] + cost jump $0.01 -> $0.05.
		{ID: "2", Timestamp: t0.Add(2 * time.Minute), DatasetHash: "dh", GradingHash: "gh", PolicyHash: "ph", Variants: []VariantSummary{{Variant: "v", Provider: "openai", Accuracy: 90, CriticalFailures: 1, CostPerCorrect: &cLow}}},
		{ID: "3", Timestamp: t0.Add(3 * time.Minute), DatasetHash: "dh", GradingHash: "gh", PolicyHash: "ph", Variants: []VariantSummary{{Variant: "v", Provider: "openai", Accuracy: 90, CriticalFailures: 0, CostPerCorrect: &cLow}}},
		{ID: "4", Timestamp: t0.Add(4 * time.Minute), DatasetHash: "dh", GradingHash: "gh", PolicyHash: "ph", Variants: []VariantSummary{{Variant: "v", Provider: "openai", Accuracy: 90, CriticalFailures: 10, CostPerCorrect: &cHigh}}},
	}
	rep, err := DetectDrift(entries, "v", 5)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.DriftDetected || rep.SkippedIncompatible != 2 || rep.RunsAnalyzed != 3 {
		t.Fatalf("expected critical+cost drift with 2 skipped, got %+v", rep)
	}
	if len(rep.Reasons) < 2 {
		t.Fatalf("expected both critical failure and cost drift reasons, got %+v", rep.Reasons)
	}
}
