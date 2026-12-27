package mcpserver

import (
	"context"
	"encoding/json"
	"evalcircuit/internal/eval"
	"fmt"
	"net/url"
	"sort"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const maxMCPJSONBytes = 4 * 1024 * 1024

type SuiteInput struct {
	SuiteJSON string `json:"suite_json" jsonschema:"Version 1 suite configuration as JSON; no secrets or unredacted production data"`
}

type RunInput struct {
	SuiteJSON    string `json:"suite_json" jsonschema:"Version 1 suite with recorded outputs; use replay variants only"`
	Split        string `json:"split,omitempty" jsonschema:"Optional split (dev, holdout, all, or live); defaults to holdout"`
	Variant      string `json:"variant,omitempty" jsonschema:"Optional single variant ID to evaluate"`
	BaselineJSON string `json:"baseline_json,omitempty" jsonschema:"Optional previous report JSON on an equivalent suite"`
	ReviewsJSON  string `json:"reviews_json,omitempty" jsonschema:"Optional human review map JSON bound to output hashes"`
}

type ReportInput struct {
	ReportJSON string `json:"report_json" jsonschema:"EvalCircuit report JSON produced by run or run_replay"`
}

type DiffInput struct {
	BaselineReportJSON  string `json:"baseline_report_json" jsonschema:"Baseline EvalCircuit report JSON"`
	CandidateReportJSON string `json:"candidate_report_json" jsonschema:"Candidate EvalCircuit report JSON"`
}

type CalibrateInput struct {
	ReportJSON  string `json:"report_json" jsonschema:"EvalCircuit report JSON containing judge verdicts"`
	JudgeID     string `json:"judge_id" jsonschema:"ID of the judge grader to calibrate"`
	ReviewsJSON string `json:"reviews_json" jsonschema:"Human review labels JSON bound to output hashes"`
}

type HandoffInput struct {
	SuiteJSON     string `json:"suite_json" jsonschema:"Version 1 suite configuration as JSON; no secrets or unredacted production data"`
	TargetVariant string `json:"target_variant,omitempty" jsonschema:"Optional variant ID to generate commands for; defaults to the last variant in the suite"`
}

func jsonResult(v any) (*mcp.CallToolResult, any, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, nil, err
	}
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: string(b)}},
	}, nil, nil
}

func errResult(msg string) (*mcp.CallToolResult, any, error) {
	b, _ := json.Marshal(map[string]any{"error": msg})
	return &mcp.CallToolResult{
		IsError: true,
		Content: []mcp.Content{&mcp.TextContent{Text: string(b)}},
	}, nil, nil
}

func parseSuite(s string) (eval.Suite, error) {
	var suite eval.Suite
	if len(s) > maxMCPJSONBytes {
		return suite, fmt.Errorf("suite JSON exceeds %d bytes", maxMCPJSONBytes)
	}
	if err := eval.Decode(strings.NewReader(s), &suite); err != nil {
		return suite, err
	}
	return suite, eval.Valid(suite)
}

func parseReport(s string) (eval.Report, error) {
	var rep eval.Report
	if len(s) > maxMCPJSONBytes {
		return rep, fmt.Errorf("report JSON exceeds %d bytes", maxMCPJSONBytes)
	}
	if err := eval.Decode(strings.NewReader(s), &rep); err != nil {
		return rep, err
	}
	return rep, nil
}

func parseReviews(s string) (map[string]eval.Review, error) {
	if len(s) > maxMCPJSONBytes {
		return nil, fmt.Errorf("reviews JSON exceeds %d bytes", maxMCPJSONBytes)
	}
	var revs map[string]eval.Review
	if err := eval.Decode(strings.NewReader(s), &revs); err != nil {
		return nil, err
	}
	return revs, nil
}

