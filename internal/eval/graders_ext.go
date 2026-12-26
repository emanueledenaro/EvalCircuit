package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"regexp"
	"strings"
	"sync"
)

// GraderImpl defines an extensible evaluation grader contract.
type GraderImpl interface {
	Type() string
	Grade(ctx context.Context, r Runner, s Suite, g Grader, c Case, a Result, review map[string]Review, key string) Verdict
}

// GraderFunc adapts a function to GraderImpl.
type GraderFunc struct {
	TypeName string
	Fn       func(ctx context.Context, r Runner, s Suite, g Grader, c Case, a Result, review map[string]Review, key string) Verdict
}

func (gf GraderFunc) Type() string { return gf.TypeName }
func (gf GraderFunc) Grade(ctx context.Context, r Runner, s Suite, g Grader, c Case, a Result, review map[string]Review, key string) Verdict {
	return gf.Fn(ctx, r, s, g, c, a, review, key)
}

var (
	gradersMu      sync.RWMutex
	defaultGraders = map[string]GraderImpl{}
)

func init() {
	RegisterGrader(GraderFunc{TypeName: "exact", Fn: gradeExact})
	RegisterGrader(GraderFunc{TypeName: "field", Fn: gradeField})
	RegisterGrader(GraderFunc{TypeName: "contains", Fn: gradeContains})
	RegisterGrader(GraderFunc{TypeName: "not_contains", Fn: gradeNotContains})
	RegisterGrader(GraderFunc{TypeName: "regex", Fn: gradeRegex})
	RegisterGrader(GraderFunc{TypeName: "json_schema", Fn: gradeJSONSchema})
	RegisterGrader(GraderFunc{TypeName: "human", Fn: gradeHuman})
	RegisterGrader(GraderFunc{TypeName: "judge", Fn: gradeJudge})
}

// RegisterGrader registers or overrides a grader implementation by type name (thread-safe).
func RegisterGrader(impl GraderImpl) {
	if impl == nil || impl.Type() == "" {
		return
	}
	gradersMu.Lock()
	defer gradersMu.Unlock()
	defaultGraders[impl.Type()] = impl
}

// HasGrader reports whether a grader implementation is registered for typeName.
func HasGrader(typeName string) bool {
	gradersMu.RLock()
	defer gradersMu.RUnlock()
	_, ok := defaultGraders[typeName]
	return ok
}

func getGrader(typeName string) (GraderImpl, bool) {
	gradersMu.RLock()
	defer gradersMu.RUnlock()
	impl, ok := defaultGraders[typeName]
	return impl, ok
}

// canonicalizeJSON normalizes JSON numbers (e.g. 2 vs 2.0 vs 2.00) so structurally
// equal numbers compare identical without floating-point precision loss.
func canonicalizeJSON(v any) any {
	switch x := v.(type) {
	case json.Number:
		if r, ok := new(big.Rat).SetString(x.String()); ok {
			return "num:" + r.RatString()
		}
		return x.String()
	case int:
		return "num:" + big.NewRat(int64(x), 1).RatString()
	case int64:
		return "num:" + big.NewRat(x, 1).RatString()
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return fmt.Sprintf("float:%v", x)
		}
		if r, ok := new(big.Rat).SetString(fmt.Sprintf("%g", x)); ok {
			return "num:" + r.RatString()
		}
		return x
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = canonicalizeJSON(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = canonicalizeJSON(val)
		}
		return out
	default:
		return v
	}
}

// Equal reports canonical JSON equality, treating numerically identical JSON numbers
// (such as 2 and 2.0) as equal while keeping null distinct from missing keys.
func Equal(a, b any) bool {
	ha, err := HashJSON(canonicalizeJSON(a))
	if err != nil {
		return false
	}
	hb, err := HashJSON(canonicalizeJSON(b))
	if err != nil {
		return false
	}
	return ha == hb
}

