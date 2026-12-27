package main

import (
	"encoding/json"
	"evalcircuit/internal/eval"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

// orders writes the example with the answers of candidate changed, and returns its path.
func orders(t *testing.T, dir, name string, change func(answers map[string]map[string]any)) string {
	t.Helper()
	b, err := os.ReadFile("../../examples/orders.json")
	if err != nil {
		t.Fatal(err)
	}
	var s map[string]any
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	s["accuracy_floor"] = 50
	answers := map[string]map[string]any{}
	for _, c := range s["cases"].([]any) {
		c := c.(map[string]any)
		c["critical"] = false
		answers[c["id"].(string)] = c["replay"].(map[string]any)["candidate"].(map[string]any)["output"].(map[string]any)
	}
	change(answers)
	b, _ = json.Marshal(s)
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

// One case fixed and one broken: the score is the same, and nobody would notice.
func TestARegressionHiddenByAFixBlocks(t *testing.T) {
	dir := t.TempDir()
	before := orders(t, dir, "before.json", func(a map[string]map[string]any) { a["004"]["quantity"] = 50 })
	after := orders(t, dir, "after.json", func(a map[string]map[string]any) { a["006"]["quantity"] = 9 })
	approved := filepath.Join(dir, "approved.json")
	summary := filepath.Join(dir, "summary.md")
	if code := execute([]string{"run", "--config", before, "--variant", "candidate", "--out", approved}); code != 0 {
		t.Fatalf("before: %d", code)
	}
	args := []string{"run", "--config", after, "--variant", "candidate", "--baseline", approved, "--out", filepath.Join(dir, "r.json"), "--summary", summary}
	if code := execute(args); code != 0 {
		t.Fatalf("the same score passes without the flag: %d", code)
	}
	if code := execute(append(args, "--fail-on-regression")); code != 2 {
		t.Fatalf("a case got worse: %d, want 2", code)
	}
	b, _ := os.ReadFile(summary)
	for _, want := range []string{"EvalCircuit: blocked", "`006`", "A case that was right is now wrong.", "Cases that got better: 1"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("the summary lacks %q:\n%s", want, b)
		}
	}
	if strings.Contains(string(b), "Non è un ordine") {
		t.Error("the summary shows a question, which can hold personal data")
	}
}

func TestTheSummarySaysWhyThereIsNoResult(t *testing.T) {
	dir := t.TempDir()
	one := orders(t, dir, "one.json", func(map[string]map[string]any) {})
	approved, summary := filepath.Join(dir, "approved.json"), filepath.Join(dir, "s.md")
	execute([]string{"run", "--config", one, "--variant", "candidate", "--out", approved})
	b, _ := os.ReadFile(one)
	if err := os.WriteFile(one, []byte(strings.Replace(string(b), "SKU K-2", "SKU K-3", 1)), 0600); err != nil {
		t.Fatal(err)
	}
	code := execute([]string{"run", "--config", one, "--variant", "candidate", "--baseline", approved, "--out", filepath.Join(dir, "r.json"), "--summary", summary, "--summary-lang", "it"})
	b, _ = os.ReadFile(summary)
	if code != 1 || !strings.Contains(string(b), "Il test è cambiato rispetto al report approvato") {
		t.Fatalf("%d\n%s", code, b)
	}
}

// Names in a pull request can come from anyone.
func TestTheSummaryIsOnlyText(t *testing.T) {
	bad := "x`\n@everyone [a](http://b) | <img src=x>"
	out := eval.Summary(eval.Report{Suite: bad, Stats: []eval.Stats{{Variant: bad, Reasons: []string{bad}}}, Trials: []eval.Trial{{Variant: bad, Case: bad, Grades: []eval.Verdict{{ID: bad}}}}}, "en")
	for _, line := range strings.Split(out, "\n") {
		if outside := regexp.MustCompile("`[^`]*`").ReplaceAllString(line, ""); strings.ContainsAny(outside, "@[<`") {
			t.Errorf("not inside code: %q", line)
		}
	}
	if strings.Contains(out, "\n@") {
		t.Error("a name started a line of its own")
	}
}

// Every place that names a version must name the same one.
func TestVersionsAgree(t *testing.T) {
	for file, want := range map[string]string{
		"../../ui/package.json": `"version": "` + eval.Version + `"`,
		"../../action.yml":      "default: v" + eval.Version,
		"../../README.md":       "Version " + eval.Version,
		"../../docs/ci.md":      "EvalCircuit@v" + eval.Version,
	} {
		if b, err := os.ReadFile(file); err != nil || !strings.Contains(string(b), want) {
			t.Errorf("%s does not say %s (%v)", file, want, err)
		}
	}
}

// The scripts of the action, with a GitHub that only writes down what it is asked.
func TestTheActionScripts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a POSIX shell")
	}
	dir := t.TempDir()
	write := func(name, text string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(text), 0700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	program := write("evalcircuit", "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$DIR/args\"\nwhile [ $# -gt 0 ]; do [ \"$1\" = --summary ] && echo '### result' > \"$2\"; shift; done\nexit 2\n")
	write("gh", "#!/bin/sh\necho \"$@\" >> \"$DIR/gh\"\ncase \"$*\" in *--paginate*) cat \"$DIR/id\" 2>/dev/null;; esac\nexit 0\n")
	run := func(script string, env ...string) string {
		t.Helper()
		cmd := exec.Command("bash", "../../ci/"+script)
		cmd.Env = append(os.Environ(), append([]string{
			"DIR=" + dir, "PATH=" + dir + ":" + os.Getenv("PATH"), "RUNNER_TEMP=" + dir,
			"GITHUB_OUTPUT=" + dir + "/out", "GITHUB_STEP_SUMMARY=" + dir + "/step", "GITHUB_REPOSITORY=o/r",
		}, env...)...)
		b, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", script, err, b)
		}
		return string(b)
	}
	read := func(name string) string { b, _ := os.ReadFile(filepath.Join(dir, name)); return string(b) }

	run("run.sh", "EC_PROGRAM="+program, "EC_CONFIG=a b.json", "EC_BASELINE=approved.json", "EC_VARIANT=$(touch "+dir+"/pwned)", "EC_SPLIT=holdout",
		"EC_FAIL_ON_REGRESSION=true", "EC_ARGS=--allow-network\n--bind-key=K@h=E; touch "+dir+"/pwned\n", "EC_LANGUAGE=it", "EC_REPORT=r.json")
	for _, want := range []string{"\na b.json\n", "\n--fail-on-regression\n", "\n--bind-key=K@h=E; touch "} {
		if !strings.Contains(read("args"), want) {
			t.Errorf("args lack %q:\n%s", want, read("args"))
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "pwned")); err == nil {
		t.Error("an input ran as a command")
	}
	if out := read("out"); !strings.Contains(out, "code=2\nresult=blocked\n") || !strings.Contains(read("step"), "### result") {
		t.Errorf("outputs:\n%s", out)
	}

	summary := write("summary.md", "### result\n")
	run("comment.sh", "EC_SUMMARY="+summary, "EC_CONFIG=suite.json", "EC_PULL_REQUEST=7")
	if !strings.Contains(read("gh"), "--method POST repos/o/r/issues/7/comments") {
		t.Errorf("no new comment:\n%s", read("gh"))
	}
	write("id", "42\n")
	run("comment.sh", "EC_SUMMARY="+summary, "EC_CONFIG=suite.json", "EC_PULL_REQUEST=7")
	if !strings.Contains(read("gh"), "--method PATCH repos/o/r/issues/comments/42") {
		t.Errorf("the old comment was not updated:\n%s", read("gh"))
	}
}