func readOnlyAnnotations(title string) *mcp.ToolAnnotations {
	ro := true
	idem := true
	openWorld := false
	return &mcp.ToolAnnotations{
		Title:          title,
		ReadOnlyHint:   ro,
		IdempotentHint: idem,
		OpenWorldHint:  &openWorld,
	}
}

// BuildServer constructs the EvalCircuit MCP server with all read-only, offline tools,
// prompt templates, and schema resources. Agents cannot run paid network calls, read host
// secrets, or self-approve production releases.
func BuildServer() *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "evalcircuit", Version: "0.3.1"}, nil)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "eval_blueprint",
		Description: "Return a task-specific 6-step enterprise evaluation workflow, v1 suite template, and production guardrails.",
		Annotations: readOnlyAnnotations("Evaluation Blueprint"),
	}, func(_ context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		return jsonResult(map[string]any{
			"steps": []string{
				"1. Define business process and measurable expected outcome with the process owner.",
				"2. Agree on success criteria: accuracy floor, zero critical failures, P95 latency, cost-per-correct ceiling.",
				"3. Curate representative de-identified examples; keep dev and holdout strictly disjoint; require human label approval.",
				"4. Prefer deterministic graders first (exact, field, json_schema, regex, not_contains); add rubric judge for semantics and calibrate against human labels.",
				"5. Evaluate baseline vs candidate on identical cases, inspect per-case regressions and Wilson 95% CIs.",
				"6. Protect production with signed real holdout baselines, --require-real, --max-budget-usd, and periodic live sampling.",
			},
			"schema_template": starterBlueprintSuite(),
			"guardrails": []string{
				"MCP is strictly offline and read-only: no network calls, no credential access, no spending, no self-approval.",
				"Operators must approve expected answers, run paid CLI commands explicitly, and sign approved baselines.",
			},
		})
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "validate_suite",
		Description: "Validate a v1 suite JSON against the shared Go engine and include a dataset quality summary. No network calls.",
		Annotations: readOnlyAnnotations("Validate Suite"),
	}, func(_ context.Context, _ *mcp.CallToolRequest, in SuiteInput) (*mcp.CallToolResult, any, error) {
		s, err := parseSuite(in.SuiteJSON)
		if err != nil {
			return jsonResult(map[string]any{"valid": false, "error": err.Error()})
		}
		q := eval.CheckDatasetQuality(s)
		return jsonResult(map[string]any{
			"valid":           true,
			"cases":           len(s.Cases),
			"variants":        len(s.Variants),
			"graders":         len(s.Graders),
			"hash":            eval.Hash(s),
			"policy_hash":     eval.PolicyDigest(s),
			"dataset_quality": q,
		})
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "check_dataset_quality",
		Description: "Audit a suite for dev/holdout input leakage, missing critical cases in holdout, duplicate inputs, small sample size, and replay repeat inflation.",
		Annotations: readOnlyAnnotations("Check Dataset Quality"),
	}, func(_ context.Context, _ *mcp.CallToolRequest, in SuiteInput) (*mcp.CallToolResult, any, error) {
		s, err := parseSuite(in.SuiteJSON)
		if err != nil {
			return errResult(err.Error())
		}
		return jsonResult(eval.CheckDatasetQuality(s))
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "run_replay",
		Description: "Evaluate recorded replay outputs offline with optional baseline and human review labels. Never invents outputs or makes network calls.",
		Annotations: readOnlyAnnotations("Run Offline Replay"),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in RunInput) (*mcp.CallToolResult, any, error) {
		s, err := parseSuite(in.SuiteJSON)
		if err != nil {
			return errResult(err.Error())
		}
		for _, v := range s.Variants {
			if v.Provider != "replay" {
				return errResult("MCP is offline only; replay variants required (use CLI --allow-network for live providers)")
			}
		}
		if len(s.Cases)*len(s.Variants)*s.Repeats > 1000 {
			return errResult("MCP maximum 1000 trials per run_replay call")
		}
		opt := eval.Options{
			Split:   in.Split,
			Variant: in.Variant,
		}
		if opt.Split == "" {
			opt.Split = "holdout"
		}
		if in.BaselineJSON != "" {
			base, err := parseReport(in.BaselineJSON)
			if err != nil {
				return errResult("invalid baseline_json: " + err.Error())
			}
			opt.Baseline = &base
		}
		if in.ReviewsJSON != "" {
			revs, err := parseReviews(in.ReviewsJSON)
			if err != nil {
				return errResult("invalid reviews_json: " + err.Error())
			}
			opt.Reviews = revs
		}
		rep, err := eval.Run(ctx, s, opt)
		if err != nil {
			return errResult(err.Error())
		}
		limitations := []string{}
		hasJudge := false
		for _, g := range s.Graders {
			if g.Type == "judge" {
				hasJudge = true
				break
			}
		}
		if !hasJudge {
			for _, c := range s.Cases {
				if opt.Split != "all" && c.Split != opt.Split {
					continue
				}
				if opt.Split == "all" && c.Split == "live" {
					continue
				}
				for _, g := range c.Graders {
					if g.Type == "judge" {
						hasJudge = true
						break
					}
				}
				if hasJudge {
					break
				}
			}
		}
		if hasJudge {
			limitations = append(limitations, "judge grader cannot call external LLM endpoints in offline MCP mode; run CLI with --allow-network")
		}
		out := map[string]any{
			"report": rep,
		}
		if len(limitations) > 0 {
			out["offline_limitations"] = limitations
		}
		return jsonResult(out)
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "diagnose_failures",
		Description: "Group failed trials in a report by variant, category, grader, and error_kind to guide targeted prompt/dataset iteration.",
		Annotations: readOnlyAnnotations("Diagnose Failures"),
	}, func(_ context.Context, _ *mcp.CallToolRequest, in ReportInput) (*mcp.CallToolResult, any, error) {
		rep, err := parseReport(in.ReportJSON)
		if err != nil {
			return errResult(err.Error())
		}
		return jsonResult(summarizeFailures(rep))
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "diff_reports",
		Description: "Verify compatibility and integrity of two reports, then list per-case regressions (pass->fail), improvements (fail->pass), and McNemar exact p-value.",
		Annotations: readOnlyAnnotations("Diff Reports"),
	}, func(_ context.Context, _ *mcp.CallToolRequest, in DiffInput) (*mcp.CallToolResult, any, error) {
		base, err := parseReport(in.BaselineReportJSON)
		if err != nil {
			return errResult("invalid baseline_report_json: " + err.Error())
		}
		cand, err := parseReport(in.CandidateReportJSON)
		if err != nil {
			return errResult("invalid candidate_report_json: " + err.Error())
		}
		if err := eval.VerifyBaselineIntegrity(base, nil, false); err != nil {
			return errResult("baseline integrity check failed: " + err.Error())
		}
		if err := eval.VerifyBaselineIntegrity(cand, nil, false); err != nil {
			return errResult("candidate integrity check failed: " + err.Error())
		}
		if base.Split != cand.Split || base.DatasetHash != cand.DatasetHash || base.GradingHash != cand.GradingHash || base.PolicyHash != cand.PolicyHash {
			return errResult("reports are incompatible: split, dataset_hash, grading_hash, or policy_hash differ")
		}
		return jsonResult(map[string]any{
			"baseline_suite":  base.Suite,
			"candidate_suite": cand.Suite,
			"split":           cand.Split,
			"dataset_hash":    cand.DatasetHash,
			"policy_hash":     cand.PolicyHash,
			"diffs":           eval.ComputeVariantDiffs(base, cand),
		})
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "calibrate_judge",
		Description: "Measure judge-vs-human agreement, confusion matrix (TP/FP/TN/FN), false-positive rate, false-negative rate, and Cohen's kappa.",
		Annotations: readOnlyAnnotations("Calibrate Judge"),
	}, func(_ context.Context, _ *mcp.CallToolRequest, in CalibrateInput) (*mcp.CallToolResult, any, error) {
		rep, err := parseReport(in.ReportJSON)
		if err != nil {
			return errResult("invalid report_json: " + err.Error())
		}
		revs, err := parseReviews(in.ReviewsJSON)
		if err != nil {
			return errResult("invalid reviews_json: " + err.Error())
		}
		cal, err := eval.Calibrate(rep, in.JudgeID, revs)
		if err != nil {
			return errResult(err.Error())
		}
		return jsonResult(cal)
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "production_handoff",
		Description: "Generate exact CLI commands (baseline signing + release gate) matching the validated suite's real variant IDs, endpoints, credential bindings, and human-approval checklist. Never deploys or spends money.",
		Annotations: readOnlyAnnotations("Production Handoff"),
	}, func(_ context.Context, _ *mcp.CallToolRequest, in HandoffInput) (*mcp.CallToolResult, any, error) {
		s, err := parseSuite(in.SuiteJSON)
		if err != nil {
			return errResult(err.Error())
		}
		handoff, err := buildProductionHandoff(s, in.TargetVariant)
		if err != nil {
			return errResult(err.Error())
		}
		return jsonResult(handoff)
	})

	server.AddPrompt(&mcp.Prompt{
		Name:        "design_business_eval",
		Description: "Guide an operator from a business process description to a validated, human-reviewed EvalCircuit v1 suite.",
		Arguments: []*mcp.PromptArgument{
			{Name: "process", Description: "Business process to evaluate", Required: true},
		},
	}, func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		proc := req.Params.Arguments["process"]
		return &mcp.GetPromptResult{
			Description: "Structured EvalCircuit evaluation design prompt",
			Messages: []*mcp.PromptMessage{
				{
					Role: "user",
					Content: &mcp.TextContent{
						Text: fmt.Sprintf(
							"Design an EvalCircuit v1 evaluation suite for the business process: %q. "+
								"Start by calling eval_blueprint. Ask the human owner for measurable success criteria, critical failure modes, "+
								"and representative de-identified examples split strictly into dev and holdout. "+
								"Validate with validate_suite and check_dataset_quality, then generate exact CLI commands via production_handoff. "+
								"Do NOT invent labeled outputs, do NOT approve your own evaluation, and do NOT claim live API results.",
							proc,
						),
					},
				},
			},
		}, nil
	})

	server.AddResource(&mcp.Resource{
		URI:         "evalcircuit://schema/suite-v1",
		Name:        "suite-v1-template",
		Description: "Minimal valid EvalCircuit v1 JSON suite example template",
		MIMEType:    "application/json",
	}, func(_ context.Context, _ *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		b, _ := json.MarshalIndent(starterBlueprintSuite(), "", "  ")
		return &mcp.ReadResourceResult{
			Contents: []*mcp.ResourceContents{{
				URI:      "evalcircuit://schema/suite-v1",
				MIMEType: "application/json",
				Text:     string(b),
			}},
		}, nil
	})

	return server
}