func gradeNotContains(_ context.Context, _ Runner, _ Suite, g Grader, c Case, a Result, _ map[string]Review, _ string) Verdict {
	out := Verdict{ID: g.ID, Verdict: "incorrect", Reason: "forbidden keyword check"}
	needle := g.Value
	if needle == nil {
		needle = c.Expected
	}
	if needle == nil {
		out.Verdict = "unknown"
		out.ErrorKind = ErrorKindConfig
		out.Reason = "empty not_contains criterion"
		return out
	}
	needleStr, err := FormatValue(needle)
	if err != nil || needleStr == "" {
		out.Verdict = "unknown"
		out.ErrorKind = ErrorKindConfig
		out.Reason = "invalid not_contains criterion"
		return out
	}
	outputStr, err := FormatValue(a.Output)
	if err != nil {
		out.Verdict = "unknown"
		out.ErrorKind = ErrorKindOf(err)
		out.Reason = err.Error()
		return out
	}
	if !strings.Contains(strings.ToLower(outputStr), strings.ToLower(needleStr)) {
		out.Verdict = "correct"
	} else {
		out.Reason = "output contained forbidden term"
	}
	return out
}

func gradeRegex(_ context.Context, _ Runner, _ Suite, g Grader, _ Case, a Result, _ map[string]Review, _ string) Verdict {
	out := Verdict{ID: g.ID, Verdict: "incorrect", Reason: "regex match"}
	pattern := g.Pattern
	if pattern == "" && g.Value != nil {
		if s, ok := g.Value.(string); ok {
			pattern = s
		}
	}
	if pattern == "" {
		out.Verdict = "unknown"
		out.ErrorKind = ErrorKindConfig
		out.Reason = "regex pattern is required"
		return out
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		out.Verdict = "unknown"
		out.ErrorKind = ErrorKindConfig
		out.Reason = fmt.Sprintf("invalid regex: %v", err)
		return out
	}
	outputStr, err := FormatValue(a.Output)
	if err != nil {
		out.Verdict = "unknown"
		out.ErrorKind = ErrorKindOf(err)
		out.Reason = err.Error()
		return out
	}
	if re.MatchString(outputStr) {
		out.Verdict = "correct"
	}
	return out
}

var supportedJSONSchemaKeywords = map[string]bool{
	"type":                 true,
	"required":             true,
	"properties":           true,
	"additionalProperties": true,
	"enum":                 true,
	"minimum":              true,
	"maximum":              true,
	"minLength":            true,
	"maxLength":            true,
	"items":                true,
}

var validJSONSchemaTypes = map[string]bool{
	"null":    true,
	"boolean": true,
	"string":  true,
	"number":  true,
	"integer": true,
	"object":  true,
	"array":   true,
}

