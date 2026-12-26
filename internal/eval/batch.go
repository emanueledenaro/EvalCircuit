package eval

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
)

// BatchCustomID returns a stable, Anthropic-safe custom_id derived from the logical
// (variantID, caseID, repeat) tuple rather than slice positions.
func BatchCustomID(variantID, caseID string, repeat int) string {
	payload, _ := json.Marshal([]any{"evalcircuit-batch-v1", variantID, caseID, repeat})
	sum := sha256.Sum256(payload)
	return "ec-" + hex.EncodeToString(sum[:12])
}

// Export only: no network or spending. The provider returns a JSONL result for each custom ID.
func BatchPayload(s Suite, split, variant string) (map[string]any, error) {
	if e := Valid(s); e != nil {
		return nil, e
	}
	if split != "all" && split != "dev" && split != "holdout" && split != "live" {
		return nil, NewErrorf(ErrorKindConfig, "invalid split: %s", split)
	}
	var requests []map[string]any
	seen := map[string]bool{}
	for _, v := range s.Variants {
		if variant != "" && v.ID != variant {
			continue
		}
		if v.Provider != "anthropic" {
			continue
		}
		for _, c := range s.Cases {
			if c.Split != split && !(split == "all" && c.Split != "live") {
				continue
			}
			input, err := FormatValue(c.Input)
			if err != nil {
				return nil, WrapError(ErrorKindExecution, fmt.Sprintf("marshal batch input for case %s: %v", c.ID, err), err)
			}
			for n := 1; n <= s.Repeats; n++ {
				id := BatchCustomID(v.ID, c.ID, n)
				if seen[id] {
					return nil, NewErrorf(ErrorKindIntegrity, "duplicate batch custom_id collision: %s", id)
				}
				seen[id] = true
				p := map[string]any{
					"model":      v.Model,
					"max_tokens": v.MaxTokens,
					"messages":   []map[string]string{{"role": "user", "content": input}},
				}
				if v.Prompt != "" {
					p["system"] = v.Prompt
				}
				requests = append(requests, map[string]any{
					"custom_id": id,
					"params":    p,
				})
			}
		}
	}
	if len(requests) == 0 {
		return nil, NewError(ErrorKindConfig, "no Anthropic requests in split")
	}
	return map[string]any{"requests": requests}, nil
}

// ImportBatchResults maps stable provider custom IDs back to logical case/variant/repeat keys.
// Reordering suite variants or cases between export and import preserves exact association.
// Missing or non-successful rows remain absent and fail the run.
func ImportBatchResults(r io.Reader, s Suite) (map[string]Result, error) {
	if err := Valid(s); err != nil {
		return nil, err
	}
	validIDs := make(map[string]string, len(s.Variants)*len(s.Cases)*s.Repeats)
	for _, v := range s.Variants {
		for _, c := range s.Cases {
			for n := 1; n <= s.Repeats; n++ {
				validIDs[BatchCustomID(v.ID, c.ID, n)] = Key(v.ID, c.ID, n)
			}
		}
	}
	scan := bufio.NewScanner(r)
	scan.Buffer(make([]byte, 64*1024), 8*1024*1024)
	out := map[string]Result{}
	seen := map[string]bool{}
	for scan.Scan() {
		line := scan.Bytes()
		if len(line) == 0 {
			continue
		}
		var row struct {
			ID     string `json:"custom_id"`
			Result struct {
				Type    string          `json:"type"`
				Message json.RawMessage `json:"message"`
			} `json:"result"`
		}
		if e := json.Unmarshal(line, &row); e != nil {
			return nil, WrapError(ErrorKindExecution, fmt.Sprintf("invalid batch JSONL line: %v", e), e)
		}
		key, ok := validIDs[row.ID]
		if !ok {
			return nil, NewErrorf(ErrorKindIntegrity, "unknown or mismatched batch custom_id: %s", row.ID)
		}
		if seen[key] {
			return nil, NewErrorf(ErrorKindIntegrity, "duplicate batch custom_id: %s", row.ID)
		}
		seen[key] = true
		if row.Result.Type == "succeeded" {
			a, e := ParseAnthropic(row.Result.Message)
			if e == nil {
				out[key] = a
			}
		}
	}
	if err := scan.Err(); err != nil {
		return nil, WrapError(ErrorKindExecution, fmt.Sprintf("read batch JSONL: %v", err), err)
	}
	return out, nil
}