func Serve(ctx context.Context) error {
	return BuildServer().Run(ctx, &mcp.StdioTransport{})
}

func starterBlueprintSuite() map[string]any {
	return map[string]any{
		"version":           1,
		"name":              "my-business-process",
		"objective":         "Define measurable quality goal and business impact of errors",
		"accuracy_floor":    90,
		"max_regression_pp": 0,
		"max_p95_ms":        1500,
		"repeats":           1,
		"workers":           4,
		"timeout_seconds":   30,
		"variants": []map[string]any{
			{"id": "baseline", "provider": "replay", "prompt": "Initial prompt"},
			{"id": "candidate", "provider": "replay", "prompt": "Improved prompt"},
		},
		"graders": []map[string]any{
			{"id": "correctness", "type": "exact"},
		},
		"cases": []map[string]any{
			{
				"id":       "dev-001",
				"split":    "dev",
				"category": "ordinary",
				"critical": false,
				"input":    "sample dev input",
				"expected": "expected output",
				"replay": map[string]any{
					"baseline":  map[string]any{"output": "expected output"},
					"candidate": map[string]any{"output": "expected output"},
				},
			},
			{
				"id":       "holdout-001",
				"split":    "holdout",
				"category": "edge",
				"critical": true,
				"input":    "sample holdout edge input",
				"expected": "expected edge output",
				"replay": map[string]any{
					"baseline":  map[string]any{"output": "wrong output"},
					"candidate": map[string]any{"output": "expected edge output"},
				},
			},
		},
	}
}

