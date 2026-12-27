package mcpserver

import (
	"encoding/json"
	"evalcircuit/internal/eval"
	"fmt"
	"strings"
)

const serverInstructions = `EvalCircuit tests a program that uses AI on questions whose right answers are already known, and says whether a new version is better or worse before release.

Your job is to help the user set up the test and understand the result. The user may not know anything about evaluation.

- Speak the user's language and use plain words. Say "test cases" and "right answer", not "holdout" or "golden label", unless the user does.
- To set up a test, call setup_guide, even with no draft. It returns one question to ask. Ask only that one, put the reply in the draft, and call it again until ready is true.
- Never invent test cases, right answers or recorded answers. Ask for real ones. If you suggest an answer, the user has to confirm it before it goes in the draft.
- Use explain_graders to choose the checks. Tell the user in one sentence what each one looks at.
- When the server has a folder, save the draft with save_suite as you go and pass file names instead of JSON.
- After a run, say who passes, how many cases that is based on, and what went wrong with an example. A few right answers are not proof.
- Approving a report and releasing are the user's decisions. Never say you did either.`

// setupProblem says where a draft is wrong and how to put it right.
type setupProblem struct {
	Where   string `json:"where"`
	Problem string `json:"problem"`
	Fix     string `json:"fix"`
}

// setupQuestion is the single thing to ask the user next.
type setupQuestion struct {
	Ask     string `json:"ask"`
	Why     string `json:"why"`
	Example string `json:"example"`
	Fills   string `json:"fills"`
}

type setupStep struct {
	Step string `json:"step"`
	Done bool   `json:"done"`
	Note string `json:"note"`
}

type confirmItem struct {
	Case        string `json:"case"`
	Input       any    `json:"input"`
	RightAnswer any    `json:"right_answer"`
	Critical    bool   `json:"critical"`
}

type setupStatus struct {
	Ready        bool           `json:"ready"`
	Steps        []setupStep    `json:"steps"`
	NextQuestion *setupQuestion `json:"next_question,omitempty"`
	Problems     []setupProblem `json:"problems"`
	FillInFor    map[string]any `json:"fill_in_without_asking,omitempty"`
	ToConfirm    []confirmItem  `json:"ask_user_to_confirm,omitempty"`
	MoreToCheck  int            `json:"more_cases_to_confirm,omitempty"`
	CasesNeeded  int            `json:"cases_needed_to_prove_floor,omitempty"`
	NextAction   string         `json:"next_action,omitempty"`
}

const (
	maxConfirmItems  = 30
	maxSetupProblems = 40
)

// setupDefaults are technical values the user should not be asked about.
var setupDefaults = map[string]any{
	"version":           1,
	"max_regression_pp": 0,
	"repeats":           1,
	"workers":           4,
	"timeout_seconds":   30,
}

// setupGuide reads a draft at any stage, even invalid, and says what to ask next.
func setupGuide(draft string) (setupStatus, error) {
	st := setupStatus{Problems: []setupProblem{}}
	raw := map[string]json.RawMessage{}
	var s eval.Suite
	if strings.TrimSpace(draft) != "" {
		if err := json.Unmarshal([]byte(draft), &raw); err != nil {
			return st, fmt.Errorf("the draft is not a JSON object: %w", err)
		}
		if err := eval.Decode(strings.NewReader(draft), &s); err != nil {
			st.Problems = append(st.Problems, setupProblem{
				Where:   "draft",
				Problem: err.Error(),
				Fix:     "Correct the name or the type of this field. The names are in the evalcircuit://schema/suite-v1 resource.",
			})
			// Go on without strict names, to report the other problems in the same round.
			s = eval.Suite{}
			if err := json.Unmarshal([]byte(draft), &s); err != nil {
				return st, fmt.Errorf("the draft cannot be read: %w", err)
			}
		}
	}

	st.FillInFor = map[string]any{}
	for name, value := range setupDefaults {
		if _, ok := raw[name]; !ok {
			st.FillInFor[name] = value
		}
	}

	_, hasFloor := raw["accuracy_floor"]
	questions := []setupCheck{
		stepGoal(s),
		stepCases(s, raw["cases"]),
		stepChecks(s),
		stepBar(s, hasFloor),
		stepAnswers(s),
	}
	for _, q := range questions {
		st.Steps = append(st.Steps, setupStep{Step: q.step, Done: q.ask == nil, Note: q.note})
		if q.ask != nil && st.NextQuestion == nil {
			st.NextQuestion = q.ask
		}
	}

	st.Problems = append(st.Problems, draftProblems(s, raw)...)
	if len(st.Problems) > maxSetupProblems {
		more := len(st.Problems) - maxSetupProblems
		st.Problems = append(st.Problems[:maxSetupProblems], setupProblem{
			Where: "draft", Problem: fmt.Sprintf("%d more problems", more), Fix: "Correct these first and call setup_guide again.",
		})
	}

	st.Ready = st.NextQuestion == nil && len(st.Problems) == 0 && len(st.FillInFor) == 0 && eval.Valid(s) == nil
	if hasFloor {
		st.CasesNeeded = casesNeeded(s.Floor)
	}
	if st.NextQuestion == nil && len(st.Problems) == 0 {
		for _, c := range s.Cases {
			if len(st.ToConfirm) == maxConfirmItems {
				st.MoreToCheck = len(s.Cases) - maxConfirmItems
				break
			}
			input := c.Input
			if len(c.Messages) > 0 {
				input = c.Messages
			}
			st.ToConfirm = append(st.ToConfirm, confirmItem{Case: c.ID, Input: input, RightAnswer: c.Expected, Critical: c.Critical})
		}
	}
	switch {
	case st.Ready && onlyReplay(s):
		st.NextAction = "Show the user the cases and right answers and ask them to confirm. Then call run_replay."
	case st.Ready:
		st.NextAction = "Show the user the cases and right answers and ask them to confirm. Then use run_live if the server offers it, or give them the commands from production_handoff."
	case st.NextQuestion != nil:
		st.NextAction = "Fix the problems you can fix yourself, then ask the user next_question and nothing else."
	default:
		st.NextAction = "Fix the problems, add the values in fill_in_without_asking and call setup_guide again."
	}
	return st, nil
}

