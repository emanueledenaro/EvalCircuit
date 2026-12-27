package mcpserver

import (
	"context"
	"encoding/json"
	"evalcircuit/internal/eval"
	"os"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func connectInMemory(t *testing.T) (*mcp.ClientSession, func()) {
	t.Helper()
	return connectWith(t, Config{})
}

func connectWith(t *testing.T, cfg Config) (*mcp.ClientSession, func()) {
	t.Helper()
	ctx := context.Background()
	ct, st := mcp.NewInMemoryTransports()
	server, err := BuildServer(cfg)
	if err != nil {
		t.Fatalf("build server: %v", err)
	}
	ss, err := server.Connect(ctx, st, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "audit-client", Version: "1.0"}, nil)
	cs, err := client.Connect(ctx, ct, nil)
	if err != nil {
		_ = ss.Close()
		t.Fatalf("client connect: %v", err)
	}
	return cs, func() {
		_ = cs.Close()
		_ = ss.Close()
	}
}

func callToolJSON(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) (map[string]any, bool) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("CallTool %s error: %v", name, err)
	}
	txt := res.Content[0].(*mcp.TextContent).Text
	var out map[string]any
	if err := json.Unmarshal([]byte(txt), &out); err != nil {
		t.Fatalf("CallTool %s invalid JSON (%q): %v", name, txt, err)
	}
	return out, res.IsError
}

func TestMCP_ToolsPromptsResourcesAndAnnotations(t *testing.T) {
	cs, cleanup := connectInMemory(t)
	defer cleanup()

	tl, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(tl.Tools) != 10 {
		t.Fatalf("expected 10 tools, got %d", len(tl.Tools))
	}
	for _, tool := range tl.Tools {
		if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
			t.Fatalf("tool %s missing ReadOnlyHint annotation", tool.Name)
		}
	}

	pl, err := cs.ListPrompts(context.Background(), nil)
	if err != nil || len(pl.Prompts) == 0 {
		t.Fatalf("expected prompt registered, got %+v err=%v", pl, err)
	}
	rl, err := cs.ListResources(context.Background(), nil)
	if err != nil || len(rl.Resources) == 0 {
		t.Fatalf("expected resource registered, got %+v err=%v", rl, err)
	}

	ordersBytes, err := os.ReadFile("../../examples/orders.json")
	if err != nil {
		t.Fatal(err)
	}
	ordersJSON := string(ordersBytes)

	// 1) eval_blueprint
	bp, isErr := callToolJSON(t, cs, "eval_blueprint", nil)
	if isErr || bp["steps"] == nil {
		t.Fatalf("eval_blueprint failed: %+v", bp)
	}

	// 2) validate_suite includes dataset quality
	val, isErr := callToolJSON(t, cs, "validate_suite", map[string]any{"suite_json": ordersJSON})
	if isErr || val["valid"] != true || val["dataset_quality"] == nil {
		t.Fatalf("validate_suite failed: %+v", val)
	}

	// 3) run_replay works WITHOUT requiring split (defaults to holdout)
	runOut, isErr := callToolJSON(t, cs, "run_replay", map[string]any{"suite_json": ordersJSON})
	if isErr || runOut["report"] == nil {
		t.Fatalf("run_replay without split failed: %+v", runOut)
	}
	repRaw, _ := json.Marshal(runOut["report"])

	// 4) diagnose_failures groups failures including by_variant
	diag, isErr := callToolJSON(t, cs, "diagnose_failures", map[string]any{"report_json": string(repRaw)})
	if isErr || diag["failed_trials"].(float64) != 4 || diag["by_variant"] == nil {
		t.Fatalf("diagnose_failures unexpected: %+v", diag)
	}

	// 5) diff_reports compares compatible reports and rejects incompatible ones
	diffOut, isErr := callToolJSON(t, cs, "diff_reports", map[string]any{
		"baseline_report_json":  string(repRaw),
		"candidate_report_json": string(repRaw),
	})
	if isErr || diffOut["diffs"] == nil {
		t.Fatalf("diff_reports failed: %+v", diffOut)
	}
	incompat := strings.Replace(string(repRaw), `"split":"holdout"`, `"split":"dev"`, 1)
	if _, isErr := callToolJSON(t, cs, "diff_reports", map[string]any{
		"baseline_report_json":  string(repRaw),
		"candidate_report_json": incompat,
	}); !isErr {
		t.Fatal("expected diff_reports to reject incompatible splits")
	}

	// 5b) run_replay flags offline_limitations when judge is in Case.Graders
	perCaseJudgeSuite := `{"version":1,"name":"j","objective":"y","accuracy_floor":90,"max_regression_pp":0,"repeats":1,"workers":1,"timeout_seconds":10,"variants":[{"id":"c","provider":"replay"}],"graders":[{"id":"e","type":"exact"}],"judge":{"id":"j","provider":"http","endpoint":"https://judge.example.com/eval"},"cases":[{"id":"c1","split":"holdout","category":"ord","input":"a","expected":"a","graders":[{"id":"sem","type":"judge","rubric":"check"}],"replay":{"c":{"output":"a"}}}]}`
	perCaseOut, isErr := callToolJSON(t, cs, "run_replay", map[string]any{"suite_json": perCaseJudgeSuite})
	if isErr || perCaseOut["offline_limitations"] == nil {
		t.Fatalf("expected offline_limitations for per-case judge, got %+v", perCaseOut)
	}

	// 6) production_handoff uses actual suite variant ID, real host:port, judge endpoint, and host-scoped bind-key
	minimal := `{"version":1,"name":"x","objective":"y","accuracy_floor":90,"max_regression_pp":0,"repeats":1,"workers":1,"timeout_seconds":10,"variants":[{"id":"prod-v7","provider":"http","endpoint":"https://svc.example.com:8443/eval","key_env":"svc_tok"}],"graders":[{"id":"exact","type":"exact"}],"judge":{"id":"j","provider":"http","endpoint":"https://judge.example.com:9443/eval","key_env":"j_tok"},"cases":[{"id":"c1","split":"holdout","category":"ord","critical":true,"input":"a","expected":"b","graders":[{"id":"sem","type":"judge","rubric":"ok"},{"id":"hum","type":"human"}]}]}`
	handoff, isErr := callToolJSON(t, cs, "production_handoff", map[string]any{"suite_json": minimal})
	if isErr {
		t.Fatalf("production_handoff error: %+v", handoff)
	}
	cmdStr, _ := handoff["command"].(string)
	baseStr, _ := handoff["baseline_command"].(string)
	if !strings.Contains(cmdStr, "--variant prod-v7") ||
		!strings.Contains(cmdStr, "--allow-host svc.example.com:8443") ||
		!strings.Contains(cmdStr, "--allow-host judge.example.com:9443") ||
		!strings.Contains(cmdStr, "--bind-key svc_tok@svc.example.com:8443=") ||
		!strings.Contains(cmdStr, "--reviews reviews.json") ||
		!strings.Contains(baseStr, "--sign-key-env") {
		t.Fatalf("production_handoff missing real host/binding/baseline cmd: cmd=%q base=%q", cmdStr, baseStr)
	}

	// 7) run_replay refuses non-replay variant offline
	if _, isErr := callToolJSON(t, cs, "run_replay", map[string]any{"suite_json": minimal}); !isErr {
		t.Fatal("expected run_replay to reject non-replay variant")
	}

	// 8) calibrate_judge works over MCP
	rep := eval.Report{
		Version: 1, Suite: "s", Split: "holdout",
		Trials: []eval.Trial{
			{Variant: "v", Case: "c1", Repeat: 1, OutputHash: "h1", Grades: []eval.Verdict{{ID: "j", Verdict: "correct"}}},
			{Variant: "v", Case: "c2", Repeat: 1, OutputHash: "h2", Grades: []eval.Verdict{{ID: "j", Verdict: "incorrect"}}},
		},
	}
	rb, _ := json.Marshal(rep)
	revs, _ := json.Marshal(map[string]eval.Review{
		"v/c1/1/j": {Hash: "h1", Verdict: "correct"},
		"v/c2/1/j": {Hash: "h2", Verdict: "incorrect"},
	})
	cal, isErr := callToolJSON(t, cs, "calibrate_judge", map[string]any{
		"report_json":  string(rb),
		"judge_id":     "j",
		"reviews_json": string(revs),
	})
	if isErr || cal["tp"].(float64) != 1 || cal["tn"].(float64) != 1 {
		t.Fatalf("calibrate_judge unexpected: %+v", cal)
	}
}