func summarizeFailures(rep eval.Report) map[string]any {
	byVariant := map[string]int{}
	byGrader := map[string]int{}
	byCategory := map[string]int{}
	byErrorKind := map[string]int{}
	criticalCases := map[string]bool{}
	totalFailed := 0
	for _, t := range rep.Trials {
		if t.Passed {
			continue
		}
		totalFailed++
		byVariant[t.Variant]++
		byCategory[t.Category]++
		if t.Critical {
			criticalCases[t.Variant+"/"+t.Case] = true
		}
		if t.ErrorKind != eval.ErrorKindNone {
			byErrorKind[string(t.ErrorKind)]++
		}
		for _, g := range t.Grades {
			if g.Verdict != "correct" {
				byGrader[g.ID+":"+g.Verdict]++
			}
		}
	}
	critList := make([]string, 0, len(criticalCases))
	for k := range criticalCases {
		critList = append(critList, k)
	}
	sort.Strings(critList)
	return map[string]any{
		"suite":          rep.Suite,
		"split":          rep.Split,
		"gate_passed":    rep.GatePassed,
		"failure_kind":   rep.FailureKind,
		"total_trials":   len(rep.Trials),
		"failed_trials":  totalFailed,
		"critical_fails": critList,
		"by_variant":     byVariant,
		"by_grader":      byGrader,
		"by_category":    byCategory,
		"by_error_kind":  byErrorKind,
	}
}