func onlyReplay(s eval.Suite) bool {
	for _, v := range s.Variants {
		if v.Provider != "replay" {
			return false
		}
	}
	return true
}

// setupCheck is the outcome of one step: ask is nil when the step is done.
type setupCheck struct {
	step string
	note string
	ask  *setupQuestion
}

func stepGoal(s eval.Suite) setupCheck {
	c := setupCheck{step: "goal", note: s.Name}
	if strings.TrimSpace(s.Name) == "" || strings.TrimSpace(s.Objective) == "" {
		c.note = "missing"
		c.ask = &setupQuestion{
			Ask:     "What does your program do, and which mistake would cost you the most?",
			Why:     "The test is built around the mistakes that matter.",
			Example: "It reads purchase orders in PDF. The worst mistake is making up a quantity that is not written.",
			Fills:   "name, objective",
		}
	}
	return c
}

func stepCases(s eval.Suite, rawCases json.RawMessage) setupCheck {
	c := setupCheck{step: "cases"}
	dev, holdout, critical := 0, 0, 0
	for _, k := range s.Cases {
		switch k.Split {
		case "dev":
			dev++
		case "holdout":
			holdout++
			if k.Critical {
				critical++
			}
		}
	}
	c.note = fmt.Sprintf("%d to develop, %d to verify, %d of these critical", dev, holdout, critical)
	missing := casesWithoutExpected(s, rawCases)
	switch {
	case len(s.Cases) == 0:
		c.ask = &setupQuestion{
			Ask:     "Can you give me 5 real examples of what your program receives, and the right answer for each? Remove names and private data.",
			Why:     "Real examples show real mistakes. Start with one that already went wrong.",
			Example: "\"SKU K-2, quantity not given\" → code K-2, quantity empty.",
			Fills:   "cases: id, split, category, input, expected",
		}
	case len(missing) > 0:
		c.note += fmt.Sprintf(", %d without a right answer", len(missing))
		c.ask = &setupQuestion{
			Ask:     fmt.Sprintf("What is the right answer for these cases: %s?", firstNames(missing, 5)),
			Why:     "Without your answer the test has nothing to compare with.",
			Example: "If nothing should be returned, say so: it becomes null.",
			Fills:   "cases[].expected",
		}
	case holdout == 0:
		c.ask = &setupQuestion{
			Ask:     "Which examples can we set aside for the final check, without using them while improving the program?",
			Why:     "A program always looks good on the examples it was tuned on.",
			Example: "Keep about one in three to develop and the others to verify.",
			Fills:   "cases[].split: dev or holdout",
		}
	case critical == 0:
		c.ask = &setupQuestion{
			Ask:     "In which of these cases is a mistake unacceptable, even once?",
			Why:     "One mistake in a critical case blocks the release, whatever the average says.",
			Example: "The orders with no quantity: a made up number becomes a wrong shipment.",
			Fills:   "cases[].critical",
		}
	}
	return c
}

