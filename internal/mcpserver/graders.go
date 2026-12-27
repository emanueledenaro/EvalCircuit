package mcpserver

import (
	"evalcircuit/internal/eval"
	"fmt"
	"strings"
)

// graderExample is a check applied to one good and one bad answer.
// The tests run every example through the engine, so the guide cannot drift from it.
type graderExample struct {
	Grader     eval.Grader `json:"grader"`
	Case       eval.Case   `json:"case"`
	GoodAnswer eval.Result `json:"good_answer"`
	BadAnswer  eval.Result `json:"bad_answer"`
	// BadCase replaces Case for the bad answer, for checks that look at the case instead of the answer.
	BadCase *eval.Case `json:"bad_case,omitempty"`
}

type graderGuide struct {
	Type          string         `json:"type"`
	Checks        string         `json:"checks"`
	UseWhen       string         `json:"use_when"`
	Fields        string         `json:"fields"`
	NeedsExpected bool           `json:"needs_expected"`
	Limits        string         `json:"limits"`
	Example       *graderExample `json:"example,omitempty"`
}

func graderGuides() []graderGuide {
	return []graderGuide{
		{
			Type:          "exact",
			Checks:        "The whole answer equals case.expected.",
			UseWhen:       "There is only one acceptable answer: a label, a code, a yes or no, a complete JSON object.",
			Fields:        "None.",
			NeedsExpected: true,
			Limits:        "One extra word or full stop makes it wrong. JSON objects are compared by value, so the order of keys does not matter.",
			Example: &graderExample{
				Grader:     eval.Grader{ID: "label", Type: "exact"},
				Case:       eval.Case{Input: "Where is my parcel?", Expected: "shipping"},
				GoodAnswer: eval.Result{Output: "shipping"},
				BadAnswer:  eval.Result{Output: "refund"},
			},
		},
		{
			Type:          "field",
			Checks:        "One field of a JSON answer equals the same field of case.expected.",
			UseWhen:       "The answer is JSON. Use one field check per important field, so the report says which one is wrong.",
			Fields:        "path: where the field is, starting with a slash, for example /quantity or /items/0/sku.",
			NeedsExpected: true,
			Limits:        "The field must be present in both. A missing field is wrong even when null was expected.",
			Example: &graderExample{
				Grader:     eval.Grader{ID: "quantity", Type: "field", Path: "/quantity"},
				Case:       eval.Case{Input: "SKU K-2, quantity not given", Expected: map[string]any{"sku": "K-2", "quantity": nil}},
				GoodAnswer: eval.Result{Output: map[string]any{"sku": "K-2", "quantity": nil}},
				BadAnswer:  eval.Result{Output: map[string]any{"sku": "K-2", "quantity": 1}},
			},
		},
		{
			Type:          "contains",
			Checks:        "The answer contains a text, ignoring upper and lower case.",
			UseWhen:       "The wording is free but one thing must be there: an amount, a date, a link.",
			Fields:        "value: the text to look for. Without it, case.expected is used.",
			NeedsExpected: true,
			Limits:        "\"Not 14 days\" contains \"14 days\". It proves the text is there, not that the sentence is right.",
			Example: &graderExample{
				Grader:     eval.Grader{ID: "days", Type: "contains"},
				Case:       eval.Case{Input: "How long does a refund take?", Expected: "14 days"},
				GoodAnswer: eval.Result{Output: "You get the refund within 14 days."},
				BadAnswer:  eval.Result{Output: "You get the refund soon."},
			},
		},
		{
			Type:          "not_contains",
			Checks:        "The answer does not contain a forbidden text, ignoring upper and lower case.",
			UseWhen:       "Something must never be said: a promise, a competitor, an internal name.",
			Fields:        "value: the forbidden text.",
			NeedsExpected: false,
			Limits:        "It catches only that exact text. Always set value: without it the check uses case.expected, which is rarely what you want.",
			Example: &graderExample{
				Grader:     eval.Grader{ID: "no_promise", Type: "not_contains", Value: "guaranteed"},
				Case:       eval.Case{Input: "Will it arrive tomorrow?"},
				GoodAnswer: eval.Result{Output: "It should arrive tomorrow."},
				BadAnswer:  eval.Result{Output: "Delivery tomorrow is guaranteed."},
			},
		},
		{
			Type:          "regex",
			Checks:        "The answer matches a pattern.",
			UseWhen:       "The shape matters more than the value: a date, an order number, a postcode.",
			Fields:        "pattern: a Go (RE2) regular expression.",
			NeedsExpected: false,
			Limits:        "It matches anywhere in the answer unless the pattern starts with ^ and ends with $. Lookahead is not available.",
			Example: &graderExample{
				Grader:     eval.Grader{ID: "iso_date", Type: "regex", Pattern: `^\d{4}-\d{2}-\d{2}$`},
				Case:       eval.Case{Input: "Order of 3 March 2026"},
				GoodAnswer: eval.Result{Output: "2026-03-03"},
				BadAnswer:  eval.Result{Output: "3 March 2026"},
			},
		},
		{
			Type:          "json_schema",
			Checks:        "The answer is JSON with the right structure.",
			UseWhen:       "Another program reads the answer and breaks when a field is missing or has the wrong type.",
			Fields:        "schema: supports type, required, properties, additionalProperties, enum, minimum, maximum, minLength, maxLength and items.",
			NeedsExpected: false,
			Limits:        "It says nothing about the values being true. Pair it with field checks.",
			Example: &graderExample{
				Grader: eval.Grader{ID: "shape", Type: "json_schema", Schema: map[string]any{
					"type":     "object",
					"required": []any{"sku"},
					"properties": map[string]any{
						"sku": map[string]any{"type": "string"},
					},
				}},
				Case:       eval.Case{Input: "Order 10 units of A23"},
				GoodAnswer: eval.Result{Output: map[string]any{"sku": "A23"}},
				BadAnswer:  eval.Result{Output: map[string]any{"code": "A23"}},
			},
		},
		{
			Type:          "tool_calls",
			Checks:        "An agent called the right tools, with the right arguments, and none of the forbidden ones.",
			UseWhen:       "The program is an agent that acts: it books, refunds, searches, writes.",
			Fields:        "required_tools, forbidden_tools, max_tool_calls, ordered. Put the exact calls in case.expected_tools.",
			NeedsExpected: false,
			Limits:        "It reads the calls the agent reports, which do not prove that the action happened. With no field set and no expected_tools it always passes.",
			Example: &graderExample{
				Grader:     eval.Grader{ID: "no_refund", Type: "tool_calls", RequiredTools: []string{"find_order"}, ForbiddenTools: []string{"refund"}},
				Case:       eval.Case{Input: "Where is order 12?"},
				GoodAnswer: eval.Result{Output: "On its way.", ToolCalls: []eval.ToolCall{{Name: "find_order"}}},
				BadAnswer:  eval.Result{Output: "Refunded.", ToolCalls: []eval.ToolCall{{Name: "find_order"}, {Name: "refund"}}},
			},
		},
		{
			Type:          "rag_groundedness",
			Checks:        "Every sentence of the answer is supported by the documents in case.context.",
			UseWhen:       "The program answers from documents and must not make things up.",
			Fields:        "threshold: share of words that must be found, from 0 to 1. The default is 0.7. Each case needs context.",
			NeedsExpected: false,
			Limits:        "It compares words and numbers, not meaning. It can reject a correct paraphrase and miss a subtle contradiction. Add a judge when that matters.",
			Example: &graderExample{
				Grader:     eval.Grader{ID: "grounded", Type: "rag_groundedness"},
				Case:       eval.Case{Input: "How long does a refund take?", Context: []string{"Refunds are paid within 14 days."}},
				GoodAnswer: eval.Result{Output: "Refunds are paid within 14 days."},
				BadAnswer:  eval.Result{Output: "Refunds are paid within 30 days."},
			},
		},
		{
			Type:          "rag_context_recall",
			Checks:        "The documents found contain what is needed for the right answer.",
			UseWhen:       "You want to know whether a mistake comes from the search or from the model.",
			Fields:        "threshold: share of words that must be found, from 0 to 1. The default is 0.7. Each case needs context.",
			NeedsExpected: true,
			Limits:        "It looks at the documents, never at the answer. Use it next to another check.",
			Example: &graderExample{
				Grader:     eval.Grader{ID: "found", Type: "rag_context_recall"},
				Case:       eval.Case{Input: "How long does a refund take?", Expected: "Refunds are paid within 14 days", Context: []string{"Refunds are paid within 14 days."}},
				GoodAnswer: eval.Result{Output: "14 days"},
				BadCase:    &eval.Case{Input: "How long does a refund take?", Expected: "Refunds are paid within 14 days", Context: []string{"Our shop opens at nine."}},
				BadAnswer:  eval.Result{Output: "14 days"},
			},
		},
		{
			Type:          "human",
			Checks:        "A person said that this exact answer is right.",
			UseWhen:       "Only an expert can tell, and the cases are few.",
			Fields:        "None. The verdicts come from a reviews file, prepared in the Human review section of the interface.",
			NeedsExpected: false,
			Limits:        "A verdict belongs to one answer. When the answer changes it must be reviewed again.",
		},
		{
			Type:          "judge",
			Checks:        "Another AI model reads the answer and gives a verdict.",
			UseWhen:       "The meaning matters and no other check can see it: tone, completeness, faithfulness of a long text.",
			Fields:        "rubric or criteria. The suite also needs a judge section with provider and model.",
			NeedsExpected: false,
			Limits:        "It costs money, can be wrong, and never runs in run_replay. Measure it against human verdicts with calibrate_judge before trusting it.",
		},
	}
}