func collectVariantNetworkFlags(v eval.Variant, allowHosts map[string]bool, bindKeys map[string]string, allowOfficialAnth *bool) {
	switch v.Provider {
	case "anthropic":
		if v.Endpoint == "" {
			*allowOfficialAnth = true
			ref := v.KeyEnv
			if ref == "" {
				ref = "ANTHROPIC_API_KEY"
			}
			bindKeys[ref+"@api.anthropic.com"] = "ANTHROPIC_API_KEY"
		} else if u, err := url.Parse(v.Endpoint); err == nil && u.Host != "" {
			allowHosts[u.Host] = true
			ref := v.KeyEnv
			if ref == "" {
				ref = "ANTHROPIC_API_KEY"
			}
			bindKeys[ref+"@"+strings.ToLower(u.Host)] = "ANTHROPIC_API_KEY"
		}
	case "openai":
		if v.Endpoint == "" {
			allowHosts["api.openai.com"] = true
			ref := v.KeyEnv
			if ref == "" {
				ref = "OPENAI_API_KEY"
			}
			bindKeys[ref+"@api.openai.com"] = "OPENAI_API_KEY"
		} else if u, err := url.Parse(v.Endpoint); err == nil && u.Host != "" {
			allowHosts[u.Host] = true
			if v.KeyEnv != "" {
				bindKeys[v.KeyEnv+"@"+strings.ToLower(u.Host)] = "<ENV_VAR_NAME>"
			}
		}
	case "http":
		if u, err := url.Parse(v.Endpoint); err == nil && u.Host != "" {
			allowHosts[u.Host] = true
			if v.KeyEnv != "" {
				bindKeys[v.KeyEnv+"@"+strings.ToLower(u.Host)] = "<ENV_VAR_NAME>"
			}
		}
	}
}

