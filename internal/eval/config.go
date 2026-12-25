package eval

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"strings"
)

type Suite struct {
	Version           int       `json:"version"`
	Name              string    `json:"name"`
	Objective         string    `json:"objective"`
	Floor             float64   `json:"accuracy_floor"`
	MaxRegression     float64   `json:"max_regression_pp"`
	MaxP95MS          float64   `json:"max_p95_ms,omitempty"`
	MaxCostPerCorrect *float64  `json:"max_cost_per_correct_usd,omitempty"`
	Repeats           int       `json:"repeats"`
	Workers           int       `json:"workers"`
	TimeoutSeconds    int       `json:"timeout_seconds"`
	Variants          []Variant `json:"variants"`
	Graders           []Grader  `json:"graders"`
	Judge             *Variant  `json:"judge,omitempty"`
	Cases             []Case    `json:"cases"`
}
type Variant struct {
	ID        string   `json:"id"`
	Provider  string   `json:"provider"`
	Model     string   `json:"model,omitempty"`
	Prompt    string   `json:"prompt,omitempty"`
	Endpoint  string   `json:"endpoint,omitempty"`
	KeyEnv    string   `json:"key_env,omitempty"`
	MaxTokens int      `json:"max_tokens,omitempty"`
	InputUSD  *float64 `json:"input_usd_per_million,omitempty"`
	OutputUSD *float64 `json:"output_usd_per_million,omitempty"`
}
type Grader struct {
	ID     string `json:"id"`
	Type   string `json:"type"`
	Path   string `json:"path,omitempty"`
	Value  any    `json:"value,omitempty"`
	Rubric string `json:"rubric,omitempty"`
}
type Case struct {
	ID       string            `json:"id"`
	Split    string            `json:"split"`
	Category string            `json:"category"`
	Critical bool              `json:"critical,omitempty"`
	Input    any               `json:"input"`
	Expected any               `json:"expected"`
	Replay   map[string]Result `json:"replay,omitempty"`
}
type Result struct {
	Output       any     `json:"output"`
	InputTokens  *int    `json:"input_tokens,omitempty"`
	OutputTokens *int    `json:"output_tokens,omitempty"`
	LatencyMS    float64 `json:"latency_ms,omitempty"`
}

func Decode(r io.Reader, dst any) error {
	d := json.NewDecoder(r)
	d.DisallowUnknownFields()
	d.UseNumber()
	if err := d.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF {
		return fmt.Errorf("trailing JSON")
	}
	return nil
}
func Hash(v any) string {
	b, _ := json.Marshal(v)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
func Valid(s Suite) error {
	if s.Version != 1 || strings.TrimSpace(s.Name) == "" || strings.TrimSpace(s.Objective) == "" {
		return fmt.Errorf("version 1, nome e obiettivo obbligatori")
	}
	if !bounded(s.Floor, 0, 100) || !bounded(s.MaxRegression, 0, 100) || s.MaxP95MS < 0 || (s.MaxCostPerCorrect != nil && !bounded(*s.MaxCostPerCorrect, 0, 1e9)) {
		return fmt.Errorf("soglie non valide")
	}
	if s.Repeats < 1 || s.Repeats > 20 || s.Workers < 1 || s.Workers > 32 || s.TimeoutSeconds < 1 || s.TimeoutSeconds > 600 {
		return fmt.Errorf("repeats 1-20, workers 1-32, timeout 1-600")
	}
	if len(s.Variants) == 0 || len(s.Cases) == 0 || len(s.Graders) == 0 {
		return fmt.Errorf("servono almeno variante, caso e grader")
	}
	if len(s.Cases)*len(s.Variants)*s.Repeats > 100000 {
		return fmt.Errorf("suite troppo grande")
	}
	ids := map[string]bool{}
	for _, v := range s.Variants {
		if ids[v.ID] || v.ID == "" {
			return fmt.Errorf("ID variante duplicato o vuoto")
		}
		ids[v.ID] = true
		if err := validVariant(v); err != nil {
			return err
		}
	}
	ids = map[string]bool{}
	for _, g := range s.Graders {
		if ids[g.ID] || g.ID == "" {
			return fmt.Errorf("ID grader duplicato o vuoto")
		}
		ids[g.ID] = true
		switch g.Type {
		case "exact", "field", "contains", "human":
		case "judge":
			if s.Judge == nil || g.Rubric == "" {
				return fmt.Errorf("judge e rubric necessari")
			}
		default:
			return fmt.Errorf("grader non supportato: %s", g.Type)
		}
		if g.Type == "field" && g.Path == "" {
			return fmt.Errorf("field richiede JSON pointer")
		}
	}
	if s.Judge != nil {
		if s.Judge.Provider == "replay" {
			return fmt.Errorf("judge deve essere http o anthropic")
		}
		if err := validVariant(*s.Judge); err != nil {
			return err
		}
	}
	ids = map[string]bool{}
	for _, c := range s.Cases {
		if c.ID == "" || ids[c.ID] || (c.Split != "dev" && c.Split != "holdout" && c.Split != "live") {
			return fmt.Errorf("ID caso duplicato o split non valido: %s", c.ID)
		}
		ids[c.ID] = true
	}
	return nil
}
func bounded(x, min, max float64) bool {
	return !math.IsNaN(x) && !math.IsInf(x, 0) && x >= min && x <= max
}
func validVariant(v Variant) error {
	for _, p := range []*float64{v.InputUSD, v.OutputUSD} {
		if p != nil && !bounded(*p, 0, 1e9) {
			return fmt.Errorf("tariffa invalida per %s", v.ID)
		}
	}
	switch v.Provider {
	case "replay":
	case "http":
		if v.Endpoint == "" {
			return fmt.Errorf("endpoint richiesto per %s", v.ID)
		}
	case "anthropic":
		if v.Model == "" || v.MaxTokens < 1 || v.MaxTokens > 65536 {
			return fmt.Errorf("model e max_tokens richiesti per %s", v.ID)
		}
	default:
		return fmt.Errorf("provider sconosciuto: %s", v.Provider)
	}
	return nil
}
