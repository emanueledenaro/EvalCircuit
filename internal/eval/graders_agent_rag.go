package eval

import (
	"context"
	"fmt"
	"regexp"
	"strings"
)

// Message represents one turn in a multi-turn conversation test case.
type Message struct {
	Role    string `json:"role"` // "user" | "assistant" | "system"
	Content string `json:"content"`
}

// ToolCall represents a structured tool invocation emitted by an agent or model.
type ToolCall struct {
	Name      string         `json:"name"`
	Arguments map[string]any `json:"arguments,omitempty"`
}

func init() {
	RegisterGrader(GraderFunc{TypeName: "tool_calls", Fn: gradeToolCalls})
	RegisterGrader(GraderFunc{TypeName: "rag_groundedness", Fn: gradeRAGGroundedness})
	RegisterGrader(GraderFunc{TypeName: "rag_context_recall", Fn: gradeRAGContextRecall})
}

// gradeToolCalls validates an agent's tool invocation trajectory:
// forbidden tools, max tool calls, required tool names, and expected tool calls + argument subsets.
func gradeToolCalls(_ context.Context, _ Runner, _ Suite, g Grader, c Case, a Result, _ map[string]Review, _ string) Verdict {
	out := Verdict{ID: g.ID, Verdict: "incorrect", Reason: "tool_calls check"}
	actual := a.ToolCalls

	if g.MaxToolCalls > 0 && len(actual) > g.MaxToolCalls {
		out.Reason = fmt.Sprintf("tool call count %d exceeds max_tool_calls %d", len(actual), g.MaxToolCalls)
		return out
	}

	if len(g.ForbiddenTools) > 0 {
		forbidden := make(map[string]bool, len(g.ForbiddenTools))
		for _, name := range g.ForbiddenTools {
			forbidden[name] = true
		}
		for _, tc := range actual {
			if forbidden[tc.Name] {
				out.Reason = fmt.Sprintf("agent called forbidden tool %q", tc.Name)
				return out
			}
		}
	}

	// Verify RequiredTools (by name).
	if len(g.RequiredTools) > 0 {
		if g.Ordered {
			pos := 0
			for _, tc := range actual {
				if pos < len(g.RequiredTools) && tc.Name == g.RequiredTools[pos] {
					pos++
				}
			}
			if pos < len(g.RequiredTools) {
				out.Reason = fmt.Sprintf("required tools not called in order (missing %q)", g.RequiredTools[pos])
				return out
			}
		} else {
			called := map[string]bool{}
			for _, tc := range actual {
				called[tc.Name] = true
			}
			for _, req := range g.RequiredTools {
				if !called[req] {
					out.Reason = fmt.Sprintf("missing required tool %q", req)
					return out
				}
			}
		}
	}

	// Verify Case.ExpectedTools (names + expected argument subsets).
	if len(c.ExpectedTools) > 0 {
		if g.Ordered {
			pos := 0
			for _, tc := range actual {
				if pos < len(c.ExpectedTools) && toolCallMatches(tc, c.ExpectedTools[pos]) {
					pos++
				}
			}
			if pos < len(c.ExpectedTools) {
				out.Reason = fmt.Sprintf("expected tool %q with matching arguments not called in order", c.ExpectedTools[pos].Name)
				return out
			}
		} else {
			used := make([]bool, len(actual))
			for _, exp := range c.ExpectedTools {
				matched := false
				for i, tc := range actual {
					if !used[i] && toolCallMatches(tc, exp) {
						used[i] = true
						matched = true
						break
					}
				}
				if !matched {
					out.Reason = fmt.Sprintf("expected tool %q with matching arguments not found", exp.Name)
					return out
				}
			}
		}
	}

	out.Verdict = "correct"
	out.Reason = fmt.Sprintf("%d tool calls verified", len(actual))
	return out
}

func toolCallMatches(actual, expected ToolCall) bool {
	if actual.Name != expected.Name {
		return false
	}
	for k, expVal := range expected.Arguments {
		gotVal, exists := actual.Arguments[k]
		if !exists || !Equal(gotVal, expVal) {
			return false
		}
	}
	return true
}

