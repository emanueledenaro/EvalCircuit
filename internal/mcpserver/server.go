package mcpserver

import (
	"context"
	"encoding/json"
	"evalcircuit/internal/eval"
	"fmt"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"strings"
)

type SuiteInput struct {
	SuiteJSON string `json:"suite_json" jsonschema:"Version 1 suite configuration as JSON; no secrets or unredacted production data"`
}
type RunInput struct {
	SuiteJSON    string `json:"suite_json" jsonschema:"Version 1 suite with recorded outputs; use replay variants only"`
	Split        string `json:"split" jsonschema:"dev, holdout, all, or live"`
	BaselineJSON string `json:"baseline_json,omitempty" jsonschema:"Optional previous report on an equivalent suite"`
}

func result(v any) (*mcp.CallToolResult, any, error) {
	b, e := json.Marshal(v)
	if e != nil {
		return nil, nil, e
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(b)}}}, nil, nil
}
func parse(s string) (eval.Suite, error) {
	var suite eval.Suite
	if len(s) > 4*1024*1024 {
		return suite, fmt.Errorf("suite too large")
	}
	if e := eval.Decode(strings.NewReader(s), &suite); e != nil {
		return suite, e
	}
	return suite, eval.Valid(suite)
}
func Serve(ctx context.Context) error {
	server := mcp.NewServer(&mcp.Implementation{Name: "evalcircuit", Version: "0.1.0"}, nil)
	mcp.AddTool(server, &mcp.Tool{Name: "eval_blueprint", Description: "Design a task-specific evaluation plan. Returns a checklist, configuration schema example and production guardrails."}, func(ctx context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		return result(map[string]any{"workflow": []string{"Agree on measurable quality floor and failure impact with owner.", "Collect representative de-identified examples; separate dev and holdout; label expected outputs and edge cases.", "Design deterministic graders first. Use rubric judge for nuance, calibrate against human labels; unknown fails closed.", "Evaluate several variants on identical cases, repeat runs, inspect failures; improve prompt before switching model.", "Select cheapest eligible variant using cost per correct. Keep approved report as baseline.", "Require real holdout gate for deployment; evaluate sampled, redacted live outputs without golden answers and convert verified failures into regression cases."}, "schema": map[string]any{"version": 1, "name": "your suite", "objective": "measurable objective", "accuracy_floor": 90, "max_regression_pp": 0, "repeats": 2, "workers": 4, "timeout_seconds": 30, "variants": []map[string]any{{"id": "candidate", "provider": "replay"}}, "graders": []map[string]any{{"id": "correctness", "type": "exact"}}, "cases": []map[string]any{{"id": "c1", "split": "holdout", "category": "ordinary", "input": "sample", "expected": "expected", "replay": map[string]any{"candidate": map[string]any{"output": "recorded output"}}}}}, "warning": "Example is synthetic; an analyst must validate real labels and thresholds. MCP runs are offline only."})
	})
	mcp.AddTool(server, &mcp.Tool{Name: "validate_suite", Description: "Validate a complete JSON suite against the shared Go evaluation engine. No network calls."}, func(ctx context.Context, req *mcp.CallToolRequest, in SuiteInput) (*mcp.CallToolResult, any, error) {
		s, e := parse(in.SuiteJSON)
		if e != nil {
			return result(map[string]any{"valid": false, "error": e.Error()})
		}
		return result(map[string]any{"valid": true, "cases": len(s.Cases), "variants": len(s.Variants), "hash": eval.Hash(s)})
	})
	mcp.AddTool(server, &mcp.Tool{Name: "run_replay", Description: "Evaluate recorded outputs and regression gate with no external API calls. Do not invent output records."}, func(ctx context.Context, req *mcp.CallToolRequest, in RunInput) (*mcp.CallToolResult, any, error) {
		s, e := parse(in.SuiteJSON)
		if e != nil {
			return nil, nil, e
		}
		for _, v := range s.Variants {
			if v.Provider != "replay" {
				return nil, nil, fmt.Errorf("MCP is offline only; use approved CLI --allow-network")
			}
		}
		if len(s.Cases)*len(s.Variants)*s.Repeats > 1000 {
			return nil, nil, fmt.Errorf("MCP maximum 1000 trials")
		}
		o := eval.Options{Split: in.Split}
		if o.Split == "" {
			o.Split = "holdout"
		}
		if in.BaselineJSON != "" {
			o.Baseline = &eval.Report{}
			if e := eval.Decode(strings.NewReader(in.BaselineJSON), o.Baseline); e != nil {
				return nil, nil, e
			}
		}
		r, e := eval.Run(ctx, s, o)
		if e != nil {
			return nil, nil, e
		}
		return result(r)
	})
	mcp.AddTool(server, &mcp.Tool{Name: "production_handoff", Description: "Return a runnable release-gate command and safety checklist for a validated suite. It never writes files, spends money or deploys."}, func(ctx context.Context, req *mcp.CallToolRequest, in SuiteInput) (*mcp.CallToolResult, any, error) {
		s, e := parse(in.SuiteJSON)
		if e != nil {
			return nil, nil, e
		}
		return result(map[string]any{"suite": s.Name, "command": "evalcircuit run --config suite.json --split holdout --variant candidate --baseline approved.json --require-real --allow-network --out report.json", "exit_codes": map[string]string{"0": "pass", "1": "configuration or execution error", "2": "quality gate blocked"}, "required": []string{"Save reviewed suite.json; choose exact candidate ID.", "Use a read-only staging endpoint or simulation of side effects.", "Configure credentials in environment/secret store, not configuration.", "Approve real-data labels and baseline; exclude replay from release gate.", "Set a CI budget, configure required branch checks, avoid untrusted PR secrets.", "Review failures and rerun before promotion."}})
	})
	return server.Run(ctx, &mcp.StdioTransport{})
}
