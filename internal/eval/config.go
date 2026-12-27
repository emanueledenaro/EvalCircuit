package eval

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/url"
	"regexp"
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
	ID             string   `json:"id"`
	Provider       string   `json:"provider"`
	Model          string   `json:"model,omitempty"`
	Prompt         string   `json:"prompt,omitempty"`
	Endpoint       string   `json:"endpoint,omitempty"`
	KeyEnv         string   `json:"key_env,omitempty"`
	MaxTokens      int      `json:"max_tokens,omitempty"`
	Temperature    *float64 `json:"temperature,omitempty"`
	TopP           *float64 `json:"top_p,omitempty"`
	ResponseFormat string   `json:"response_format,omitempty"`
	InputUSD       *float64 `json:"input_usd_per_million,omitempty"`
	OutputUSD      *float64 `json:"output_usd_per_million,omitempty"`
}
type Grader struct {
	ID             string         `json:"id"`
	Type           string         `json:"type"`
	Path           string         `json:"path,omitempty"`
	Value          any            `json:"value,omitempty"`
	Pattern        string         `json:"pattern,omitempty"`
	Schema         map[string]any `json:"schema,omitempty"`
	Rubric         string         `json:"rubric,omitempty"`
	Criteria       []string       `json:"criteria,omitempty"`
	Threshold      *float64       `json:"threshold,omitempty"`
	MaxToolCalls   int            `json:"max_tool_calls,omitempty"`
	Ordered        bool           `json:"ordered,omitempty"`
	RequiredTools  []string       `json:"required_tools,omitempty"`
	ForbiddenTools []string       `json:"forbidden_tools,omitempty"`
}
type Case struct {
	ID            string            `json:"id"`
	Split         string            `json:"split"`
	Category      string            `json:"category"`
	Critical      bool              `json:"critical,omitempty"`
	Input         any               `json:"input"`
	Messages      []Message         `json:"messages,omitempty"`
	Context       []string          `json:"context,omitempty"`
	Expected      any               `json:"expected"`
	ExpectedTools []ToolCall        `json:"expected_tools,omitempty"`
	Graders       []Grader          `json:"graders,omitempty"`
	Replay        map[string]Result `json:"replay,omitempty"`
}
type Result struct {
	Output        any        `json:"output"`
	ToolCalls     []ToolCall `json:"tool_calls,omitempty"`
	InputTokens   *int       `json:"input_tokens,omitempty"`
	OutputTokens  *int       `json:"output_tokens,omitempty"`
	LatencyMS     float64    `json:"latency_ms,omitempty"`
	ModelResolved string     `json:"model_resolved,omitempty"`
	StopReason    string     `json:"stop_reason,omitempty"`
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
// HashJSON marshals v as JSON and returns its SHA-256 hex digest, failing closed on marshal errors.
func HashJSON(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", WrapError(ErrorKindExecution, fmt.Sprintf("marshal JSON for hash: %v", err), err)
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:]), nil
}

// Hash returns the SHA-256 hex digest of v's JSON encoding.
// If v cannot be marshaled to JSON, it returns a domain-separated non-colliding digest.
func Hash(v any) string {
	h, err := HashJSON(v)
	if err != nil {
		sum := sha256.Sum256([]byte(fmt.Sprintf("evalcircuit:unmarshalable:%T:%v", v, err)))
		return hex.EncodeToString(sum[:])
	}
	return h
}

