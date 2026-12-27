package mcpserver

import (
	"context"
	"encoding/json"
	"evalcircuit/internal/eval"
	"evalcircuit/internal/netsec"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func mustGuide(t *testing.T, draft string) setupStatus {
	t.Helper()
	st, err := setupGuide(draft)
	if err != nil {
		t.Fatalf("setupGuide(%s): %v", draft, err)
	}
	return st
}

func hasProblem(st setupStatus, where, text string) bool {
	for _, p := range st.Problems {
		if strings.Contains(p.Where, where) && strings.Contains(p.Problem, text) && p.Fix != "" {
			return true
		}
	}
	return false
}

// A conversation from nothing to a ready test: each reply moves to the next question.
func TestSetupGuideAsksOneThingAtATime(t *testing.T) {
	const cases = `"cases":[
		{"id":"a","split":"dev","category":"ordinary","input":"Order 10 of A23","expected":{"sku":"A23"}%s},
		{"id":"b","split":"%s","category":"edge","critical":%t,"input":"Not an order"%s%s}]`
	rec := `,"replay":{"now":{"output":{"sku":"A23"}}}`
	goal := `"name":"Orders","objective":"Read orders without making data up",`
	steps := []struct{ name, draft, fills string }{
		{"empty", ``, "name, objective"},
		{"goal", `{` + strings.TrimSuffix(goal, ",") + `}`, "cases: id, split, category, input, expected"},
		{"no right answer", `{` + goal + fmt.Sprintf(cases, "", "dev", false, "", "") + `}`, "cases[].expected"},
		{"nothing set aside", `{` + goal + fmt.Sprintf(cases, "", "dev", false, `,"expected":null`, "") + `}`, "cases[].split: dev or holdout"},
		{"nothing critical", `{` + goal + fmt.Sprintf(cases, "", "holdout", false, `,"expected":null`, "") + `}`, "cases[].critical"},
		{"no checks", `{` + goal + fmt.Sprintf(cases, "", "holdout", true, `,"expected":null`, "") + `}`, "graders"},
		{"no bar", `{"graders":[{"id":"e","type":"exact"}],` + goal + fmt.Sprintf(cases, "", "holdout", true, `,"expected":null`, "") + `}`, "accuracy_floor, max_p95_ms, max_cost_per_correct_usd"},
		{"no versions", `{"accuracy_floor":90,"graders":[{"id":"e","type":"exact"}],` + goal + fmt.Sprintf(cases, "", "holdout", true, `,"expected":null`, "") + `}`, "variants, cases[].replay"},
		{"one answer missing", `{"accuracy_floor":90,"variants":[{"id":"now","provider":"replay"}],"graders":[{"id":"e","type":"exact"}],` + goal + fmt.Sprintf(cases, rec, "holdout", true, `,"expected":null`, "") + `}`, "cases[].replay.<version>.output"},
	}
	for _, s := range steps {
		st := mustGuide(t, s.draft)
		if st.NextQuestion == nil || st.NextQuestion.Fills != s.fills {
			t.Fatalf("%s: wrong question %+v", s.name, st.NextQuestion)
		}
		if st.Ready || st.ToConfirm != nil {
			t.Fatalf("%s: must not be ready", s.name)
		}
	}

	draft := `{"version":1,"repeats":1,"workers":4,"timeout_seconds":30,"max_regression_pp":0,"accuracy_floor":90,"variants":[{"id":"now","provider":"replay"}],"graders":[{"id":"e","type":"exact"}],` +
		goal + fmt.Sprintf(cases, rec, "holdout", true, `,"expected":null`, `,"replay":{"now":{"output":null}}`) + `}`
	st := mustGuide(t, draft)
	if !st.Ready || len(st.ToConfirm) != 2 || st.CasesNeeded != 35 {
		t.Fatalf("expected a ready draft with 2 answers to confirm and 35 cases needed, got %+v", st)
	}
	if _, err := parseSuite(draft); err != nil {
		t.Fatalf("a ready draft must be valid: %v", err)
	}
}

func TestSetupGuideReportsEveryProblemAtOnce(t *testing.T) {
	st := mustGuide(t, `{"version":1,"name":"my-business-process","objective":"y","accuracy_floor":900,"repeats":0,"workers":4,"timeout_seconds":30,
		"variants":[{"id":"v","provider":"replay"},{"id":"v","provider":"replay"},{"id":"claude","provider":"anthropic"}],
		"graders":[{"id":"q","type":"field","path":"quantity"},{"id":"x","type":"fuzzy"},{"id":"g","type":"rag_groundedness"}],
		"cases":[{"id":"c 1","split":"test","category":"o","input":"sample dev input","expected":"b","replay":{"old":{"output":"b"}}},
		         {"id":"c2","split":"dev","category":"o","input":"Same","expected":"b"},{"id":"c3","split":"holdout","category":"o","input":"same","expected":"b"}]}`)
	for _, want := range [][2]string{
		{"thresholds", "invalid thresholds"}, {"repeats", "repeats must be"}, {"variant v", "used twice"},
		{"variant claude", "model and max_tokens"}, {"grader q", "JSON pointer"}, {"grader x", "unsupported grader type"},
		{"case c 1", "invalid or duplicate case ID"}, {"case c 1", "sample case"}, {"case c 1", "not a variant"},
		{"case c2", "needs the documents"}, {"name", "sample one"}, {"cases", "both dev"},
	} {
		if !hasProblem(st, want[0], want[1]) {
			t.Errorf("missing problem %q at %q in %+v", want[1], want[0], st.Problems)
		}
	}
	if st = mustGuide(t, `{"nome":"x"}`); !hasProblem(st, "draft", "unknown field") {
		t.Errorf("a misspelled field must be reported: %+v", st.Problems)
	}
	if _, err := setupGuide(`[1]`); err == nil {
		t.Error("a draft that is not an object must be refused")
	}
}

// The published examples have to pass the guide, or the guide is too strict.
func TestSetupGuideAcceptsTheExamples(t *testing.T) {
	for _, name := range []string{"orders.json", "agent_rag.json"} {
		b, err := os.ReadFile("../../examples/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if st := mustGuide(t, string(b)); len(st.Problems) > 0 {
			t.Errorf("%s: %+v", name, st.Problems)
		}
	}
}

// Every example in the guide is graded by the engine.
func TestGraderExamplesAreTrue(t *testing.T) {
	ctx := context.Background()
	for _, guide := range graderGuides() {
		if !eval.HasGrader(guide.Type) {
			t.Errorf("%s is explained but does not exist", guide.Type)
		}
		if guide.Example == nil {
			if guide.Type != "human" && guide.Type != "judge" {
				t.Errorf("%s has no example", guide.Type)
			}
			continue
		}
		e := guide.Example
		bad := e.Case
		if e.BadCase != nil {
			bad = *e.BadCase
		}
		if v := eval.Grade(ctx, eval.Runner{}, eval.Suite{}, e.Grader, e.Case, e.GoodAnswer, nil, ""); v.Verdict != "correct" {
			t.Errorf("%s: the good answer is %s (%s)", guide.Type, v.Verdict, v.Reason)
		}
		if v := eval.Grade(ctx, eval.Runner{}, eval.Suite{}, e.Grader, bad, e.BadAnswer, nil, ""); v.Verdict != "incorrect" {
			t.Errorf("%s: the bad answer is %s (%s)", guide.Type, v.Verdict, v.Reason)
		}
	}
	for _, name := range []string{"exact", "field", "contains", "not_contains", "regex", "json_schema", "human", "judge", "tool_calls", "rag_groundedness", "rag_context_recall"} {
		if _, ok := guideFor(name); !ok {
			t.Errorf("%s is not explained", name)
		}
	}
	if _, err := explainGraders("fuzzy"); err == nil {
		t.Error("an unknown check must be refused")
	}
}

func bigSuite(cases int) string {
	list := make([]string, cases)
	for i := range list {
		answer := "ok"
		if i%10 == 0 {
			answer = "no"
		}
		list[i] = fmt.Sprintf(`{"id":"c%d","split":"holdout","category":"o","critical":%t,"input":"question %d","expected":"ok","replay":{"now":{"output":"%s"}}}`, i, i == 990, i, answer)
	}
	return `{"version":1,"name":"Big","objective":"o","accuracy_floor":95,"max_regression_pp":0,"repeats":1,"workers":4,"timeout_seconds":30,"variants":[{"id":"now","provider":"replay"}],"graders":[{"id":"e","type":"exact"}],"cases":[` + strings.Join(list, ",") + `]}`
}

func TestFilesKeepLargeTestsOutOfTheConversation(t *testing.T) {
	dir := t.TempDir()
	cs, done := connectWith(t, Config{Dir: dir})
	defer done()
	suite := bigSuite(5000)
	if out, bad := callToolJSON(t, cs, "save_suite", map[string]any{"file": "suite.json", "suite_json": suite}); bad || out["saved"] != "suite.json" {
		t.Fatalf("save_suite: %+v", out)
	}
	if _, bad := callToolJSON(t, cs, "run_replay", map[string]any{"suite_json": suite}); !bad {
		t.Fatal("5000 trials as text must be refused")
	}
	out, bad := callToolJSON(t, cs, "run_replay", map[string]any{"suite_file": "suite.json", "save_report_as": "report.json"})
	if bad || out["report"] != nil || out["report_file"] != "report.json" {
		t.Fatalf("run_replay: %+v", out)
	}
	raw, _ := json.Marshal(out)
	if len(raw) > 8000 {
		t.Fatalf("the reply is %d bytes", len(raw))
	}
	summary := out["summary"].(map[string]any)
	first := summary["failures"].([]any)[0].(map[string]any)
	if first["case"] != "c990" || summary["more_failures"].(float64) != 480 {
		t.Fatalf("the critical failure must come first, and the others be counted: %+v", summary)
	}
	if out, _ = callToolJSON(t, cs, "run_replay", map[string]any{"suite_file": "suite.json"}); out["report"] != nil || out["report_left_out"] == nil {
		t.Fatal("a large report must be left out of the reply")
	}
	if out, bad = callToolJSON(t, cs, "diagnose_failures", map[string]any{"report_file": "report.json"}); bad || out["failed_trials"].(float64) != 500 {
		t.Fatalf("diagnose_failures: %+v", out)
	}
	if out, bad = callToolJSON(t, cs, "diff_reports", map[string]any{"baseline_report_file": "report.json", "candidate_report_file": "report.json"}); bad {
		t.Fatalf("diff_reports: %+v", out)
	}
	files, _ := callToolJSON(t, cs, "list_files", nil)
	if b, _ := json.Marshal(files); !strings.Contains(string(b), `"kind":"report"`) || !strings.Contains(string(b), `"kind":"suite"`) {
		t.Fatalf("list_files: %s", b)
	}
}

func TestFilesStayInsideTheFolder(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "work")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(name, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(parent, "secret.json"), bigSuite(1))
	write(filepath.Join(dir, "notes.json"), `{"mine":true}`)
	write(filepath.Join(dir, "suite.json"), bigSuite(1))
	write(filepath.Join(dir, ".hidden.json"), bigSuite(1))
	if err := os.Symlink(filepath.Join(parent, "secret.json"), filepath.Join(dir, "link.json")); err != nil {
		t.Fatal(err)
	}
	cs, done := connectWith(t, Config{Dir: dir})
	defer done()

	for _, name := range []string{"../secret.json", filepath.Join(parent, "secret.json"), "link.json", ".hidden.json", "suite.txt", "missing.json"} {
		if out, bad := callToolJSON(t, cs, "validate_suite", map[string]any{"suite_file": name}); !bad {
			t.Errorf("%s was read: %+v", name, out)
		}
	}
	for name, args := range map[string]map[string]any{
		"outside":         {"file": "../new.json"},
		"through a link":  {"file": "link.json", "replace": true},
		"not a suite":     {"file": "notes.json", "replace": true},
		"without replace": {"file": "suite.json"},
	} {
		args["suite_json"] = bigSuite(2)
		if out, bad := callToolJSON(t, cs, "save_suite", args); !bad {
			t.Errorf("%s: saved %+v", name, out)
		}
	}
	if out, bad := callToolJSON(t, cs, "run_replay", map[string]any{"suite_file": "suite.json", "save_report_as": "notes.json"}); !bad {
		t.Errorf("a report replaced a file: %+v", out)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "notes.json")); string(b) != `{"mine":true}` {
		t.Errorf("notes.json changed: %s", b)
	}
	if out, bad := callToolJSON(t, cs, "save_suite", map[string]any{"file": "suite.json", "suite_json": bigSuite(3), "replace": true}); bad {
		t.Errorf("a suite could not be replaced: %+v", out)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "suite.json")); string(b) != bigSuite(3) {
		t.Error("suite.json was not replaced")
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 4 {
		t.Errorf("files left behind: %v", entries)
	}
}