// casesWithoutExpected lists the cases where the right answer was never written.
// An explicit null counts as an answer.
func casesWithoutExpected(s eval.Suite, rawCases json.RawMessage) []string {
	var rows []map[string]json.RawMessage
	if len(rawCases) == 0 || json.Unmarshal(rawCases, &rows) != nil {
		return nil
	}
	missing := []string{}
	for i, row := range rows {
		if _, ok := row["expected"]; ok || i >= len(s.Cases) {
			continue
		}
		needed := len(s.Graders)+len(s.Cases[i].Graders) == 0
		for _, g := range append(append([]eval.Grader{}, s.Graders...), s.Cases[i].Graders...) {
			needed = needed || needsExpected(g)
		}
		if needed && s.Cases[i].Split != "live" {
			missing = append(missing, s.Cases[i].ID)
		}
	}
	return missing
}

func stepChecks(s eval.Suite) setupCheck {
	names := []string{}
	for _, g := range s.Graders {
		names = append(names, g.Type+" ("+g.ID+")")
	}
	c := setupCheck{step: "checks", note: strings.Join(names, ", ")}
	if len(s.Graders) == 0 {
		c.note = "missing"
		c.ask = &setupQuestion{
			Ask:     "When you read an answer, what do you look at to say it is right?",
			Why:     "Each thing you look at becomes an automatic check. Call explain_graders to turn the reply into checks.",
			Example: "The code must be identical and the quantity must be the one written, or empty.",
			Fills:   "graders",
		}
	}
	return c
}

func stepBar(s eval.Suite, hasFloor bool) setupCheck {
	if !hasFloor {
		return setupCheck{step: "bar", note: "missing", ask: &setupQuestion{
			Ask:     "How many answers out of 100 must be right before you release? Is there a limit on time or cost?",
			Why:     "It decides when a version is blocked. A higher number needs more cases to prove it.",
			Example: "90 out of 100, within 2 seconds, no limit on cost.",
			Fills:   "accuracy_floor, max_p95_ms, max_cost_per_correct_usd",
		}}
	}
	note := fmt.Sprintf("at least %g%% right", s.Floor)
	if n := casesNeeded(s.Floor); n > 0 {
		note += fmt.Sprintf("; proving it takes %d cases, all right", n)
	}
	return setupCheck{step: "bar", note: note}
}

func stepAnswers(s eval.Suite) setupCheck {
	if len(s.Variants) == 0 {
		return setupCheck{step: "answers", note: "missing", ask: &setupQuestion{
			Ask:     "Which versions do you want to compare, and can you paste what each one answered to these cases?",
			Why:     "EvalCircuit judges answers that were really given. Comparing with the current version shows what gets worse.",
			Example: "The prompt in use today and the new one, with the answers of both.",
			Fills:   "variants, cases[].replay",
		}}
	}
	missing := []string{}
	for _, v := range s.Variants {
		if v.Provider != "replay" {
			continue
		}
		for _, k := range s.Cases {
			if _, ok := k.Replay[v.ID]; !ok {
				missing = append(missing, v.ID+" on "+k.ID)
			}
		}
	}
	if len(missing) == 0 {
		return setupCheck{step: "answers", note: fmt.Sprintf("%d versions", len(s.Variants))}
	}
	return setupCheck{step: "answers", note: fmt.Sprintf("%d missing", len(missing)), ask: &setupQuestion{
		Ask:     fmt.Sprintf("What did the program really answer here: %s?", firstNames(missing, 5)),
		Why:     "A missing answer counts as an error of the program.",
		Example: "Paste the answer exactly as it came out, even when it is wrong.",
		Fills:   "cases[].replay.<version>.output",
	}}
}

func firstNames(names []string, limit int) string {
	if len(names) <= limit {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(names[:limit], ", "), len(names)-limit)
}