var (
	wordTokenRe   = regexp.MustCompile(`[\p{L}\p{N}]+`)
	numberTokenRe = regexp.MustCompile(`\b\d+(?:[.,]\d+)?(?:%|\b)`)
)

var commonStopwords = map[string]bool{
	"the": true, "and": true, "for": true, "that": true, "with": true, "from": true,
	"this": true, "have": true, "are": true, "was": true, "were": true, "been": true,
	"will": true, "your": true, "you": true, "not": true, "can": true, "but": true,
	"che": true, "per": true, "con": true, "una": true, "uno": true, "gli": true,
	"del": true, "della": true, "delle": true, "dei": true, "nel": true, "nella": true,
	"non": true, "sono": true, "come": true, "anche": true, "dal": true, "dalla": true,
}

func contentTerms(text string) []string {
	raw := wordTokenRe.FindAllString(strings.ToLower(text), -1)
	seen := map[string]bool{}
	out := make([]string, 0, len(raw))
	for _, tok := range raw {
		if len(tok) < 3 || commonStopwords[tok] || seen[tok] {
			continue
		}
		seen[tok] = true
		out = append(out, tok)
	}
	return out
}

func tokenSet(text string) map[string]bool {
	raw := wordTokenRe.FindAllString(strings.ToLower(text), -1)
	set := make(map[string]bool, len(raw))
	for _, tok := range raw {
		set[tok] = true
	}
	return set
}

func numberSet(text string) map[string]bool {
	raw := numberTokenRe.FindAllString(strings.ToLower(text), -1)
	set := make(map[string]bool, len(raw))
	for _, num := range raw {
		set[num] = true
	}
	return set
}

// Split claims without separating decimal fractions.
var claimBoundary = regexp.MustCompile(`(?i)[.!?;]+(?:\s+|$)|\n+|,?\s+(?:but|however|ma|però|mentre|whereas)\s+`)
var negativeClaim = regexp.MustCompile(`\b(?:not|never|no|cannot|non|mai|senza|without|vietat[oaie]|negat[oaie]|forbidden|prohibited|denied|disallowed|unavailable|ineligible)\b|n['’]t\b`)
var opposites = [][2]*regexp.Regexp{
	{regexp.MustCompile(`\b(?:before|prima|under|below|less)\b`), regexp.MustCompile(`\b(?:after|dopo|over|above|more)\b`)},
	{regexp.MustCompile(`\b(?:entro|within|at most|up to|massimo)\b`), regexp.MustCompile(`\b(?:oltre|after|dopo|at least|minimo|exceeding)\b`)},
}

func conflicts(a, b string) bool {
	if negativeClaim.MatchString(a) != negativeClaim.MatchString(b) {
		return true
	}
	for _, pair := range opposites {
		if (pair[0].MatchString(a) && pair[1].MatchString(b)) || (pair[1].MatchString(a) && pair[0].MatchString(b)) {
			return true
		}
	}
	return false
}

