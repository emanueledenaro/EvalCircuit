package store

import (
	"evalcircuit/internal/eval"
	"fmt"
	"math"
)

// DriftReport summarizes quality, critical-failure, latency, and cost-per-correct drift
// comparing the latest stored run against a rolling window of prior compatible runs.
type DriftReport struct {
	Variant                    string   `json:"variant"`
	Provider                   string   `json:"provider"`
	DatasetHash                string   `json:"dataset_hash"`
	RunsAnalyzed               int      `json:"runs_analyzed"`
	WindowSize                 int      `json:"window_size"`
	SkippedIncompatible        int      `json:"skipped_incompatible,omitempty"`
	BaselineMeanAcc            float64  `json:"baseline_mean_accuracy"`
	LatestAccuracy             float64  `json:"latest_accuracy"`
	AccuracyDeltaPP            float64  `json:"accuracy_delta_pp"`
	BaselineMeanCriticalFails  float64  `json:"baseline_mean_critical_failures"`
	LatestCriticalFails        int      `json:"latest_critical_failures"`
	BaselineMeanP95MS          float64  `json:"baseline_mean_p95_ms"`
	LatestP95MS                float64  `json:"latest_p95_ms"`
	BaselineMeanCostPerCorrect *float64 `json:"baseline_mean_cost_per_correct_usd,omitempty"`
	LatestCostPerCorrect       *float64 `json:"latest_cost_per_correct_usd,omitempty"`
	DriftDetected              bool     `json:"drift_detected"`
	Reasons                    []string `json:"reasons"`
}

// DetectDrift compares the latest valid run for variantID against prior comparable runs
// using a default rolling window of 10 runs.
func DetectDrift(entries []RunEntry, variantID string, maxDropPP float64) (DriftReport, error) {
	return DetectDriftWindow(entries, variantID, maxDropPP, 10)
}

// DetectDriftWindow filters chronological RunEntry items to those matching the latest
// valid run's DatasetHash, GradingHash, PolicyHash, and Provider (excluding runs with
// non-quality operational FailureKind), then compares the latest run against the most
// recent `window` prior runs (all prior runs when window <= 0).
func DetectDriftWindow(entries []RunEntry, variantID string, maxDropPP float64, window int) (DriftReport, error) {
	if maxDropPP < 0 || math.IsNaN(maxDropPP) || math.IsInf(maxDropPP, 0) {
		return DriftReport{}, fmt.Errorf("invalid maxDropPP threshold: %v", maxDropPP)
	}
	type point struct {
		entry   RunEntry
		summary VariantSummary
	}
	var all []point
	skipped := 0
	for _, e := range entries {
		if e.FailureKind != eval.ErrorKindNone && e.FailureKind != eval.ErrorKindQuality {
			skipped++
			continue
		}
		for _, v := range e.Variants {
			if v.Variant == variantID {
				all = append(all, point{entry: e, summary: v})
				break
			}
		}
	}
	if len(all) < 2 {
		return DriftReport{}, fmt.Errorf("need at least 2 valid stored runs for variant %q to detect drift (found %d)", variantID, len(all))
	}

	latestPt := all[len(all)-1]
	var comparable []VariantSummary
	for _, pt := range all[:len(all)-1] {
		if pt.entry.DatasetHash != latestPt.entry.DatasetHash ||
			pt.entry.GradingHash != latestPt.entry.GradingHash ||
			pt.entry.PolicyHash != latestPt.entry.PolicyHash ||
			pt.summary.Provider != latestPt.summary.Provider {
			skipped++
			continue
		}
		comparable = append(comparable, pt.summary)
	}
	if len(comparable) == 0 {
		return DriftReport{}, fmt.Errorf("no prior comparable runs matching latest dataset/grading/policy/provider for variant %q", variantID)
	}
	if window > 0 && len(comparable) > window {
		comparable = comparable[len(comparable)-window:]
	}

	latest := latestPt.summary
	prev := comparable[len(comparable)-1]

	var sumAcc, sumP95, sumCrit, sumCost float64
	costCount := 0
	for _, p := range comparable {
		sumAcc += p.Accuracy
		sumP95 += p.P95MS
		sumCrit += float64(p.CriticalFailures)
		if p.CostPerCorrect != nil {
			sumCost += *p.CostPerCorrect
			costCount++
		}
	}
	n := float64(len(comparable))
	meanAcc := sumAcc / n
	meanP95 := sumP95 / n
	meanCrit := sumCrit / n
	delta := latest.Accuracy - meanAcc

	rep := DriftReport{
		Variant:                   variantID,
		Provider:                  latest.Provider,
		DatasetHash:               latestPt.entry.DatasetHash,
		RunsAnalyzed:              len(comparable) + 1,
		WindowSize:                window,
		SkippedIncompatible:       skipped,
		BaselineMeanAcc:           math.Round(meanAcc*100) / 100,
		LatestAccuracy:            latest.Accuracy,
		AccuracyDeltaPP:           math.Round(delta*100) / 100,
		BaselineMeanCriticalFails: math.Round(meanCrit*100) / 100,
		LatestCriticalFails:       latest.CriticalFailures,
		BaselineMeanP95MS:         math.Round(meanP95*100) / 100,
		LatestP95MS:               latest.P95MS,
		LatestCostPerCorrect:      latest.CostPerCorrect,
		Reasons:                   []string{},
	}
	if costCount > 0 {
		mc := sumCost / float64(costCount)
		rep.BaselineMeanCostPerCorrect = &mc
	}

	if meanAcc-latest.Accuracy > maxDropPP+1e-9 {
		rep.DriftDetected = true
		rep.Reasons = append(rep.Reasons, fmt.Sprintf("accuracy dropped by %.2f pp (exceeds max %.2f pp)", meanAcc-latest.Accuracy, maxDropPP))
	}
	if latest.CriticalFailures > 0 && (latest.CriticalFailures > prev.CriticalFailures || float64(latest.CriticalFailures) > meanCrit+1e-9) {
		rep.DriftDetected = true
		rep.Reasons = append(rep.Reasons, fmt.Sprintf("critical failures increased to %d (prev=%d, window mean=%.2f)", latest.CriticalFailures, prev.CriticalFailures, meanCrit))
	}
	if meanP95 > 0 && latest.P95MS > meanP95*1.5 {
		rep.DriftDetected = true
		rep.Reasons = append(rep.Reasons, fmt.Sprintf("p95 latency rose from %.1fms to %.1fms (>50%%)", meanP95, latest.P95MS))
	}
	if rep.BaselineMeanCostPerCorrect != nil && latest.CostPerCorrect != nil && *rep.BaselineMeanCostPerCorrect > 0 && *latest.CostPerCorrect > *rep.BaselineMeanCostPerCorrect*1.5 {
		rep.DriftDetected = true
		rep.Reasons = append(rep.Reasons, fmt.Sprintf("cost per correct rose from $%.6f to $%.6f (>50%%)", *rep.BaselineMeanCostPerCorrect, *latest.CostPerCorrect))
	}
	return rep, nil
}