// draftProblems checks each part of the draft on its own with the engine's rules,
// so the user sees every mistake at once instead of the first one.
func draftProblems(s eval.Suite, raw map[string]json.RawMessage) []setupProblem {
	problems := []setupProblem{}
	add := func(where string, err error, fix string) {
		if err != nil {
			problems = append(problems, setupProblem{Where: where, Problem: err.Error(), Fix: fix})
		}
	}
	sound := func() eval.Suite {
		return eval.Suite{
			Version: 1, Name: "draft", Objective: "draft", Repeats: 1, Workers: 1, TimeoutSeconds: 1,
			Variants: []eval.Variant{{ID: "draft-variant", Provider: "replay"}},
			Graders:  []eval.Grader{{ID: "draft-grader", Type: "exact"}},
			Cases:    []eval.Case{{ID: "draft-case", Split: "dev"}},
		}
	}

	numbers := sound()
	numbers.Floor, numbers.MaxRegression, numbers.MaxP95MS, numbers.MaxCostPerCorrect = s.Floor, s.MaxRegression, s.MaxP95MS, s.MaxCostPerCorrect
	add("thresholds", eval.Valid(numbers), "accuracy_floor and max_regression_pp go from 0 to 100. Time and cost cannot be negative.")
	numbers = sound()
	if _, ok := raw["version"]; ok {
		numbers.Version = s.Version
	}
	add("version", eval.Valid(numbers), "Use 1.")
	numbers = sound()
	for name, set := range map[string]func(){
		"repeats":         func() { numbers.Repeats = s.Repeats },
		"workers":         func() { numbers.Workers = s.Workers },
		"timeout_seconds": func() { numbers.TimeoutSeconds = s.TimeoutSeconds },
	} {
		if _, ok := raw[name]; ok {
			set()
		}
	}
	add("repeats, workers, timeout_seconds", eval.Valid(numbers), "Use the values in the starting suite: 1, 4 and 30.")

	seen := map[string]bool{}
	repeated := func(kind, id string) {
		if id != "" && seen[kind+id] {
			add(kind+" "+id, fmt.Errorf("the id %q is used twice", id), "Give each one its own id.")
		}
		seen[kind+id] = true
	}
	for i, v := range s.Variants {
		one := sound()
		one.Variants = []eval.Variant{v}
		add(label("variant", v.ID, i), eval.Valid(one), "Use provider replay for answers you already have. An id has only letters, digits, dot, dash, colon and underscore.")
		repeated("variant", v.ID)
	}
	if s.Judge != nil {
		one := sound()
		one.Judge = s.Judge
		add("judge", eval.Valid(one), "A judge needs provider anthropic, openai or http, with its model or endpoint.")
	}
	graderProblem := func(where string, g eval.Grader) {
		one := sound()
		one.Graders, one.Judge = []eval.Grader{g}, s.Judge
		err := eval.Valid(one)
		fix := "Call explain_graders. The types are: " + graderTypes() + "."
		if guide, ok := guideFor(g.Type); ok {
			fix = "Fields of " + g.Type + ": " + guide.Fields
		}
		add(where, err, fix)
	}
	for i, g := range s.Graders {
		graderProblem(label("grader", g.ID, i), g)
		repeated("grader", g.ID)
	}

	samples := map[string]bool{"sample dev input": true, "sample holdout edge input": true}
	variantIDs := map[string]bool{}
	for _, v := range s.Variants {
		variantIDs[v.ID] = true
	}
	for i, c := range s.Cases {
		where := label("case", c.ID, i)
		one := sound()
		bare := c
		bare.Graders = nil
		one.Cases = []eval.Case{bare}
		add(where, eval.Valid(one), "A case needs an id and split dev, holdout or live. Message roles are user, assistant and system.")
		repeated("case", c.ID)
		for j, g := range c.Graders {
			graderProblem(where+", "+label("grader", g.ID, j), g)
			if seen["grader"+g.ID] {
				add(where, fmt.Errorf("the check %q has the same id as one of the suite", g.ID), "Give it another id.")
			}
		}
		if c.Input == nil && len(c.Messages) == 0 {
			add(where, fmt.Errorf("there is no input"), "Write in input what the program receives, or use messages for a conversation.")
		}
		if text, ok := c.Input.(string); ok && samples[text] {
			add(where, fmt.Errorf("this is still the sample case"), "Replace it with a real case from the user.")
		}
		if len(c.Context) == 0 {
			for _, g := range append(append([]eval.Grader{}, s.Graders...), c.Graders...) {
				if strings.HasPrefix(g.Type, "rag_") {
					add(where, fmt.Errorf("%s needs the documents", g.Type), "Put in context the passages the program had in front of it.")
				}
			}
		}
		for id := range c.Replay {
			if len(s.Variants) > 0 && !variantIDs[id] {
				add(where, fmt.Errorf("there is an answer of %q, which is not a variant", id), "Correct the name or add the variant.")
			}
		}
	}
	if s.Name == starterBlueprintSuite()["name"] {
		add("name", fmt.Errorf("the name is still the sample one"), "Use the name of the user's process.")
	}
	for _, issue := range eval.CheckDatasetQuality(s).Issues {
		if issue.Severity == "error" && issue.Code == "dev_holdout_leakage" {
			add("cases", fmt.Errorf("%s", issue.Message), "Keep each input on one side only, or the final check is not a real check.")
		}
	}
	return problems
}

func label(kind, id string, i int) string {
	if id == "" {
		return fmt.Sprintf("%s number %d", kind, i+1)
	}
	return kind + " " + id
}

// casesNeeded is the smallest number of cases, all right, whose 95% interval
// stays above the floor. It returns 0 when no number is enough or none is needed.
func casesNeeded(floor float64) int {
	if floor <= 0 || floor >= 100 {
		return 0
	}
	for n := 1; n <= 100000; n++ {
		if eval.WilsonCI95(n, n).Low >= floor {
			return n
		}
	}
	return 0
}
