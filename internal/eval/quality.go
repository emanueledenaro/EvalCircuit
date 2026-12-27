package eval

import (
	"fmt"
	"strings"
)

// DatasetIssue describes a data quality, leakage, or coverage finding on a Suite.
type DatasetIssue struct {
	Severity string `json:"severity"` // "error" | "warning"
	Code     string `json:"code"`
	Message  string `json:"message"`
	CaseIDs  []string `json:"case_ids,omitempty"`
}

// DatasetQualityReport summarizes structural quality, split hygiene, and coverage.
type DatasetQualityReport struct {
	TotalCases          int            `json:"total_cases"`
	DevCases            int            `json:"dev_cases"`
	HoldoutCases        int            `json:"holdout_cases"`
	LiveCases           int            `json:"live_cases"`
	HoldoutCritical     int            `json:"holdout_critical"`
	DevCritical         int            `json:"dev_critical"`
	Categories          map[string]int `json:"categories"`
	LeakageCount        int            `json:"leakage_count"`
	DuplicateInputCount int            `json:"duplicate_input_count"`
	Healthy             bool           `json:"healthy"`
	Issues              []DatasetIssue `json:"issues"`
}

func normalizedInputKey(v any) string {
	if s, ok := v.(string); ok {
		return Hash(strings.Join(strings.Fields(strings.ToLower(s)), " "))
	}
	return Hash(canonicalizeJSON(v))
}

func normalizedCaseInputKey(c Case) string {
	if len(c.Messages) > 0 {
		norm := make([]Message, len(c.Messages))
		for i, m := range c.Messages {
			norm[i] = Message{
				Role:    strings.ToLower(strings.TrimSpace(m.Role)),
				Content: strings.Join(strings.Fields(strings.ToLower(m.Content)), " "),
			}
		}
		return Hash(struct {
			Input    any       `json:"input,omitempty"`
			Messages []Message `json:"messages"`
		}{
			Input:    canonicalizeJSON(c.Input),
			Messages: norm,
		})
	}
	return normalizedInputKey(c.Input)
}

// CheckDatasetQuality analyzes dev/holdout leakage, critical-case placement,
// duplicate inputs, holdout sample size, and static replay repeat inflation.
func CheckDatasetQuality(s Suite) DatasetQualityReport {
	rep := DatasetQualityReport{
		TotalCases: len(s.Cases),
		Categories: map[string]int{},
		Healthy:    true,
		Issues:     []DatasetIssue{},
	}

	devByHash := map[string][]string{}
	holdoutByHash := map[string][]string{}
	inSplitByHash := map[string][]string{}

	for _, c := range s.Cases {
		rep.Categories[c.Category]++
		h := normalizedCaseInputKey(c)
		splitKey := c.Split + "\x00" + h
		inSplitByHash[splitKey] = append(inSplitByHash[splitKey], c.ID)

		switch c.Split {
		case "dev":
			rep.DevCases++
			if c.Critical {
				rep.DevCritical++
			}
			devByHash[h] = append(devByHash[h], c.ID)
		case "holdout":
			rep.HoldoutCases++
			if c.Critical {
				rep.HoldoutCritical++
			}
			holdoutByHash[h] = append(holdoutByHash[h], c.ID)
		case "live":
			rep.LiveCases++
		}
	}

	for h, devIDs := range devByHash {
		if holdIDs, ok := holdoutByHash[h]; ok {
			rep.LeakageCount++
			rep.Healthy = false
			ids := append(append([]string(nil), devIDs...), holdIDs...)
			rep.Issues = append(rep.Issues, DatasetIssue{
				Severity: "error",
				Code:     "dev_holdout_leakage",
				Message:  fmt.Sprintf("identical normalized input appears in both dev (%v) and holdout (%v)", devIDs, holdIDs),
				CaseIDs:  ids,
			})
		}
	}

	for _, ids := range inSplitByHash {
		if len(ids) > 1 {
			rep.DuplicateInputCount += len(ids) - 1
			rep.Issues = append(rep.Issues, DatasetIssue{
				Severity: "warning",
				Code:     "duplicate_input_in_split",
				Message:  fmt.Sprintf("multiple cases share identical normalized input: %v", ids),
				CaseIDs:  ids,
			})
		}
	}

	if rep.HoldoutCases == 0 && rep.LiveCases == 0 {
		rep.Issues = append(rep.Issues, DatasetIssue{
			Severity: "warning",
			Code:     "no_holdout_cases",
			Message:  "suite has no holdout cases; cannot perform an unbiased release gate",
		})
	} else if rep.HoldoutCases > 0 && rep.HoldoutCases < 20 {
		rep.Issues = append(rep.Issues, DatasetIssue{
			Severity: "warning",
			Code:     "small_holdout_sample",
			Message:  fmt.Sprintf("holdout has only %d cases; confidence intervals will be wide (recommended: >= 20-50 representative cases depending on risk)", rep.HoldoutCases),
		})
	}

	if rep.HoldoutCases > 0 && rep.HoldoutCritical == 0 && rep.DevCritical > 0 {
		rep.Healthy = false
		rep.Issues = append(rep.Issues, DatasetIssue{
			Severity: "error",
			Code:     "critical_only_in_dev",
			Message:  fmt.Sprintf("critical cases exist only in dev (%d) and none in holdout; holdout release gate will not test critical failures", rep.DevCritical),
		})
	} else if rep.HoldoutCases > 0 && rep.HoldoutCritical == 0 {
		rep.Issues = append(rep.Issues, DatasetIssue{
			Severity: "warning",
			Code:     "no_critical_cases_in_holdout",
			Message:  "no cases are flagged critical in holdout; mark high-impact business failure modes as critical",
		})
	}

	if s.Repeats > 1 {
		for _, v := range s.Variants {
			if v.Provider == "replay" {
				rep.Issues = append(rep.Issues, DatasetIssue{
					Severity: "warning",
					Code:     "replay_repeats_inflation",
					Message:  fmt.Sprintf("variant %q uses static replay with repeats=%d; repeated outputs are not independent observations", v.ID, s.Repeats),
				})
			}
		}
	}

	return rep
}