// ValidateJSONSchemaDefinition fails closed if schema uses unsupported keywords or invalid types
// so operators never get silent false positives from unimplemented JSON Schema features.
func ValidateJSONSchemaDefinition(schema map[string]any, path string) error {
	if len(schema) == 0 {
		return NewErrorf(ErrorKindConfig, "%s: schema object must not be empty", path)
	}
	for k, v := range schema {
		if !supportedJSONSchemaKeywords[k] {
			return NewErrorf(ErrorKindConfig, "%s: unsupported json_schema keyword %q", path, k)
		}
		switch k {
		case "type":
			switch t := v.(type) {
			case string:
				if !validJSONSchemaTypes[t] {
					return NewErrorf(ErrorKindConfig, "%s: invalid json_schema type %q", path, t)
				}
			case []any:
				if len(t) == 0 {
					return NewErrorf(ErrorKindConfig, "%s: json_schema type array must not be empty", path)
				}
				for _, elem := range t {
					s, ok := elem.(string)
					if !ok || !validJSONSchemaTypes[s] {
						return NewErrorf(ErrorKindConfig, "%s: invalid json_schema union type %v", path, elem)
					}
				}
			default:
				return NewErrorf(ErrorKindConfig, "%s: json_schema type must be string or array of strings", path)
			}
		case "additionalProperties":
			if _, ok := v.(bool); !ok {
				return NewErrorf(ErrorKindConfig, "%s: additionalProperties must be boolean", path)
			}
		case "required":
			arr, ok := v.([]any)
			if !ok {
				return NewErrorf(ErrorKindConfig, "%s: required must be an array of strings", path)
			}
			for _, elem := range arr {
				if _, ok := elem.(string); !ok {
					return NewErrorf(ErrorKindConfig, "%s: required entries must be strings", path)
				}
			}
		case "enum":
			if arr, ok := v.([]any); !ok || len(arr) == 0 {
				return NewErrorf(ErrorKindConfig, "%s: enum must be a non-empty array", path)
			}
		case "minimum", "maximum", "minLength", "maxLength":
			if _, ok := toSchemaFloat(v); !ok {
				return NewErrorf(ErrorKindConfig, "%s: %s must be a finite number", path, k)
			}
		case "properties":
			props, ok := v.(map[string]any)
			if !ok {
				return NewErrorf(ErrorKindConfig, "%s: properties must be an object", path)
			}
			for pk, pv := range props {
				sub, ok := pv.(map[string]any)
				if !ok {
					return NewErrorf(ErrorKindConfig, "%s.properties.%s must be a schema object", path, pk)
				}
				if err := ValidateJSONSchemaDefinition(sub, path+".properties."+pk); err != nil {
					return err
				}
			}
		case "items":
			sub, ok := v.(map[string]any)
			if !ok {
				return NewErrorf(ErrorKindConfig, "%s.items must be a schema object", path)
			}
			if err := ValidateJSONSchemaDefinition(sub, path+".items"); err != nil {
				return err
			}
		}
	}
	return nil
}

func gradeJSONSchema(_ context.Context, _ Runner, _ Suite, g Grader, _ Case, a Result, _ map[string]Review, _ string) Verdict {
	out := Verdict{ID: g.ID, Verdict: "incorrect", Reason: "json_schema"}
	if err := ValidateJSONSchemaDefinition(g.Schema, "$"); err != nil {
		out.Verdict = "unknown"
		out.ErrorKind = ErrorKindConfig
		out.Reason = err.Error()
		return out
	}
	if err := validateJSONSchema(a.Output, g.Schema, "$"); err != nil {
		out.Reason = err.Error()
		return out
	}
	out.Verdict = "correct"
	return out
}

