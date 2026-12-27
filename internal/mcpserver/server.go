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
	SuiteJSON string `json:"suite_json,omitempty" jsonschema:"Version 1 suite configuration as JSON; no secrets or unredacted production data"`
	SuiteFile string `json:"suite_file,omitempty" jsonschema:"File holding the suite, in the server folder. Use it instead of suite_json when the server has --dir"`
}

type GuideInput struct {
	DraftJSON string `json:"draft_json,omitempty" jsonschema:"The suite as it is now, even incomplete or wrong. Leave it out to start"`
	DraftFile string `json:"draft_file,omitempty" jsonschema:"File holding the draft, in the server folder. Use it instead of draft_json when the server has --dir"`
}

type GraderInput struct {
	Type string `json:"type,omitempty" jsonschema:"One check to explain, such as field. Leave it out for all of them"`
}

type RunInput struct {
	SuiteJSON     string `json:"suite_json,omitempty" jsonschema:"Version 1 suite with recorded outputs; use replay variants only"`
	SuiteFile     string `json:"suite_file,omitempty" jsonschema:"File holding the suite, in the server folder. Use it instead of suite_json for large suites"`
	Split         string `json:"split,omitempty" jsonschema:"Optional split (dev, holdout, all, or live); defaults to holdout"`
	Variant       string `json:"variant,omitempty" jsonschema:"Optional single variant ID to evaluate"`
	BaselineJSON  string `json:"baseline_json,omitempty" jsonschema:"Optional previous report JSON on an equivalent suite"`
	BaselineFile  string `json:"baseline_file,omitempty" jsonschema:"File holding the previous report, in the server folder"`
	ReviewsJSON   string `json:"reviews_json,omitempty" jsonschema:"Optional human review map JSON bound to output hashes"`
	ReviewsFile   string `json:"reviews_file,omitempty" jsonschema:"File holding the human reviews, in the server folder"`
	SaveReportAs  string `json:"save_report_as,omitempty" jsonschema:"New file for the full report, in the server folder. The reply then holds only the summary"`
	IncludeReport bool   `json:"include_report,omitempty" jsonschema:"Return the full report even above 200 trials"`
}

type LiveInput struct {
	SuiteJSON       string  `json:"suite_json,omitempty" jsonschema:"Version 1 suite as JSON"`
	SuiteFile       string  `json:"suite_file,omitempty" jsonschema:"File holding the suite, in the server folder"`
	Split           string  `json:"split,omitempty" jsonschema:"Optional split (dev, holdout or all); defaults to holdout"`
	Variant         string  `json:"variant,omitempty" jsonschema:"Optional single variant ID to evaluate"`
	BaselineFile    string  `json:"baseline_file,omitempty" jsonschema:"File holding the previous report, in the server folder"`
	SaveReportAs    string  `json:"save_report_as,omitempty" jsonschema:"New file for the full report, in the server folder"`
	IncludeOutputs  bool    `json:"include_outputs,omitempty" jsonschema:"Keep the answers of the model in the report, to explain the mistakes"`
	ApprovedCostUSD float64 `json:"approved_cost_usd,omitempty" jsonschema:"The highest cost the user agreed to. Leave it out to get the estimate without spending"`
}

type SaveInput struct {
	File      string `json:"file" jsonschema:"File name in the server folder, such as suite.json"`
	SuiteJSON string `json:"suite_json" jsonschema:"The suite, complete or still a draft"`
	Replace   bool   `json:"replace,omitempty" jsonschema:"Replace the suite already in this file"`
}

type ReportInput struct {
	ReportJSON string `json:"report_json,omitempty" jsonschema:"EvalCircuit report JSON produced by run or run_replay"`
	ReportFile string `json:"report_file,omitempty" jsonschema:"File holding the report, in the server folder"`
}

type DiffInput struct {
	BaselineReportJSON  string `json:"baseline_report_json,omitempty" jsonschema:"Baseline EvalCircuit report JSON"`
	BaselineReportFile  string `json:"baseline_report_file,omitempty" jsonschema:"File holding the baseline report, in the server folder"`
	CandidateReportJSON string `json:"candidate_report_json,omitempty" jsonschema:"Candidate EvalCircuit report JSON"`
	CandidateReportFile string `json:"candidate_report_file,omitempty" jsonschema:"File holding the candidate report, in the server folder"`
}