// The commands of production_handoff are run by people and assistants.
func TestHandoffRefusesShellCommandsInTheSuite(t *testing.T) {
	cs, cleanup := connectInMemory(t)
	defer cleanup()
	suite := func(endpoint, key string) string {
		return `{"version":1,"name":"x","objective":"y","accuracy_floor":90,"max_regression_pp":0,"repeats":1,"workers":1,"timeout_seconds":10,"variants":[{"id":"v","provider":"http","endpoint":"` + endpoint + `","key_env":"` + key + `"}],"graders":[{"id":"e","type":"exact"}],"cases":[{"id":"c","split":"holdout","category":"o","input":"a","expected":"b"}]}`
	}
	for _, bad := range [][2]string{{"https://a.example/x", "K;touch pwned;echo "}, {"https://a.example;touch$IFS$()pwned;echo/x", "K"}} {
		if out, isErr := callToolJSON(t, cs, "production_handoff", map[string]any{"suite_json": suite(bad[0], bad[1])}); !isErr {
			t.Errorf("a command was written: %v", out["command"])
		}
		out, _ := callToolJSON(t, cs, "setup_guide", map[string]any{"draft_json": suite(bad[0], bad[1])})
		if b, _ := json.Marshal(out["problems"]); !strings.Contains(string(b), "variant v") {
			t.Errorf("the guide does not report the problem: %s", b)
		}
	}
}
