package eval

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"sort"
)

// PolicyDigest returns a canonical SHA-256 hash over the suite's gate thresholds.
// Comparing PolicyHash against a baseline prevents silently loosening thresholds.
func PolicyDigest(s Suite) string {
	return Hash(struct {
		Floor             float64  `json:"accuracy_floor"`
		MaxRegression     float64  `json:"max_regression_pp"`
		MaxP95MS          float64  `json:"max_p95_ms"`
		MaxCostPerCorrect *float64 `json:"max_cost_per_correct_usd"`
	}{
		Floor:             s.Floor,
		MaxRegression:     s.MaxRegression,
		MaxP95MS:          s.MaxP95MS,
		MaxCostPerCorrect: s.MaxCostPerCorrect,
	})
}

// SignReport computes an HMAC-SHA256 signature over rep's canonical payload (excluding Signature).
func SignReport(rep Report, key []byte) (string, error) {
	if len(key) == 0 {
		return "", NewError(ErrorKindConfig, "signing key must not be empty")
	}
	copyRep := rep
	copyRep.Signature = ""
	raw, err := json.Marshal(copyRep)
	if err != nil {
		return "", WrapError(ErrorKindExecution, fmt.Sprintf("marshal report for signing: %v", err), err)
	}
	mac := hmac.New(sha256.New, key)
	mac.Write(raw)
	return hex.EncodeToString(mac.Sum(nil)), nil
}

// VerifyReportSignature verifies rep.Signature against key using constant-time HMAC comparison.
func VerifyReportSignature(rep Report, key []byte) error {
	if len(key) == 0 {
		return NewError(ErrorKindConfig, "verification key must not be empty")
	}
	if rep.Signature == "" {
		return NewError(ErrorKindIntegrity, "baseline report is unsigned")
	}
	expected, err := SignReport(rep, key)
	if err != nil {
		return err
	}
	gotBytes, err := hex.DecodeString(rep.Signature)
	if err != nil {
		return NewError(ErrorKindIntegrity, "baseline signature is malformed hex")
	}
	expBytes, err := hex.DecodeString(expected)
	if err != nil {
		return NewError(ErrorKindIntegrity, "internal signature encoding error")
	}
	if !hmac.Equal(gotBytes, expBytes) {
		return NewError(ErrorKindIntegrity, "baseline signature verification failed")
	}
	return nil
}