// gradeRAGGroundedness requires evidence for each claim separately.
func gradeRAGGroundedness(_ context.Context, _ Runner, _ Suite, g Grader, c Case, a Result, _ map[string]Review, _ string) Verdict {
	out := Verdict{ID: g.ID, Verdict: "incorrect", Reason: "rag_groundedness"}
	if len(c.Context) == 0 {
		out.Verdict = "unknown"
		out.ErrorKind = ErrorKindConfig
		out.Reason = "rag_groundedness requires non-empty case.context passages"
		return out
	}
	outText, err := FormatValue(a.Output)
	if err != nil {
		out.Verdict = "unknown"
		out.ErrorKind = ErrorKindOf(err)
		out.Reason = err.Error()
		return out
	}
	ctxBlob := strings.ToLower(strings.Join(c.Context, "\n"))
	// Only allow identifiers copied from the question, not user-supplied policy values.
	query := String(c.Input)
	for _, m := range c.Messages {
		if m.Role == "user" {
			query += "\n" + m.Content
		}
	}
	ids := map[string]bool{}
	for _, m := range orderID.FindAllStringSubmatch(strings.ToLower(query), -1) {
		ids[m[1]] = true
	}
	threshold := 0.7
	if g.Threshold != nil {
		threshold = *g.Threshold
	}
	type evidence struct {
		text            string
		tokens, numbers map[string]bool
	}
	var sources []evidence
	for _, sentence := range claimBoundary.Split(ctxBlob, -1) {
		if strings.TrimSpace(sentence) != "" {
			sources = append(sources, evidence{sentence, tokenSet(sentence), numberSet(sentence)})
		}
	}
	allNumbers := numberSet(ctxBlob)
	count := 0
	for _, claim := range claimBoundary.Split(strings.ToLower(outText), -1) {
		if strings.TrimSpace(claim) == "" {
			continue
		}
		count++
		nums := numberSet(claim)
		for _, m := range orderID.FindAllStringSubmatch(claim, -1) {
			if ids[m[1]] {
				delete(nums, m[1])
			}
		}
		for n := range nums {
			if !allNumbers[n] {
				out.Reason = fmt.Sprintf("ungrounded number %q not found in retrieved context", n)
				return out
			}
		}
		terms := contentTerms(claim)
		if len(terms) == 0 && len(nums) == 0 {
			out.Reason = "empty or content-free answer"
			return out
		}
		best, opposed := -1, -1
		for _, src := range sources {
			matches := true
			for n := range nums {
				if !src.numbers[n] {
					matches = false
					break
				}
			}
			if !matches {
				continue
			}
			hits := len(nums)
			for _, term := range terms {
				if src.tokens[term] || ids[term] {
					hits++
				}
			}
			if conflicts(claim, src.text) {
				opposed = max(opposed, hits)
			} else {
				best = max(best, hits)
			}
		}
		if opposed >= best && opposed > 0 {
			out.Reason = fmt.Sprintf("claim %d: conflicting polarity or comparison", count)
			return out
		}
		if best <= 0 || float64(best)/float64(len(terms)+len(nums))+1e-9 < threshold {
			out.Reason = fmt.Sprintf("claim %d lacks local support", count)
			return out
		}
	}
	if count > 0 {
		out.Verdict = "correct"
		out.Reason = fmt.Sprintf("%d claims supported by deterministic checks", count)
	} else {
		out.Reason = "empty answer"
	}
	return out
}

var orderID = regexp.MustCompile(`\b(?:order|ordine|ord|ticket)[ #:-]+([0-9]+)\b`)

// gradeRAGContextRecall measures what fraction of key terms from Case.Expected are present
// in the retrieved Case.Context passages, distinguishing retrieval failures from generation errors.
func gradeRAGContextRecall(_ context.Context, _ Runner, _ Suite, g Grader, c Case, _ Result, _ map[string]Review, _ string) Verdict {
	out := Verdict{ID: g.ID, Verdict: "incorrect", Reason: "rag_context_recall"}
	if len(c.Context) == 0 || c.Expected == nil {
		out.Verdict = "unknown"
		out.ErrorKind = ErrorKindConfig
		out.Reason = "rag_context_recall requires both case.context and case.expected"
		return out
	}
	expText, err := FormatValue(c.Expected)
	if err != nil {
		out.Verdict = "unknown"
		out.ErrorKind = ErrorKindOf(err)
		out.Reason = err.Error()
		return out
	}
	terms := contentTerms(expText)
	if len(terms) == 0 {
		out.Verdict = "unknown"
		out.ErrorKind = ErrorKindConfig
		out.Reason = "case.expected has no content terms for recall measurement"
		return out
	}
	ctxTokens := tokenSet(strings.Join(c.Context, "\n"))
	found := 0
	for _, tok := range terms {
		if ctxTokens[tok] {
			found++
		}
	}
	ratio := float64(found) / float64(len(terms))
	threshold := 0.7
	if g.Threshold != nil {
		threshold = *g.Threshold
	}
	if ratio+1e-9 >= threshold {
		out.Verdict = "correct"
		out.Reason = fmt.Sprintf("context recall %.2f >= %.2f (%d/%d terms)", ratio, threshold, found, len(terms))
		return out
	}
	out.Reason = fmt.Sprintf("context recall %.2f < %.2f (%d/%d expected terms found in context)", ratio, threshold, found, len(terms))
	return out
}
