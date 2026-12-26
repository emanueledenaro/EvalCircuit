package eval

import (
	"fmt"
	"math"
)

// Calibration measures agreement and error rates between an LLM judge and
// independent human labels bound to the exact output hash.
type Calibration struct {
	Judge             string   `json:"judge"`
	Compared          int      `json:"compared"`
	Missing           int      `json:"missing"`
	UnknownJudge      int      `json:"unknown_judge"`
	Agree             int      `json:"agree"`
	Agreement         float64  `json:"agreement"`
	Agreement3Way     float64  `json:"agreement_3way"`
	TP                int      `json:"tp"` // judge=correct, human=correct
	FP                int      `json:"fp"` // judge=correct, human=incorrect (false pass)
	TN                int      `json:"tn"` // judge=incorrect, human=incorrect
	FN                int      `json:"fn"` // judge=incorrect, human=correct (false fail)
	Precision         *float64 `json:"precision"`
	Recall            *float64 `json:"recall"`
	FalsePositiveRate *float64 `json:"false_positive_rate"`
	FalseNegativeRate *float64 `json:"false_negative_rate"`
	Kappa             *float64 `json:"cohen_kappa"`
	SampleNote        string   `json:"sample_note,omitempty"`
}

// Calibrate compares independently reviewed outputs against the same output's judge verdict.
// Unknown judge outputs are counted explicitly as UnknownJudge and disagreements instead of
// being silently dropped or collapsed into incorrect.
func Calibrate(report Report, judge string, reviews map[string]Review) (Calibration, error) {
	c := Calibration{Judge: judge}
	var hc, jc, agreeBinary, nBinary int
	for _, t := range report.Trials {
		for _, g := range t.Grades {
			if g.ID != judge {
				continue
			}
			k := Key(t.Variant, t.Case, t.Repeat) + "/" + judge
			label, ok := reviews[k]
			if !ok || label.Hash != t.OutputHash || (label.Verdict != "correct" && label.Verdict != "incorrect") {
				c.Missing++
				continue
			}
			c.Compared++
			if g.Verdict == label.Verdict {
				c.Agree++
			}
			if g.Verdict != "correct" && g.Verdict != "incorrect" {
				c.UnknownJudge++
				continue
			}
			nBinary++
			if label.Verdict == "correct" {
				hc++
			}
			if g.Verdict == "correct" {
				jc++
			}
			switch {
			case g.Verdict == "correct" && label.Verdict == "correct":
				c.TP++
				agreeBinary++
			case g.Verdict == "correct" && label.Verdict == "incorrect":
				c.FP++
			case g.Verdict == "incorrect" && label.Verdict == "incorrect":
				c.TN++
				agreeBinary++
			case g.Verdict == "incorrect" && label.Verdict == "correct":
				c.FN++
			}
		}
	}
	if c.Compared == 0 {
		return c, NewError(ErrorKindConfig, "no matching human review labels found for judge")
	}
	c.Agreement = float64(c.Agree) * 100 / float64(c.Compared)
	c.Agreement3Way = c.Agreement
	if c.TP+c.FP > 0 {
		p := float64(c.TP) / float64(c.TP+c.FP)
		c.Precision = &p
	}
	if c.TP+c.FN > 0 {
		r := float64(c.TP) / float64(c.TP+c.FN)
		c.Recall = &r
		fnr := float64(c.FN) / float64(c.TP+c.FN)
		c.FalseNegativeRate = &fnr
	}
	if c.FP+c.TN > 0 {
		fpr := float64(c.FP) / float64(c.FP+c.TN)
		c.FalsePositiveRate = &fpr
	}
	if nBinary > 0 {
		n := float64(nBinary)
		pe := (float64(hc*jc) + float64((nBinary-hc)*(nBinary-jc))) / (n * n)
		if math.Abs(1-pe) > 1e-12 {
			k := (float64(agreeBinary)/n - pe) / (1 - pe)
			c.Kappa = &k
		}
	}
	if c.Compared < 30 {
		c.SampleNote = fmt.Sprintf("small calibration sample (n=%d): agreement and error rates carry high uncertainty", c.Compared)
	}
	return c, nil
}
