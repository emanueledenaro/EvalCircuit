package mcpserver

import (
	"context"
	"evalcircuit/internal/eval"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// addSetupTools registers the tools that help a person build a test.
func addSetupTools(server *mcp.Server, dir *folder) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "setup_guide",
		Description: "Start here to set up a test. Takes the draft at any stage, even empty or wrong, and returns the one question to ask the user next, every problem with its fix, and the right answers to confirm when it is ready.",
		Annotations: readOnlyAnnotations("Setup Guide"),
	}, func(_ context.Context, _ *mcp.CallToolRequest, in GuideInput) (*mcp.CallToolResult, any, error) {
		draft, err := dir.text("draft", in.DraftJSON, in.DraftFile)
		if err != nil {
			return errResult(err.Error())
		}
		status, err := setupGuide(draft)
		if err != nil {
			return errResult(err.Error())
		}
		return jsonResult(status)
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "explain_graders",
		Description: "Explain the checks that decide if an answer is right: what each one looks at, when to use it, its fields, its limits, and a tested example of a good and a bad answer.",
		Annotations: readOnlyAnnotations("Explain Checks"),
	}, func(_ context.Context, _ *mcp.CallToolRequest, in GraderInput) (*mcp.CallToolResult, any, error) {
		out, err := explainGraders(in.Type)
		if err != nil {
			return errResult(err.Error())
		}
		return jsonResult(out)
	})
}

// addFileTools registers the tools that need the folder chosen by the user.
func addFileTools(server *mcp.Server, dir *folder) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "list_files",
		Description: "List the .json files in the server folder and say which are suites, reports or human reviews.",
		Annotations: readOnlyAnnotations("List Files"),
	}, func(_ context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		files, more, err := dir.list()
		if err != nil {
			return errResult(err.Error())
		}
		return jsonResult(map[string]any{"files": files, "more": more})
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "save_suite",
		Description: "Save the suite in the server folder, complete or still a draft, and say what is missing. The user can open the file in the EvalCircuit interface. Replaces a file only if it already holds a suite and replace is true.",
		Annotations: writeAnnotations("Save Suite", false),
	}, func(_ context.Context, _ *mcp.CallToolRequest, in SaveInput) (*mcp.CallToolResult, any, error) {
		text, err := dir.required("suite", in.SuiteJSON, "")
		if err != nil {
			return errResult(err.Error())
		}
		status, err := setupGuide(text)
		if err != nil {
			return errResult(err.Error())
		}
		if kindOf([]byte(text)) != "suite" {
			return errResult("this is not a suite: it has no name, checks or cases")
		}
		write := dir.create
		if in.Replace {
			write = dir.replaceSuite
		}
		saved, err := write(in.File, []byte(text))
		if err != nil {
			return errResult(err.Error())
		}
		return jsonResult(map[string]any{"saved": saved, "setup": status})
	})
}

func addLiveTool(server *mcp.Server, dir *folder, live *liveRunner) {
	mcp.AddTool(server, &mcp.Tool{
		Name: "run_live",
		Description: fmt.Sprintf(
			"Run the test on real models. It costs money. Allowed models: %s. Budget: $%g for as long as this server runs. "+
				"Without approved_cost_usd it spends nothing and returns the highest cost, to show to the user.",
			live.modelNames(), live.cfg.BudgetUSD),
		Annotations: writeAnnotations("Run On Real Models", true),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in LiveInput) (*mcp.CallToolResult, any, error) {
		s, err := dir.suite(in.SuiteJSON, in.SuiteFile)
		if err != nil {
			return errResult(err.Error())
		}
		if in.SaveReportAs != "" {
			if err := dir.checkNew(in.SaveReportAs); err != nil {
				return errResult(err.Error())
			}
		}
		opt := eval.Options{Split: in.Split, Variant: in.Variant, IncludeData: in.IncludeOutputs}
		if opt.Split == "" {
			opt.Split = "holdout"
		}
		if in.BaselineFile != "" {
			base, err := dir.report("baseline", "", in.BaselineFile)
			if err != nil {
				return errResult(err.Error())
			}
			opt.Baseline = &base
		}
		rep, estimate, err := live.run(ctx, s, opt, in.ApprovedCostUSD)
		if err != nil {
			return errResult(err.Error())
		}
		if estimate != nil {
			return jsonResult(estimate)
		}
		out, err := reportResult(dir, *rep, in.SaveReportAs, in.IncludeOutputs)
		if err != nil {
			return errResult(err.Error())
		}
		out["remaining_budget_usd"] = live.remaining()
		return jsonResult(out)
	})
}

func replayAnnotations(dir *folder) *mcp.ToolAnnotations {
	if dir == nil {
		return readOnlyAnnotations("Run Offline Replay")
	}
	return writeAnnotations("Run Offline Replay", false)
}

// reportResult returns the summary, plus the full report when it is small, asked
// for, or saved in a file.
func reportResult(dir *folder, rep eval.Report, saveAs string, include bool) (map[string]any, error) {
	out := map[string]any{"summary": summarize(rep)}
	switch {
	case saveAs != "":
		b, err := indented(rep)
		if err != nil {
			return nil, err
		}
		saved, err := dir.create(saveAs, b)
		if err != nil {
			// The run is done and may have been paid for: hand over the report anyway.
			out["report"], out["save_error"] = rep, err.Error()
			return out, nil
		}
		out["report_file"] = saved
	case include || len(rep.Trials) <= maxInlineTrials:
		out["report"] = rep
	default:
		out["report_left_out"] = fmt.Sprintf("The report has %d trials. Use save_report_as to keep it in a file, or include_report to get it here.", len(rep.Trials))
	}
	return out, nil
}
