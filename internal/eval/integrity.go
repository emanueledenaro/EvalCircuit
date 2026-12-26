package eval

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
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

// VerifyBaselineIntegrity validates that a baseline report's aggregate stats are
// internally consistent with its trials (catching trivial hand-edits to accuracy,
// total, correct, or critical_failures even when no external HMAC key is supplied).
func VerifyBaselineIntegrity(baseline Report, hmacKey []byte, requireSignature bool) error {
	if requireSignature || len(hmacKey) > 0 {
		if err := VerifyReportSignature(baseline, hmacKey); err != nil {
			return err
		}
	}
	if len(baseline.Stats) == 0 {
		return NewError(ErrorKindIntegrity, "baseline report contains no stats")
	}
	if len(baseline.Trials) > 0 {
		type agg struct {
			total    int
			correct  int
			critical int
		}
		byVariant := map[string]*agg{}
		for _, t := range baseline.Trials {
			a := byVariant[t.Variant]
			if a == nil {
				a = &agg{}
				byVariant[t.Variant] = a
			}
			a.total++
			if t.Passed {
				a.correct++
			} else if t.Critical {
				a.critical++
			}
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
		}
	} else {
		// Still verify basic arithmetic sanity when trials were stripped.
		for _, st := range baseline.Stats {
			if st.Total <= 0 || st.Correct < 0 || st.Correct > st.Total {
				return NewErrorf(ErrorKindIntegrity, "baseline counts invalid for variant %q", st.Variant)
			}
			expectedAcc := float64(st.Correct) * 100 / float64(st.Total)
			if math.Abs(expectedAcc-st.Accuracy) > 1e-6 {
				return NewErrorf(ErrorKindIntegrity, "baseline accuracy arithmetic mismatch for variant %q", st.Variant)
			}
		}
	}
	return nil
}