func Valid(s Suite) error {
	if s.Version != 1 || strings.TrimSpace(s.Name) == "" || strings.TrimSpace(s.Objective) == "" {
		return NewError(ErrorKindConfig, "version 1, name, and objective are required")
	}
	if !bounded(s.Floor, 0, 100) || !bounded(s.MaxRegression, 0, 100) || !nonNegativeFinite(s.MaxP95MS) || (s.MaxCostPerCorrect != nil && !bounded(*s.MaxCostPerCorrect, 0, 1e9)) {
		return NewError(ErrorKindConfig, "invalid thresholds")
	}
	if s.Repeats < 1 || s.Repeats > 20 || s.Workers < 1 || s.Workers > 32 || s.TimeoutSeconds < 1 || s.TimeoutSeconds > 600 {
		return NewError(ErrorKindConfig, "repeats must be 1-20, workers 1-32, timeout_seconds 1-600")
	}
	if len(s.Variants) == 0 || len(s.Cases) == 0 || len(s.Graders) == 0 {
		return NewError(ErrorKindConfig, "at least one variant, case, and grader are required")
	}
	if len(s.Cases)*len(s.Variants)*s.Repeats > 100000 {
		return NewError(ErrorKindConfig, "suite exceeds maximum 100000 trials")
	}
	ids := map[string]bool{}
	for _, v := range s.Variants {
		if !validID(v.ID) || ids[v.ID] {
			return NewErrorf(ErrorKindConfig, "invalid or duplicate variant ID: %q", v.ID)
		}
		ids[v.ID] = true
		if err := validVariant(v); err != nil {
			return err
		}
	}
	suiteGraderIDs := map[string]bool{}
	for _, g := range s.Graders {
		if !validID(g.ID) || suiteGraderIDs[g.ID] {
			return NewErrorf(ErrorKindConfig, "invalid or duplicate grader ID: %q", g.ID)
		}
		suiteGraderIDs[g.ID] = true
		if err := validGrader(g, s.Judge); err != nil {
			return err
		}
	}
	if s.Judge != nil {
		if s.Judge.ID != "" && !validID(s.Judge.ID) {
			return NewErrorf(ErrorKindConfig, "invalid judge ID: %q", s.Judge.ID)
		}
		if s.Judge.Provider == "replay" {
			return NewError(ErrorKindConfig, "judge provider must be http, anthropic, openai, or a registered network provider")
		}
		if err := validVariant(*s.Judge); err != nil {
			return err
		}
	}
	ids = map[string]bool{}
	for _, c := range s.Cases {
		if !validID(c.ID) || ids[c.ID] || (c.Split != "dev" && c.Split != "holdout" && c.Split != "live") {
			return NewErrorf(ErrorKindConfig, "invalid or duplicate case ID or split: %q", c.ID)
		}
		ids[c.ID] = true
		if len(s.Graders)+len(c.Graders) > maxGradersPerCase {
			return NewErrorf(ErrorKindConfig, "case %q has more than %d graders, counting those of the suite", c.ID, maxGradersPerCase)
		}
		caseGraderIDs := map[string]bool{}
		for _, g := range c.Graders {
			if !validID(g.ID) || caseGraderIDs[g.ID] || suiteGraderIDs[g.ID] {
				return NewErrorf(ErrorKindConfig, "invalid, duplicate, or colliding per-case grader ID %q in case %q", g.ID, c.ID)
			}
			caseGraderIDs[g.ID] = true
			if err := validGrader(g, s.Judge); err != nil {
				return err
			}
		}
		for _, m := range c.Messages {
			if m.Role != "user" && m.Role != "assistant" && m.Role != "system" {
				return NewErrorf(ErrorKindConfig, "invalid message role %q in case %q", m.Role, c.ID)
			}
		}
		for variantID, res := range c.Replay {
			if !nonNegativeFinite(res.LatencyMS) {
				return NewErrorf(ErrorKindConfig, "invalid replay latency_ms for case %q variant %q", c.ID, variantID)
			}
		}
	}
	return nil
}

func validGrader(g Grader, judge *Variant) error {
	if g.Threshold != nil && !bounded(*g.Threshold, 0, 1) {
		return NewErrorf(ErrorKindConfig, "grader %q threshold must be between 0 and 1", g.ID)
	}
	if g.MaxToolCalls < 0 {
		return NewErrorf(ErrorKindConfig, "grader %q max_tool_calls must be >= 0", g.ID)
	}
	switch g.Type {
	case "exact", "contains", "not_contains", "human", "tool_calls", "rag_groundedness", "rag_context_recall":
	case "field":
		if len(g.Path) > maxPointerBytes {
			return NewErrorf(ErrorKindConfig, "field grader %q has a path longer than %d bytes", g.ID, maxPointerBytes)
		}
		if !validFieldPointer(g.Path) {
			return NewErrorf(ErrorKindConfig, "field grader %q requires a valid RFC 6901 JSON pointer starting with /", g.ID)
		}
	case "regex":
		pattern := g.Pattern
		if pattern == "" {
			if s, ok := g.Value.(string); ok {
				pattern = s
			}
		}
		if pattern == "" {
			return NewErrorf(ErrorKindConfig, "regex grader %q requires pattern or string value", g.ID)
		}
		if _, err := regexp.Compile(pattern); err != nil {
			return NewErrorf(ErrorKindConfig, "invalid regex pattern in grader %q: %v", g.ID, err)
		}
	case "json_schema":
		if err := ValidateJSONSchemaDefinition(g.Schema, "$"); err != nil {
			return NewErrorf(ErrorKindConfig, "json_schema grader %q invalid: %v", g.ID, err)
		}
	case "judge":
		if judge == nil || (g.Rubric == "" && len(g.Criteria) == 0) {
			return NewError(ErrorKindConfig, "judge configuration and rubric or criteria are required")
		}
	default:
		if !HasGrader(g.Type) {
			return NewErrorf(ErrorKindConfig, "unsupported grader type: %s", g.Type)
		}
	}
	return nil
}

