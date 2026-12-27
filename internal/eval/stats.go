package eval

import (
	"math"
	"sort"
)

// ConfidenceInterval holds a binomial proportion interval in percentage points [0, 100].
type ConfidenceInterval struct {
	Low  float64 `json:"low"`
	High float64 `json:"high"`
}

// CaseDiffEntry records a paired pass/fail outcome change between baseline and candidate.
type CaseDiffEntry struct {
	Variant        string `json:"variant"`
	Case           string `json:"case"`
	Critical       bool   `json:"critical,omitempty"`
	BaselinePassed bool   `json:"baseline_passed"`
	CandidatePass  bool   `json:"candidate_passed"`
}

// VariantDiff summarizes per-case changes against a baseline for one variant.
type VariantDiff struct {
	Variant        string          `json:"variant"`
	PairedCases    int             `json:"paired_cases"`
	Regressions    []CaseDiffEntry `json:"regressions,omitempty"`
	Improvements   []CaseDiffEntry `json:"improvements,omitempty"`
	UnchangedPass  int             `json:"unchanged_pass"`
	UnchangedFail  int             `json:"unchanged_fail"`
	McNemarPValue  *float64        `json:"mcnemar_p_value,omitempty"`
}

// WilsonCI95 computes the Wilson score 95% confidence interval (z = 1.959964)
// for k successes out of n independent trials, returned in percentage points [0, 100].
func WilsonCI95(correct, total int) *ConfidenceInterval {
	if total <= 0 || correct < 0 || correct > total {
		return nil
	}
	const z = 1.959963984540054
	z2 := z * z
	n := float64(total)
	p := float64(correct) / n
	denom := 1 + z2/n
	center := (p + z2/(2*n)) / denom
	half := (z * math.Sqrt((p*(1-p)+z2/(4*n))/n)) / denom
	low := math.Max(0, center-half) * 100
	high := math.Min(1, center+half) * 100
	return &ConfidenceInterval{
		Low:  math.Round(low*100) / 100,
		High: math.Round(high*100) / 100,
	}
}

// McNemarExactPValue computes the exact two-sided McNemar p-value over discordant
// paired counts b (baseline pass, candidate fail) and c (baseline fail, candidate pass).
func McNemarExactPValue(b, c int) *float64 {
	n := b + c
	if n <= 0 {
		return nil
	}
	k := b
	if c < k {
		k = c
	}
	// Compute exact binomial tail sum P(X <= k) for X ~ Binomial(n, 0.5) using log-space
	// so large n never overflows float64.
	logHalf := math.Log(0.5)
	var tail float64
	for i := 0; i <= k; i++ {
		tail += math.Exp(logChoose(n, i) + float64(n)*logHalf)
	}
	p := math.Min(1.0, 2.0*tail)
	return &p
}

func logChoose(n, k int) float64 {
	ln, _ := math.Lgamma(float64(n + 1))
	lk, _ := math.Lgamma(float64(k + 1))
	lnk, _ := math.Lgamma(float64(n - k + 1))
	return ln - lk - lnk
}

// EffectiveSampleCount computes the number of statistically independent observations
// for a variant's trials. For static replay providers, duplicate (case, output_hash)
// repeats are collapsed so repeats > 1 cannot artificially inflate sample size.
func EffectiveSampleCount(provider string, trials []Trial) (effective int, inflated bool) {
	if len(trials) == 0 {
		return 0, false
	}
	if provider != "replay" {
		// Still group by unique case if caller wants conservative count? For live stochastic
		// providers each repeat is a distinct API draw, so keep total trials.
		return len(trials), false
	}
	seen := make(map[string]bool, len(trials))
	for _, t := range trials {
		key := t.Case + "\x00" + t.OutputHash
		if t.OutputHash == "" {
			key = t.Case + "\x00err:" + t.Error
		}
		seen[key] = true
	}
	return len(seen), len(seen) < len(trials)
}

// ComputeVariantDiffs compares paired case outcomes between baseline and current trials.
// When a case has multiple repeats, a case is considered passed if ALL repeats passed
// (fail-closed consistency across repeats).
func ComputeVariantDiffs(baseline Report, current Report) []VariantDiff {
	type pair struct {
		passed   bool
		critical bool
		seen     bool
	}
	agg := func(trials []Trial) map[string]map[string]pair {
		out := map[string]map[string]pair{}
		for _, t := range trials {
			m := out[t.Variant]
			if m == nil {
				m = map[string]pair{}
				out[t.Variant] = m
			}
			cur := m[t.Case]
			if !cur.seen {
				cur = pair{passed: t.Passed, critical: t.Critical, seen: true}
			} else {
				cur.passed = cur.passed && t.Passed
				cur.critical = cur.critical || t.Critical
			}
			m[t.Case] = cur
		}
		return out
	}

	bMap := agg(baseline.Trials)
	cMap := agg(current.Trials)

	variantIDs := make([]string, 0, len(current.Stats))
	for _, st := range current.Stats {
		variantIDs = append(variantIDs, st.Variant)
	}
	sort.Strings(variantIDs)

	diffs := make([]VariantDiff, 0, len(variantIDs))
	for _, vid := range variantIDs {
		bm := bMap[vid]
		cm := cMap[vid]
		if bm == nil || cm == nil {
			continue
		}
		vd := VariantDiff{Variant: vid}
		caseIDs := make([]string, 0, len(cm))
		for cid := range cm {
			if _, ok := bm[cid]; ok {
				caseIDs = append(caseIDs, cid)
			}
		}
		sort.Strings(caseIDs)
		var bOnly, cOnly int
		for _, cid := range caseIDs {
			b := bm[cid]
			c := cm[cid]
			vd.PairedCases++
			switch {
			case b.passed && !c.passed:
				bOnly++
				vd.Regressions = append(vd.Regressions, CaseDiffEntry{
					Variant:        vid,
					Case:           cid,
					Critical:       c.critical || b.critical,
					BaselinePassed: true,
					CandidatePass:  false,
				})
			case !b.passed && c.passed:
				cOnly++
				vd.Improvements = append(vd.Improvements, CaseDiffEntry{
					Variant:        vid,
					Case:           cid,
					Critical:       c.critical || b.critical,
					BaselinePassed: false,
					CandidatePass:  true,
				})
			case b.passed && c.passed:
				vd.UnchangedPass++
			default:
				vd.UnchangedFail++
			}
		}
		vd.McNemarPValue = McNemarExactPValue(bOnly, cOnly)
		diffs = append(diffs, vd)
	}
	return diffs
}
