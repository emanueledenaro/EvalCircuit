package eval

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
)

// Export only: no network or spending. The provider returns a JSONL result for each custom ID.
func BatchPayload(s Suite, split, variant string) (map[string]any, error) {
	if e := Valid(s); e != nil {
		return nil, e
	}
	var requests []map[string]any
	for vi, v := range s.Variants {
		if variant != "" && v.ID != variant {
			continue
		}
		if v.Provider != "anthropic" {
			continue
		}
		for ci, c := range s.Cases {
			if c.Split != split && !(split == "all" && c.Split != "live") {
				continue
			}
			input, err := FormatValue(c.Input)
			if err != nil {
				return nil, WrapError(ErrorKindExecution, fmt.Sprintf("marshal batch input for case %s: %v", c.ID, err), err)
			}
			for n := 1; n <= s.Repeats; n++ {
				p := map[string]any{"model": v.Model, "max_tokens": v.MaxTokens, "messages": []map[string]string{{"role": "user", "content": input}}}
				if v.Prompt != "" {
					p["system"] = v.Prompt
				}
				requests = append(requests, map[string]any{"custom_id": fmt.Sprintf("v%d-c%d-r%d", vi, ci, n), "params": p})
			}
		}
	}
	if len(requests) == 0 {
		return nil, fmt.Errorf("nessuna richiesta Anthropic nello split")
	}
	return map[string]any{"requests": requests}, nil
}

// ImportBatchResults maps provider custom IDs back to case/variant/repetition.
// Missing or non-successful rows remain absent and fail the run.
func ImportBatchResults(r io.Reader, s Suite) (map[string]Result, error) {
	scan := bufio.NewScanner(r)
	scan.Buffer(make([]byte, 64*1024), 8*1024*1024)
	out := map[string]Result{}
	seen := map[string]bool{}
	for scan.Scan() {
		var row struct {
			ID     string `json:"custom_id"`
			Result struct {
				Type    string          `json:"type"`
				Message json.RawMessage `json:"message"`
			} `json:"result"`
		}
		if e := json.Unmarshal(scan.Bytes(), &row); e != nil {
			return nil, e
		}
		var v, c, n int
		if _, e := fmt.Sscanf(row.ID, "v%d-c%d-r%d", &v, &c, &n); e != nil || row.ID != fmt.Sprintf("v%d-c%d-r%d", v, c, n) || v < 0 || c < 0 || v >= len(s.Variants) || c >= len(s.Cases) || n < 1 || n > s.Repeats {
			return nil, fmt.Errorf("batch custom ID non valido: %s", row.ID)
		}
		key := Key(s.Variants[v].ID, s.Cases[c].ID, n)
		if seen[key] {
			return nil, fmt.Errorf("batch ID duplicato")
		}
		seen[key] = true
		if row.Result.Type == "succeeded" {
			a, e := ParseAnthropic(row.Result.Message)
			if e == nil {
				out[key] = a
			}
		}
	}
	return out, scan.Err()
}