func bounded(x, min, max float64) bool {
	return !math.IsNaN(x) && !math.IsInf(x, 0) && x >= min && x <= max
}

func nonNegativeFinite(x float64) bool {
	return !math.IsNaN(x) && !math.IsInf(x, 0) && x >= 0
}

// validID checks whether id matches ^[a-zA-Z0-9._:-]{1,128}$.
func validID(id string) bool {
	if len(id) == 0 || len(id) > 128 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '.' || c == '_' || c == ':' || c == '-') {
			return false
		}
	}
	return true
}

// validFieldPointer validates an RFC 6901 JSON Pointer starting with "/".
func validFieldPointer(path string) bool {
	if path == "" || path[0] != '/' {
		return false
	}
	for i := 1; i < len(path); i++ {
		if path[i] == '~' {
			if i+1 >= len(path) || (path[i+1] != '0' && path[i+1] != '1') {
				return false
			}
			i++
		}
	}
	return true
}

const (
	// Every answer goes through every check, so their number multiplies time and memory.
	maxGradersPerCase = 100
	maxPointerBytes   = 1024
)

// validKeyEnv and validEndpoint accept only characters with no meaning in a
// shell. These two values end up in the commands that people and assistants
// copy into a terminal, and a suite can come from someone else.
func validKeyEnv(name string) bool {
	return name == "" || validID(name) && !strings.Contains(name, ":")
}

func validEndpoint(endpoint string) bool {
	if endpoint == "" {
		return true
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return false
	}
	for _, c := range u.Host {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune(".-_:[]", c)) {
			return false
		}
	}
	return true
}

func validVariant(v Variant) error {
	if !validKeyEnv(v.KeyEnv) {
		return NewErrorf(ErrorKindConfig, "key_env of %q can have only letters, digits, dot, dash and underscore", v.ID)
	}
	if !validEndpoint(v.Endpoint) {
		return NewErrorf(ErrorKindConfig, "endpoint of %q is not a plain address", v.ID)
	}
	for _, p := range []*float64{v.InputUSD, v.OutputUSD} {
		if p != nil && !bounded(*p, 0, 1e9) {
			return NewErrorf(ErrorKindConfig, "invalid token pricing for %s", v.ID)
		}
	}
	if v.Temperature != nil && !bounded(*v.Temperature, 0, 2) {
		return NewErrorf(ErrorKindConfig, "temperature must be 0-2 for %s", v.ID)
	}
	if v.TopP != nil && !bounded(*v.TopP, 0, 1) {
		return NewErrorf(ErrorKindConfig, "top_p must be 0-1 for %s", v.ID)
	}
	if v.ResponseFormat != "" && v.ResponseFormat != "text" && v.ResponseFormat != "json" {
		return NewErrorf(ErrorKindConfig, "response_format must be text or json for %s", v.ID)
	}
	switch v.Provider {
	case "replay":
	case "http":
		if v.Endpoint == "" {
			return NewErrorf(ErrorKindConfig, "endpoint is required for %s", v.ID)
		}
	case "anthropic":
		if v.Model == "" || v.MaxTokens < 1 || v.MaxTokens > 65536 {
			return NewErrorf(ErrorKindConfig, "model and max_tokens (1-65536) are required for %s", v.ID)
		}
	case "openai":
		if v.Model == "" {
			return NewErrorf(ErrorKindConfig, "model is required for %s", v.ID)
		}
		if v.MaxTokens < 0 || v.MaxTokens > 65536 {
			return NewErrorf(ErrorKindConfig, "max_tokens must be 0-65536 for %s", v.ID)
		}
	default:
		if !HasProvider(v.Provider) {
			return NewErrorf(ErrorKindConfig, "unknown provider: %s", v.Provider)
		}
	}
	return nil
}