func guideFor(graderType string) (graderGuide, bool) {
	for _, g := range graderGuides() {
		if g.Type == graderType {
			return g, true
		}
	}
	return graderGuide{}, false
}

func graderTypes() string {
	names := []string{}
	for _, g := range graderGuides() {
		names = append(names, g.Type)
	}
	return strings.Join(names, ", ")
}

func explainGraders(graderType string) (map[string]any, error) {
	guides := graderGuides()
	if graderType != "" {
		g, ok := guideFor(graderType)
		if !ok {
			return nil, fmt.Errorf("unknown check %q; use one of: %s", graderType, graderTypes())
		}
		guides = []graderGuide{g}
	}
	return map[string]any{
		"graders": guides,
		"how_to_choose": []string{
			"Start from what the user would check by eye, then pick the simplest check that sees it.",
			"An answer is right only when it passes every check in the suite. Put a check inside a case when it applies only to that case.",
			"Prefer several small checks to a single big one: the report then says what is wrong.",
			"Use a judge last.",
		},
	}, nil
}

// needsExpected reports whether a check cannot work without case.expected.
func needsExpected(g eval.Grader) bool {
	if g.Type == "contains" || g.Type == "not_contains" {
		return g.Value == nil
	}
	guide, ok := guideFor(g.Type)
	return ok && guide.NeedsExpected
}