func TestWithoutAFolderNoFileIsTouched(t *testing.T) {
	cs, done := connectInMemory(t)
	defer done()
	out, bad := callToolJSON(t, cs, "validate_suite", map[string]any{"suite_file": "suite.json"})
	if !bad || !strings.Contains(out["error"].(string), "--dir") {
		t.Fatalf("expected an explanation, got %+v", out)
	}
	if _, bad := callToolJSON(t, cs, "run_replay", map[string]any{"suite_json": bigSuite(1), "save_report_as": "r.json"}); !bad {
		t.Fatal("a report was saved without a folder")
	}
}

const liveModel = "test-model"

// fakeModel answers like a real provider and counts the calls it receives.
func fakeModel(t *testing.T, status int) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	calls := &atomic.Int64{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, `{"model":"test-model","choices":[{"message":{"content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":100,"completion_tokens":10}}`)
	}))
	t.Cleanup(srv.Close)
	return srv, calls
}

func liveSuite(endpoint, extra string) string {
	return fmt.Sprintf(`{"version":1,"name":"Live","objective":"o","accuracy_floor":90,"max_regression_pp":0,"repeats":1,"workers":2,"timeout_seconds":10,
		"variants":[{"id":"new","provider":"openai","model":"test-model","endpoint":"%s/v1/chat/completions","max_tokens":100%s}],"graders":[{"id":"e","type":"exact"}],
		"cases":[{"id":"a","split":"holdout","category":"o","critical":true,"input":"x","expected":"ok"},{"id":"b","split":"holdout","category":"o","input":"y","expected":"ok"}]}`, endpoint, extra)
}

