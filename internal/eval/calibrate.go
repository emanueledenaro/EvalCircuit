package eval

import (
	"fmt"
	"math"
)

type Calibration struct {
	Judge     string   `json:"judge"`
	Compared  int      `json:"compared"`
	Missing   int      `json:"missing"`
	Agree     int      `json:"agree"`
	Agreement float64  `json:"agreement"`
	Kappa     *float64 `json:"cohen_kappa"`
}

// Compare independently reviewed outputs against the same output's judge verdict.
// Unknown judge outputs count as disagreement and are not mapped to incorrect.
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
				continue
			}
			nBinary++
			if label.Verdict == "correct" {
				hc++
			}
			if g.Verdict == "correct" {
				jc++
			}
			if label.Verdict == g.Verdict {
				agreeBinary++
			}
		}
	}
	if c.Compared == 0 {
		return c, fmt.Errorf("nessuna review umana abbinata")
	}
	c.Agreement = float64(c.Agree) * 100 / float64(c.Compared)
	if nBinary == c.Compared {
		n := float64(nBinary)
		pe := (float64(hc*jc) + float64((nBinary-hc)*(nBinary-jc))) / (n * n)
		if math.Abs(1-pe) > 1e-12 {
			k := (float64(agreeBinary)/n - pe) / (1 - pe)
			c.Kappa = &k
		}
	}
	return c, nil
}