// VerifyBaselineIntegrity validates that a baseline report carries a PolicyHash,
// passes HMAC verification when configured, and has aggregate stats that exactly
// match its trial records (including trial verdicts, P95, cost, and CI95).
func VerifyBaselineIntegrity(baseline Report, hmacKey []byte, requireSignature bool) error {
	if requireSignature || len(hmacKey) > 0 {
		if err := VerifyReportSignature(baseline, hmacKey); err != nil {
			return err
		}
	}
	if baseline.PolicyHash == "" {
		return NewError(ErrorKindIntegrity, "baseline report is missing policy_hash")
	}
	if len(baseline.Stats) == 0 {
		return NewError(ErrorKindIntegrity, "baseline report contains no stats")
	}
	if len(baseline.Trials) > 0 {
		type agg struct {
			total     int
			correct   int
			critical  int
			latencies []float64
			cost      float64
			costKnown bool
			trials    []Trial
		}
		byVariant := map[string]*agg{}
		for _, t := range baseline.Trials {
			// Verify each trial's Passed flag is consistent with its Error and Grades.
			expectedPassed := t.Error == ""
			if expectedPassed {
				for _, g := range t.Grades {
					if g.Verdict != "correct" {
						expectedPassed = false
						break
					}
				}
			}
			if t.Passed != expectedPassed {
				return NewErrorf(ErrorKindIntegrity, "baseline trial %s/%s/%d passed flag contradicts grades/error (possible tampering)", t.Variant, t.Case, t.Repeat)
			}

			a := byVariant[t.Variant]
			if a == nil {
				a = &agg{costKnown: true}
				byVariant[t.Variant] = a
			}
			a.trials = append(a.trials, t)
			a.total++
			if t.Passed {
				a.correct++
			} else if t.Critical {
				a.critical++
			}
			a.latencies = append(a.latencies, t.LatencyMS)
			if t.Cost == nil {
				a.costKnown = false
			} else {
				a.cost += *t.Cost
			}
		}
		if len(byVariant) != len(baseline.Stats) {
			return NewError(ErrorKindIntegrity, "baseline stats variants do not match trial variants")
		}
		for _, st := range baseline.Stats {
			a := byVariant[st.Variant]
			if a == nil {
				return NewErrorf(ErrorKindIntegrity, "baseline stats for variant %q do not match trials", st.Variant)
			}
			if a.total != st.Total || a.correct != st.Correct || a.critical != st.CriticalFailures {
				return NewErrorf(ErrorKindIntegrity, "baseline stats mismatch for variant %q (possible tampering)", st.Variant)
			}
			expectedAcc := float64(a.correct) * 100 / float64(a.total)
			if math.Abs(expectedAcc-st.Accuracy) > 1e-6 {
				return NewErrorf(ErrorKindIntegrity, "baseline accuracy mismatch for variant %q (possible tampering)", st.Variant)
			}
			sort.Float64s(a.latencies)
			expectedP95 := a.latencies[int(math.Ceil(float64(len(a.latencies))*.95))-1]
			if math.Abs(expectedP95-st.P95MS) > 1e-6 {
				return NewErrorf(ErrorKindIntegrity, "baseline p95_ms mismatch for variant %q (possible tampering)", st.Variant)
			}
			if a.costKnown {
				if st.Cost == nil || math.Abs(*st.Cost-a.cost) > 1e-9 {
					return NewErrorf(ErrorKindIntegrity, "baseline total_cost_usd mismatch for variant %q (possible tampering)", st.Variant)
				}
				if a.correct > 0 {
					expectedCPC := a.cost / float64(a.correct)
					if st.CostPerCorrect == nil || math.Abs(*st.CostPerCorrect-expectedCPC) > 1e-9 {
						return NewErrorf(ErrorKindIntegrity, "baseline cost_per_correct_usd mismatch for variant %q (possible tampering)", st.Variant)
					}
				} else if st.CostPerCorrect != nil {
					return NewErrorf(ErrorKindIntegrity, "baseline reports cost_per_correct_usd despite zero correct trials for variant %q", st.Variant)
				}
			} else if st.Cost != nil || st.CostPerCorrect != nil {
				return NewErrorf(ErrorKindIntegrity, "baseline reports cost despite missing trial costs for variant %q", st.Variant)
			}
			if st.CI95 != nil {
				eff, inflated := EffectiveSampleCount(st.Provider, a.trials)
				var expCI *ConfidenceInterval
				if inflated {
					effCorrect := int(math.Round(float64(a.correct) * float64(eff) / float64(a.total)))
					expCI = WilsonCI95(effCorrect, eff)
				} else {
					expCI = WilsonCI95(a.correct, a.total)
				}
				if expCI == nil || math.Abs(expCI.Low-st.CI95.Low) > 0.02 || math.Abs(expCI.High-st.CI95.High) > 0.02 {
					return NewErrorf(ErrorKindIntegrity, "baseline ci95 mismatch for variant %q (possible tampering)", st.Variant)
				}
			}
		}
	} else {
		if !requireSignature && len(hmacKey) == 0 {
			return NewError(ErrorKindIntegrity, "unsigned baseline report must include trials for integrity verification")
		}
		for _, st := range baseline.Stats {
			if st.Total <= 0 || st.Correct < 0 || st.Correct > st.Total {
				return NewErrorf(ErrorKindIntegrity, "baseline counts invalid for variant %q", st.Variant)
			}
			expectedAcc := float64(st.Correct) * 100 / float64(st.Total)
			if math.Abs(expectedAcc-st.Accuracy) > 1e-6 {
				return NewErrorf(ErrorKindIntegrity, "baseline accuracy arithmetic mismatch for variant %q", st.Variant)
			}
			if st.Correct == 0 && st.CostPerCorrect != nil {
				return NewErrorf(ErrorKindIntegrity, "baseline reports cost_per_correct_usd despite zero correct trials for variant %q", st.Variant)
			}
		}
	}
	return nil
}
