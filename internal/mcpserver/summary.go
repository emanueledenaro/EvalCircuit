package mcpserver

import (
	"evalcircuit/internal/eval"
	"fmt"
)

const (
	maxSummaryFailures = 20
	maxInlineTrials    = 200
)

type variantSummary struct {
	Variant          string                   `json:"variant"`
	Passed           bool                     `json:"passed"`
	Accuracy         float64                  `json:"accuracy"`
	Correct          int                      `json:"correct"`
	Total            int                      `json:"total"`
	Cases            int                      `json:"cases"`
	CI95             *eval.ConfidenceInterval `json:"ci95,omitempty"`
	CriticalFailures int                      `json:"critical_failures"`
	P95MS            float64                  `json:"p95_ms"`
	TotalCostUSD     *float64                 `json:"total_cost_usd,omitempty"`
	Reasons          []string                 `json:"reasons"`
	Trust            string                   `json:"trust"`
}

type failedTrial struct {
	Variant  string   `json:"variant"`
	Case     string   `json:"case"`
	Repeat   int      `json:"repeat"`
	Critical bool     `json:"critical"`
	Why      []string `json:"why"`
}

type reportSummary struct {
	Suite        string             `json:"suite"`
	Split        string             `json:"split"`
	GatePassed   bool               `json:"gate_passed"`
	FailureKind  eval.ErrorKind     `json:"failure_kind,omitempty"`
	Recommended  string             `json:"recommended,omitempty"`
	Variants     []variantSummary   `json:"variants"`
	Failures     []failedTrial      `json:"failures"`
	MoreFailures int                `json:"more_failures,omitempty"`
	Diff         []eval.VariantDiff `json:"diff,omitempty"`
}

// summarize keeps what an assistant needs to explain a result. Its size does
// not grow with the number of trials. Critical failures come first.
func summarize(r eval.Report) reportSummary {
	out := reportSummary{
		Suite: r.Suite, Split: r.Split, GatePassed: r.GatePassed, FailureKind: r.FailureKind,
		Recommended: r.Recommended, Variants: []variantSummary{}, Failures: []failedTrial{},
	}
	for _, s := range r.Stats {
		out.Variants = append(out.Variants, variantSummary{
			Variant: s.Variant, Passed: s.Passed, Accuracy: s.Accuracy, Correct: s.Correct, Total: s.Total,
			Cases: s.EffectiveSamples, CI95: s.CI95, CriticalFailures: s.CriticalFailures, P95MS: s.P95MS,
			TotalCostUSD: s.Cost, Reasons: s.Reasons, Trust: trust(s, r.Floor),
		})
	}
	failed := 0
	for _, critical := range []bool{true, false} {
		for _, t := range r.Trials {
			if t.Passed || t.Critical != critical {
				continue
			}
			failed++
			if len(out.Failures) < maxSummaryFailures {
				out.Failures = append(out.Failures, failedTrial{Variant: t.Variant, Case: t.Case, Repeat: t.Repeat, Critical: t.Critical, Why: whyFailed(t)})
			}
		}
	}
	out.MoreFailures = failed - len(out.Failures)
	for _, d := range r.Diff {
		d.Regressions = firstCases(d.Regressions)
		d.Improvements = firstCases(d.Improvements)
		out.Diff = append(out.Diff, d)
	}
	return out
}

func firstCases(entries []eval.CaseDiffEntry) []eval.CaseDiffEntry {
	if len(entries) > maxSummaryFailures {
		return entries[:maxSummaryFailures]
	}
	return entries
}

func trust(s eval.Stats, floor float64) string {
	if s.CI95 == nil {
		return "No answers to judge."
	}
	text := fmt.Sprintf("Based on %d cases, the real value is likely between %.0f%% and %.0f%%.", s.EffectiveSamples, s.CI95.Low, s.CI95.High)
	if s.Passed && s.CI95.Low < floor {
		if n := casesNeeded(floor); n > s.EffectiveSamples {
			text += fmt.Sprintf(" It passes, but proving %g%% takes at least %d cases, all right.", floor, n)
		} else {
			text += fmt.Sprintf(" It passes, but this does not prove %g%%.", floor)
		}
	}
	return text
}

func whyFailed(t eval.Trial) []string {
	if t.Error != "" {
		return []string{t.Error}
	}
	why := []string{}
	for _, g := range t.Grades {
		if g.Verdict != "correct" {
			line := g.ID + ": " + g.Verdict
			if g.Reason != "" {
				line += " (" + g.Reason + ")"
			}
			why = append(why, line)
		}
	}
	return why
}
