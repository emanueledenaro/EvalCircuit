package store

import (
	"fmt"
	"math"
)

// DriftReport summarizes quality, critical-failure, latency, and cost drift
// comparing the latest stored run against the rolling average of prior runs.
type DriftReport struct {
	Variant             string   `json:"variant"`
	RunsAnalyzed        int      `json:"runs_analyzed"`
	BaselineMeanAcc     float64  `json:"baseline_mean_accuracy"`
	LatestAccuracy      float64  `json:"latest_accuracy"`
	AccuracyDeltaPP     float64  `json:"accuracy_delta_pp"`
	LatestCriticalFails int      `json:"latest_critical_failures"`
	BaselineMeanP95MS   float64  `json:"baseline_mean_p95_ms"`
	LatestP95MS         float64  `json:"latest_p95_ms"`
	DriftDetected       bool     `json:"drift_detected"`
	Reasons             []string `json:"reasons"`
}

// DetectDrift inspects chronological RunEntry items for variantID and flags:
// - accuracy drop greater than maxDropPP relative to prior runs' mean,
// - any critical failure introduced in the latest run when prior runs had zero,
// - P95 latency increase exceeding 50% (when prior mean P95 > 0).
func DetectDrift(entries []RunEntry, variantID string, maxDropPP float64) (DriftReport, error) {
	if maxDropPP < 0 || math.IsNaN(maxDropPP) || math.IsInf(maxDropPP, 0) {
		return DriftReport{}, fmt.Errorf("invalid maxDropPP threshold: %v", maxDropPP)
	}
	var series []VariantSummary
	for _, e := range entries {
		for _, v := range e.Variants {
			if v.Variant == variantID {
				series = append(series, v)
				break
			}
		}
	}
	if len(series) < 2 {
		return DriftReport{}, fmt.Errorf("need at least 2 stored runs for variant %q to detect drift (found %d)", variantID, len(series))
	}

	prior := series[:len(series)-1]
	latest := series[len(series)-1]

	var sumAcc, sumP95 float64
	var priorCritTotal int
	for _, p := range prior {
		sumAcc += p.Accuracy
		sumP95 += p.P95MS
		priorCritTotal += p.CriticalFailures
	}
	n := float64(len(prior))
	meanAcc := sumAcc / n
	meanP95 := sumP95 / n
	delta := latest.Accuracy - meanAcc

	rep := DriftReport{
		Variant:             variantID,
		RunsAnalyzed:        len(series),
		BaselineMeanAcc:     math.Round(meanAcc*100) / 100,
		LatestAccuracy:      latest.Accuracy,
		AccuracyDeltaPP:     math.Round(delta*100) / 100,
		LatestCriticalFails: latest.CriticalFailures,
		BaselineMeanP95MS:   math.Round(meanP95*100) / 100,
		LatestP95MS:         latest.P95MS,
		Reasons:             []string{},
	}
	if meanAcc-latest.Accuracy > maxDropPP+1e-9 {
		rep.DriftDetected = true
		rep.Reasons = append(rep.Reasons, fmt.Sprintf("accuracy dropped by %.2f pp (exceeds max %.2f pp)", meanAcc-latest.Accuracy, maxDropPP))
	}
	if latest.CriticalFailures > 0 && priorCritTotal == 0 {
		rep.DriftDetected = true
		rep.Reasons = append(rep.Reasons, fmt.Sprintf("new critical failures detected (%d)", latest.CriticalFailures))
	}
	if meanP95 > 0 && latest.P95MS > meanP95*1.5 {
		rep.DriftDetected = true
		rep.Reasons = append(rep.Reasons, fmt.Sprintf("p95 latency rose from %.1fms to %.1fms (>50%%)", meanP95, latest.P95MS))
	}
	return rep, nil
}