func liveServerConfig(t *testing.T, endpoint string, budget float64) Config {
	t.Helper()
	policy, err := netsec.NewPolicy(netsec.PolicyConfig{AllowHosts: []string{strings.TrimPrefix(endpoint, "http://")}, AllowLoopback: true, AllowInsecureHTTPLoopback: true})
	if err != nil {
		t.Fatal(err)
	}
	return Config{Live: &LiveConfig{Policy: policy, Models: map[string]ModelPrice{liveModel: {Input: 1000, Output: 1000}}, BudgetUSD: budget}}
}

func TestRunLiveSpendsOnlyWhatTheUserApproved(t *testing.T) {
	srv, calls := fakeModel(t, http.StatusOK)
	cs, done := connectWith(t, liveServerConfig(t, srv.URL, 1.5))
	defer done()
	// The suite declares a price of zero: the price of the user must win.
	suite := liveSuite(srv.URL, `,"input_usd_per_million":0,"output_usd_per_million":0`)

	est, bad := callToolJSON(t, cs, "run_live", map[string]any{"suite_json": suite})
	if bad || est["started"] != false || calls.Load() != 0 {
		t.Fatalf("the estimate must not call the model: %+v, %d calls", est, calls.Load())
	}
	most := est["max_cost_usd"].(float64)
	if most < 0.2 {
		t.Fatalf("the price in the suite was believed: %v", most)
	}
	if out, _ := callToolJSON(t, cs, "run_live", map[string]any{"suite_json": suite, "approved_cost_usd": most / 2}); out["started"] != false || calls.Load() != 0 {
		t.Fatalf("a run above the approved cost started: %+v", out)
	}
	out, bad := callToolJSON(t, cs, "run_live", map[string]any{"suite_json": suite, "approved_cost_usd": most})
	if bad || calls.Load() != 2 || out["summary"].(map[string]any)["gate_passed"] != true {
		t.Fatalf("run_live: %+v, %d calls", out, calls.Load())
	}
	if left := out["remaining_budget_usd"].(float64); left < 1.27 || left > 1.29 { // 2 calls of 110 tokens at $0.001
		t.Fatalf("remaining budget %v", left)
	}
}