// validateJSONSchema enforces the strictly validated JSON Schema subset:
// type (string or union array), required, properties, additionalProperties (bool),
// enum, minimum, maximum, minLength, maxLength, items.
func validateJSONSchema(val any, schema map[string]any, path string) error {
	if rawType, exists := schema["type"]; exists {
		switch t := rawType.(type) {
		case string:
			if !matchesJSONType(val, t) {
				return fmt.Errorf("%s: expected type %s", path, t)
			}
		case []any:
			matched := false
			for _, elem := range t {
				if ts, ok := elem.(string); ok && matchesJSONType(val, ts) {
					matched = true
					break
				}
			}
			if !matched {
				return fmt.Errorf("%s: value did not match allowed types %v", path, t)
			}
		}
	}
	if enumVals, ok := schema["enum"].([]any); ok {
		found := false
		for _, candidate := range enumVals {
			if Equal(val, candidate) {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("%s: value not in enum", path)
		}
	}
	if s, ok := val.(string); ok {
		if minL, ok := toSchemaFloat(schema["minLength"]); ok && float64(len([]rune(s))) < minL {
			return fmt.Errorf("%s: length below minLength", path)
		}
		if maxL, ok := toSchemaFloat(schema["maxLength"]); ok && float64(len([]rune(s))) > maxL {
			return fmt.Errorf("%s: length above maxLength", path)
		}
	}
	if num, ok := toSchemaFloat(val); ok {
		if minV, ok := toSchemaFloat(schema["minimum"]); ok && num < minV {
			return fmt.Errorf("%s: value below minimum", path)
		}
		if maxV, ok := toSchemaFloat(schema["maximum"]); ok && num > maxV {
			return fmt.Errorf("%s: value above maximum", path)
		}
	}
	if obj, ok := val.(map[string]any); ok {
		if reqRaw, ok := schema["required"].([]any); ok {
			for _, r := range reqRaw {
				key, ok := r.(string)
				if !ok {
					continue
				}
				if _, exists := obj[key]; !exists {
					return fmt.Errorf("%s: missing required property %q", path, key)
				}
			}
		}
		props, _ := schema["properties"].(map[string]any)
		if addl, ok := schema["additionalProperties"].(bool); ok && !addl {
			for k := range obj {
				if _, allowed := props[k]; !allowed {
					return fmt.Errorf("%s: unexpected additional property %q", path, k)
				}
			}
		}
		for k, propSchemaRaw := range props {
			propVal, exists := obj[k]
			if !exists {
				continue
			}
			propSchema, ok := propSchemaRaw.(map[string]any)
			if !ok {
				continue
			}
			if err := validateJSONSchema(propVal, propSchema, path+"."+k); err != nil {
				return err
			}
		}
	}
	if arr, ok := val.([]any); ok {
		if itemSchema, ok := schema["items"].(map[string]any); ok {
			for i, elem := range arr {
				if err := validateJSONSchema(elem, itemSchema, fmt.Sprintf("%s[%d]", path, i)); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func matchesJSONType(val any, t string) bool {
	switch t {
	case "null":
		return val == nil
	case "boolean":
		_, ok := val.(bool)
		return ok
	case "string":
		_, ok := val.(string)
		return ok
	case "object":
		_, ok := val.(map[string]any)
		return ok
	case "array":
		_, ok := val.([]any)
		return ok
	case "number":
		_, ok := toSchemaFloat(val)
		return ok
	case "integer":
		switch x := val.(type) {
		case int, int64:
			return true
		case json.Number:
			if r, ok := new(big.Rat).SetString(x.String()); ok {
				return r.IsInt()
			}
			return false
		case float64:
			return !math.IsNaN(x) && !math.IsInf(x, 0) && math.Trunc(x) == x
		default:
			return false
		}
	default:
		return false
	}
}

func toSchemaFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case json.Number:
		f, err := x.Float64()
		return f, err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
	case float64:
		return x, !math.IsNaN(x) && !math.IsInf(x, 0)
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	default:
		return 0, false
	}
}

// extractJudgeJSON parses a judge verdict JSON object, stripping surrounding
// markdown code fences (```json ... ```) when models wrap their JSON output.
func extractJudgeJSON(raw string) ([]byte, error) {
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(trimmed, "```") {
		if nl := strings.IndexByte(trimmed, '\n'); nl >= 0 {
			body := trimmed[nl+1:]
			if end := strings.LastIndex(body, "```"); end >= 0 {
				trimmed = strings.TrimSpace(body[:end])
			}
		}
	}
	if !strings.HasPrefix(trimmed, "{") {
		return nil, fmt.Errorf("judge output is not a JSON object")
	}
	return []byte(trimmed), nil
}

var untrustedBoundaryTagRe = regexp.MustCompile(`(?i)<\s*/?\s*(?:untrusted_input|reference_expected|untrusted_output)\b[^>]*>`)

// escapeUntrustedBoundaryTags neutralizes any case/whitespace/cross-tag variant of the
// XML boundary delimiters inside untrusted judge data blocks.
func escapeUntrustedBoundaryTags(content string) string {
	return untrustedBoundaryTagRe.ReplaceAllStringFunc(content, func(match string) string {
		return strings.ReplaceAll(strings.ReplaceAll(match, "<", "&lt;"), ">", "&gt;")
	})
}
