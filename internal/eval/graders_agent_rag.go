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

// gradeRAGGroundedness checks lexical groundedness and numeric faithfulness of an answer
// against Case.Context passages. It catches fabricated numbers and low lexical support
// deterministically without external LLM cost; pair with a judge grader for deep semantics.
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
	var inParts []string
	if c.Input != nil {
		inParts = append(inParts, String(c.Input))
	}
	for _, m := range c.Messages {
		inParts = append(inParts, m.Content)
	}
	inBlob := strings.ToLower(strings.Join(inParts, "\n"))

	// 1) Numeric hallucination check: every number token in the answer must appear in context or input/messages.
	allowedNums := numberSet(ctxBlob + "\n" + inBlob)
	outNums := numberTokenRe.FindAllString(strings.ToLower(outText), -1)
	for _, num := range outNums {
		if !allowedNums[num] {
			out.Reason = fmt.Sprintf("ungrounded number %q not found in retrieved context", num)
			return out
		}
	}

	// 2) Content-term overlap ratio against retrieved context tokens.
	terms := contentTerms(outText)
	if len(terms) == 0 {
		out.Reason = "empty or content-free answer"
		return out
	}
	ctxTokens := tokenSet(ctxBlob)
	supported := 0
	for _, tok := range terms {
		if ctxTokens[tok] || (numberTokenRe.MatchString(tok) && allowedNums[tok]) {
			supported++
		}
	}
	ratio := float64(supported) / float64(len(terms))
	threshold := 0.7
	if g.Threshold != nil {
		threshold = *g.Threshold
	}
	if ratio+1e-9 >= threshold {
		out.Verdict = "correct"
		out.Reason = fmt.Sprintf("groundedness %.2f >= %.2f (%d/%d terms)", ratio, threshold, supported, len(terms))
		return out
	}
	out.Reason = fmt.Sprintf("groundedness %.2f < %.2f (%d/%d terms supported by context)", ratio, threshold, supported, len(terms))
	return out
}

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