func TestRunLiveBudgetCoversTheWholeSession(t *testing.T) {
	srv, calls := fakeModel(t, http.StatusServiceUnavailable)
	cs, done := connectWith(t, liveServerConfig(t, srv.URL, 1.2))
	defer done()
	args := map[string]any{"suite_json": liveSuite(srv.URL, ""), "approved_cost_usd": 100}
	if out, bad := callToolJSON(t, cs, "run_live", args); bad || out["summary"].(map[string]any)["gate_passed"] != false {
		t.Fatalf("a failing provider must give a blocked report: %+v", out)
	}
	before := calls.Load()
	if before != 2 {
		t.Fatalf("expected 2 calls and no retry, got %d", before)
	}
	// The cost of failed calls is unknown, so the highest one is counted.
	out, bad := callToolJSON(t, cs, "run_live", args)
	if !bad || !strings.Contains(out["error"].(string), "budget is left") || calls.Load() != before {
		t.Fatalf("the budget did not stop the second run: %+v", out)
	}
}

func TestRunLiveRefusesWhatTheUserDidNotAllow(t *testing.T) {
	srv, calls := fakeModel(t, http.StatusOK)
	other, otherCalls := fakeModel(t, http.StatusOK)
	cs, done := connectWith(t, liveServerConfig(t, srv.URL, 100))
	defer done()
	for name, suite := range map[string]string{
		"another model":    strings.Replace(liveSuite(srv.URL, ""), liveModel, "expensive-model", 1),
		"unbounded answer": strings.Replace(liveSuite(srv.URL, ""), `"max_tokens":100`, `"max_tokens":0`, 1),
		"own program":      strings.Replace(liveSuite(srv.URL, ""), `"provider":"openai"`, `"provider":"http"`, 1),
	} {
		if out, bad := callToolJSON(t, cs, "run_live", map[string]any{"suite_json": suite, "approved_cost_usd": 100}); !bad {
			t.Errorf("%s: %+v", name, out)
		}
	}
	out, _ := callToolJSON(t, cs, "run_live", map[string]any{"suite_json": liveSuite(other.URL, ""), "approved_cost_usd": 100})
	if summary, ok := out["summary"].(map[string]any); !ok || summary["failure_kind"] != "security_blocked" {
		t.Errorf("another address: %+v", out)
	}
	if calls.Load()+otherCalls.Load() != 0 {
		t.Errorf("%d calls were made", calls.Load()+otherCalls.Load())
	}
}