func buildProductionHandoff(s eval.Suite, targetVariant string) (map[string]any, error) {
	chosen := s.Variants[len(s.Variants)-1]
	if targetVariant != "" {
		found := false
		for _, v := range s.Variants {
			if v.ID == targetVariant {
				chosen = v
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("target_variant %q not found in suite", targetVariant)
		}
	}

	hasHuman := false
	hasJudge := false
	for _, g := range s.Graders {
		if g.Type == "human" {
			hasHuman = true
		}
		if g.Type == "judge" {
			hasJudge = true
		}
	}
	for _, c := range s.Cases {
		for _, g := range c.Graders {
			if g.Type == "human" {
				hasHuman = true
			}
			if g.Type == "judge" {
				hasJudge = true
			}
		}
	}

	allowHosts := map[string]bool{}
	bindKeys := map[string]string{}
	allowOfficialAnth := false
	collectVariantNetworkFlags(chosen, allowHosts, bindKeys, &allowOfficialAnth)
	if hasJudge && s.Judge != nil {
		collectVariantNetworkFlags(*s.Judge, allowHosts, bindKeys, &allowOfficialAnth)
	}

	extraFlags := []string{}
	if allowOfficialAnth {
		extraFlags = append(extraFlags, "--allow-official-anthropic")
	}
	hosts := make([]string, 0, len(allowHosts))
	for h := range allowHosts {
		hosts = append(hosts, h)
	}
	sort.Strings(hosts)
	for _, h := range hosts {
		extraFlags = append(extraFlags, "--allow-host "+h)
	}
	bKeys := make([]string, 0, len(bindKeys))
	for k := range bindKeys {
		bKeys = append(bKeys, k)
	}
	sort.Strings(bKeys)
	for _, k := range bKeys {
		extraFlags = append(extraFlags, fmt.Sprintf("--bind-key %s=%s", k, bindKeys[k]))
	}
	if hasHuman {
		extraFlags = append(extraFlags, "--reviews reviews.json")
	}
	flagTail := ""
	if len(extraFlags) > 0 {
		flagTail = " " + strings.Join(extraFlags, " ")
	}

	baselineCmd := fmt.Sprintf(
		"evalcircuit run --config suite.json --split holdout --variant %s --allow-network --max-budget-usd <LIMIT> --sign-key-env <SIGN_KEY_ENV>%s --out approved.json",
		chosen.ID,
		flagTail,
	)
	gateCmd := fmt.Sprintf(
		"evalcircuit run --config suite.json --split holdout --variant %s --baseline approved.json --require-real --allow-network --max-budget-usd <LIMIT> --baseline-key-env <SIGN_KEY_ENV> --require-signed-baseline%s --out report.json",
		chosen.ID,
		flagTail,
	)
	variantIDs := make([]string, 0, len(s.Variants))
	for _, v := range s.Variants {
		variantIDs = append(variantIDs, v.ID)
	}
	q := eval.CheckDatasetQuality(s)
	required := []string{
		"Human process owner must review and approve expected answers and thresholds before running baseline_command to create signed approved.json.",
		"Replace replay variants with real staging/read-only providers before running --require-real.",
		"Keep --allow-network, host-scoped --bind-key credentials, and HMAC signing keys strictly in protected CI environments (never inside suite.json or MCP).",
		"Configure branch protection so exit code 1 (operational/security) or 2 (quality gate) blocks merges.",
	}
	return map[string]any{
		"suite":            s.Name,
		"variants":         variantIDs,
		"target_variant":   chosen.ID,
		"baseline_command": baselineCmd,
		"command":          gateCmd,
		"exit_codes":       map[string]string{"0": "pass", "1": "configuration, security, integrity, budget, cancelled, or provider error", "2": "quality gate blocked"},
		"dataset_quality":  q,
		"required":         required,
	}, nil
}