type CalibrateInput struct {
	ReportJSON  string `json:"report_json,omitempty" jsonschema:"EvalCircuit report JSON containing judge verdicts"`
	ReportFile  string `json:"report_file,omitempty" jsonschema:"File holding the report, in the server folder"`
	JudgeID     string `json:"judge_id" jsonschema:"ID of the judge grader to calibrate"`
	ReviewsJSON string `json:"reviews_json,omitempty" jsonschema:"Human review labels JSON bound to output hashes"`
	ReviewsFile string `json:"reviews_file,omitempty" jsonschema:"File holding the human reviews, in the server folder"`
}

type HandoffInput struct {
	SuiteJSON     string `json:"suite_json,omitempty" jsonschema:"Version 1 suite configuration as JSON; no secrets or unredacted production data"`
	SuiteFile     string `json:"suite_file,omitempty" jsonschema:"File holding the suite, in the server folder"`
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

func parseSuite(text string) (eval.Suite, error) {
	var suite eval.Suite
	if err := eval.Decode(strings.NewReader(text), &suite); err != nil {
		return suite, err
	}
	return suite, eval.Valid(suite)
}

func (f *folder) suite(inline, file string) (eval.Suite, error) {
	text, err := f.required("suite", inline, file)
	if err != nil {
		return eval.Suite{}, err
	}
	return parseSuite(text)
}

func (f *folder) report(name, inline, file string) (eval.Report, error) {
	var rep eval.Report
	text, err := f.required(name, inline, file)
	if err != nil {
		return rep, err
	}
	if err := eval.Decode(strings.NewReader(text), &rep); err != nil {
		return rep, fmt.Errorf("invalid %s_json: %w", name, err)
	}
	return rep, nil
}

func (f *folder) reviews(inline, file string) (map[string]eval.Review, error) {
	text, err := f.required("reviews", inline, file)
	if err != nil {
		return nil, err
	}
	var revs map[string]eval.Review
	if err := eval.Decode(strings.NewReader(text), &revs); err != nil {
		return nil, fmt.Errorf("invalid reviews_json: %w", err)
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

func writeAnnotations(title string, openWorld bool) *mcp.ToolAnnotations {
	destructive := false
	return &mcp.ToolAnnotations{Title: title, DestructiveHint: &destructive, OpenWorldHint: &openWorld}
}

// Config is what the person who starts the server allows. The zero value gives
// an offline server that reads and writes no file.
type Config struct {
	Dir  string      // The only folder where files are read and written. Empty means none.
	Live *LiveConfig // Calls to real models. Nil means none.
}

// BuildServer constructs the EvalCircuit MCP server. The assistant can never
// widen Config, read credentials, sign a report or approve a release.
func BuildServer(cfg Config) (*mcp.Server, error) {
	dir, err := openFolder(cfg.Dir)
	if err != nil {
		return nil, err
	}
	server := mcp.NewServer(
		&mcp.Implementation{Name: "evalcircuit", Version: eval.Version},
		&mcp.ServerOptions{Instructions: serverInstructions},
	)
	addSetupTools(server, dir)
	if dir != nil {
		addFileTools(server, dir)
	}
	if cfg.Live != nil {
		if err := cfg.Live.check(); err != nil {
			return nil, err
		}
		addLiveTool(server, dir, &liveRunner{cfg: *cfg.Live})
	}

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
				"By default MCP is offline and touches no file. The user can allow one folder and some models when starting the server. It never reads credentials, signs or approves.",
				"Operators must approve expected answers, run paid CLI commands explicitly, and sign approved baselines.",
			},
		})
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "validate_suite",
		Description: "Validate a v1 suite JSON against the shared Go engine and include a dataset quality summary. No network calls.",
		Annotations: readOnlyAnnotations("Validate Suite"),
	}, func(_ context.Context, _ *mcp.CallToolRequest, in SuiteInput) (*mcp.CallToolResult, any, error) {
		text, err := dir.required("suite", in.SuiteJSON, in.SuiteFile)
		if err != nil {
			return errResult(err.Error())
		}
		s, err := parseSuite(text)
		if err != nil {
			out := map[string]any{"valid": false, "error": err.Error()}
			if st, guideErr := setupGuide(text); guideErr == nil {
				out["problems"] = st.Problems
			}
			return jsonResult(out)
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
		s, err := dir.suite(in.SuiteJSON, in.SuiteFile)
		if err != nil {
			return errResult(err.Error())
		}
		return jsonResult(eval.CheckDatasetQuality(s))
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "run_replay",
		Description: "Evaluate recorded replay outputs offline with optional baseline and human review labels. Returns a short summary with who passes, how far to trust it and what failed. Never invents outputs or makes network calls.",
		Annotations: replayAnnotations(dir),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in RunInput) (*mcp.CallToolResult, any, error) {
		s, err := dir.suite(in.SuiteJSON, in.SuiteFile)
		if err != nil {
			return errResult(err.Error())
		}
		for _, v := range s.Variants {
			if v.Provider != "replay" {
				return errResult("MCP is offline only; replay variants required (use CLI --allow-network for live providers)")
			}
		}
		if in.SuiteFile == "" && len(s.Cases)*len(s.Variants)*s.Repeats > 1000 {
			return errResult("maximum 1000 trials with suite_json; save the suite in a file and use suite_file")
		}
		if in.SaveReportAs != "" {
			if err := dir.checkNew(in.SaveReportAs); err != nil {
				return errResult(err.Error())
			}
		}
		opt := eval.Options{
			Split:   in.Split,
			Variant: in.Variant,
		}
		if opt.Split == "" {
			opt.Split = "holdout"
		}
		if in.BaselineJSON != "" || in.BaselineFile != "" {
			base, err := dir.report("baseline", in.BaselineJSON, in.BaselineFile)
			if err != nil {
				return errResult(err.Error())
			}
			opt.Baseline = &base
		}
		if in.ReviewsJSON != "" || in.ReviewsFile != "" {
			opt.Reviews, err = dir.reviews(in.ReviewsJSON, in.ReviewsFile)
			if err != nil {
				return errResult(err.Error())
			}
		}
		rep, err := eval.Run(ctx, s, opt)
		if err != nil {
			return errResult(err.Error())
		}
		limitations := []string{}
		if usesJudge(s, opt.Split) {
			limitations = append(limitations, "judge grader cannot call external LLM endpoints in offline MCP mode; run CLI with --allow-network")
		}
		out, err := reportResult(dir, rep, in.SaveReportAs, in.IncludeReport)
		if err != nil {
			return errResult(err.Error())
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
		rep, err := dir.report("report", in.ReportJSON, in.ReportFile)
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
		base, err := dir.report("baseline_report", in.BaselineReportJSON, in.BaselineReportFile)
		if err != nil {
			return errResult(err.Error())
		}
		cand, err := dir.report("candidate_report", in.CandidateReportJSON, in.CandidateReportFile)
		if err != nil {
			return errResult(err.Error())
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
		rep, err := dir.report("report", in.ReportJSON, in.ReportFile)
		if err != nil {
			return errResult(err.Error())
		}
		revs, err := dir.reviews(in.ReviewsJSON, in.ReviewsFile)
		if err != nil {
			return errResult(err.Error())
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
		s, err := dir.suite(in.SuiteJSON, in.SuiteFile)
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
							"Help me set up an EvalCircuit test for this process: %q. "+
								"Call setup_guide and ask me one question at a time, in my language and in plain words. "+
								"Use explain_graders to choose the checks. When the draft is ready, show me the cases with their right answers and wait for me to confirm them. "+
								"Then run it and explain the result. "+
								"Do NOT invent cases, right answers or recorded answers, do NOT approve a report for me, and do NOT claim results that were not run.",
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

	return server, nil
}

func Serve(ctx context.Context, cfg Config) error {
	server, err := BuildServer(cfg)
	if err != nil {
		return err
	}
	return server.Run(ctx, &mcp.StdioTransport{})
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