func TestLiveToolExistsOnlyWhenAllowed(t *testing.T) {
	cs, done := connectWith(t, Config{Dir: t.TempDir()})
	defer done()
	tools, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tools.Tools {
		if tool.Name == "run_live" {
			t.Fatal("run_live is offered without --allow-network")
		}
		if writes := tool.Name == "save_suite" || tool.Name == "run_replay"; writes == tool.Annotations.ReadOnlyHint {
			t.Errorf("%s: wrong read only hint", tool.Name)
		}
	}
	if !strings.Contains(cs.InitializeResult().Instructions, "setup_guide") {
		t.Error("the assistant gets no instructions")
	}
	policy, _ := netsec.NewPolicy(netsec.PolicyConfig{})
	for name, live := range map[string]*LiveConfig{
		"no budget": {Policy: policy, Models: map[string]ModelPrice{"m": {}}},
		"no models": {Policy: policy, BudgetUSD: 1},
	} {
		if _, err := BuildServer(Config{Live: live}); err == nil {
			t.Errorf("%s: the server started", name)
		}
	}
	for _, bad := range []string{"m", "m=1", "m=a/2", "m=-1/2", "=1/2", "m=NaN/1"} {
		if _, err := ParseModelPrices([]string{bad}); err == nil {
			t.Errorf("price %q was accepted", bad)
		}
	}
}
