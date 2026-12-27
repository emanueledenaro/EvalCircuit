//go:build e2e

package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func writeJSONFixture(t *testing.T, dir, name string, v any) string {
	t.Helper()
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatalf("marshal %s: %v", name, err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, b, 0600); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return p
}

func TestE2E_CriticalRegressionBlockedOnHigherAggregateAccuracy(t *testing.T) {
	dir := t.TempDir()
	cases := make([]map[string]any, 0, 10)
	for i := 0; i < 10; i++ {
		out := "ok"
		if i >= 7 {
			out = "bad"
		}
		cases = append(cases, map[string]any{
			"id":       fmt.Sprintf("c%02d", i),
			"split":    "holdout",
			"category": "core",
			"critical": i == 0,
			"input":    fmt.Sprintf("prompt-%d", i),
			"expected": "ok",
			"replay":   map[string]any{"candidate": map[string]any{"output": out}},
		})
	}
	suite := map[string]any{
		"version":           1,
		"name":              "critical-gate-e2e",
		"objective":         "block critical regressions even when aggregate accuracy rises",
		"accuracy_floor":    60,
		"max_regression_pp": 0,
		"repeats":           1,
		"workers":           2,
		"timeout_seconds":   10,
		"variants":          []map[string]any{{"id": "candidate", "provider": "replay"}},
		"graders":           []map[string]any{{"id": "exact", "type": "exact"}},
		"cases":             cases,
	}

	baseSuitePath := writeJSONFixture(t, dir, "base_suite.json", suite)
	baseReportPath := filepath.Join(dir, "baseline.json")
	signEnv := map[string]string{"EC_SIGN_KEY": "e2e-signing-secret-key-32-bytes!"}

	rBase := RunCLI(t, CLIOptions{Env: signEnv}, "run",
		"--config", baseSuitePath, "--split", "holdout", "--variant", "candidate",
		"--sign-key-env", "EC_SIGN_KEY", "--out", baseReportPath)
	RequireExitCode(t, rBase, 0)

	// Candidate raises accuracy 70% -> 90%, but breaks critical case c00.
	for i := range cases {
		cases[i]["replay"] = map[string]any{"candidate": map[string]any{"output": "ok"}}
	}
	cases[0]["replay"] = map[string]any{"candidate": map[string]any{"output": "bad"}}
	candSuitePath := writeJSONFixture(t, dir, "cand_suite.json", suite)
	candReportPath := filepath.Join(dir, "cand.json")

	rCand := RunCLI(t, CLIOptions{Env: signEnv}, "run",
		"--config", candSuitePath, "--split", "holdout", "--variant", "candidate",
		"--baseline", baseReportPath, "--baseline-key-env", "EC_SIGN_KEY", "--require-signed-baseline",
		"--out", candReportPath)
	RequireExitCode(t, rCand, 2)

	var rep map[string]any
	raw, err := os.ReadFile(candReportPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &rep); err != nil {
		t.Fatal(err)
	}
	if rep["gate_passed"] != false || rep["failure_kind"] != "quality" {
		t.Fatalf("expected gate_passed=false failure_kind=quality, got %+v", rep)
	}
	stats := rep["stats"].([]any)[0].(map[string]any)
	if stats["accuracy"].(float64) != 90 || stats["critical_failures"].(float64) != 1 {
		t.Fatalf("expected 90%% accuracy with 1 critical failure, got %+v", stats)
	}

	// Stripping policy_hash from baseline must be rejected with exit 1 (integrity error).
	baseRaw, _ := os.ReadFile(baseReportPath)
	var baseObj map[string]any
	_ = json.Unmarshal(baseRaw, &baseObj)
	delete(baseObj, "policy_hash")
	delete(baseObj, "signature")
	tamperedBase := writeJSONFixture(t, dir, "tampered_base.json", baseObj)
	rTamper := RunCLI(t, CLIOptions{}, "run",
		"--config", baseSuitePath, "--split", "holdout", "--variant", "candidate",
		"--baseline", tamperedBase, "--out", filepath.Join(dir, "tamper_out.json"))
	RequireExitCode(t, rTamper, 1)
}

func TestE2E_CredentialIsolationSSRFRedirectAndOpenAIMock(t *testing.T) {
	dir := t.TempDir()
	var gotAuth atomic.Value
	var callCount int32

	oaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&callCount, 1)
		gotAuth.Store(r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{
			"model":"gpt-4o-mini-2026",
			"choices":[{"finish_reason":"stop","message":{"content":"{\"sku\":\"A1\",\"qty\":2.0}"}}],
			"usage":{"prompt_tokens":20,"completion_tokens":10}
		}`)
	}))
	defer oaSrv.Close()

	redirSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data", http.StatusFound)
	}))
	defer redirSrv.Close()

	uOA, _ := url.Parse(oaSrv.URL)
	uRedir, _ := url.Parse(redirSrv.URL)

	suite := map[string]any{
		"version":           1,
		"name":              "openai-e2e",
		"objective":         "verify host-scoped creds, numeric equality, and budget cap",
		"accuracy_floor":    100,
		"max_regression_pp": 0,
		"repeats":           1,
		"workers":           2,
		"timeout_seconds":   10,
		"variants": []map[string]any{{
			"id":                    "oa",
			"provider":              "openai",
			"model":                 "gpt-4o-mini",
			"endpoint":              oaSrv.URL,
			"key_env":               "oa_ref",
			"max_tokens":            128,
			"response_format":       "json",
			"input_usd_per_million": 1.0,
			"output_usd_per_million": 2.0,
		}},
		"graders": []map[string]any{{"id": "exact", "type": "exact"}},
		"cases": []map[string]any{{
			"id":       "c1",
			"split":    "holdout",
			"category": "extract",
			"critical": true,
			"input":    "Order A1 qty 2",
			"expected": map[string]any{"sku": "A1", "qty": 2},
		}},
	}
	suitePath := writeJSONFixture(t, dir, "oa_suite.json", suite)

	// 1) Without --bind-key, secret is NOT sent and CLI exits 1 (security_blocked).
	rBlocked := RunCLI(t, CLIOptions{Env: map[string]string{"CI_SECRET": "top-secret-ci-token"}},
		"run", "--config", suitePath, "--split", "holdout", "--variant", "oa",
		"--allow-network", "--allow-loopback", "--allow-insecure-http-loopback",
		"--allow-host", uOA.Host, "--out", filepath.Join(dir, "blocked.json"))
	RequireExitCode(t, rBlocked, 1)
	if atomic.LoadInt32(&callCount) != 0 {
		t.Fatalf("expected 0 calls when credential unbound, got %d", atomic.LoadInt32(&callCount))
	}

	// 2) With host-scoped --bind-key, OpenAI mock passes with 2.0 == 2, provenance, store, and OTLP export.
	storeDir := filepath.Join(dir, "store")
	otelPath := filepath.Join(dir, "otel.json")
	repPath := filepath.Join(dir, "oa_report.json")
	rPass := RunCLI(t, CLIOptions{Env: map[string]string{"MY_OA_KEY": "sk-e2e-ok"}},
		"run", "--config", suitePath, "--split", "holdout", "--variant", "oa",
		"--allow-network", "--allow-loopback", "--allow-insecure-http-loopback",
		"--allow-host", uOA.Host,
		"--bind-key", fmt.Sprintf("oa_ref@%s=MY_OA_KEY", strings.ToLower(uOA.Host)),
		"--max-budget-usd", "0.10",
		"--store-dir", storeDir, "--otel-out", otelPath,
		"--out", repPath)
	RequireExitCode(t, rPass, 0)
	if gotAuth.Load() != "Bearer sk-e2e-ok" {
		t.Fatalf("unexpected Authorization header: %v", gotAuth.Load())
	}

	// Verify OTLP/JSON proto3 string intValue & redaction.
	otelRaw, err := os.ReadFile(otelPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(otelRaw), `"intValue": "1"`) || strings.Contains(string(otelRaw), "sk-e2e-ok") {
		t.Fatalf("OTLP export invalid or leaked secret:\n%s", string(otelRaw))
	}

	// 3) Redirect to cloud metadata 169.254.169.254 must be blocked (exit 1).
	suite["variants"] = []map[string]any{{"id": "redir", "provider": "http", "endpoint": redirSrv.URL}}
	redirSuitePath := writeJSONFixture(t, dir, "redir_suite.json", suite)
	rRedir := RunCLI(t, CLIOptions{}, "run", "--config", redirSuitePath, "--split", "holdout", "--variant", "redir",
		"--allow-network", "--allow-loopback", "--allow-insecure-http-loopback",
		"--allow-host", uRedir.Host, "--out", filepath.Join(dir, "redir.json"))
	RequireExitCode(t, rRedir, 1)

	// 4) Unconditionally allow-hosting api.example.com must NOT authorize official Anthropic.
	anthSuite := map[string]any{
		"version": 1, "name": "anth-block", "objective": "verify least privilege",
		"accuracy_floor": 90, "max_regression_pp": 0, "repeats": 1, "workers": 1, "timeout_seconds": 5,
		"variants": []map[string]any{{"id": "a", "provider": "anthropic", "model": "claude-sonnet-4", "max_tokens": 64}},
		"graders":  []map[string]any{{"id": "exact", "type": "exact"}},
		"cases":    []map[string]any{{"id": "c1", "split": "holdout", "category": "c", "input": "x", "expected": "y"}},
	}
	anthPath := writeJSONFixture(t, dir, "anth.json", anthSuite)
	rAnth := RunCLI(t, CLIOptions{Env: map[string]string{"ANTHROPIC_API_KEY": "sk-ant-should-not-be-used"}},
		"run", "--config", anthPath, "--split", "holdout", "--variant", "a",
		"--allow-network", "--allow-host", uOA.Host, "--out", filepath.Join(dir, "anth_out.json"))
	RequireExitCode(t, rAnth, 1)
}

func TestE2E_MCPStdioAndHardenedServeWithBaselineDiff(t *testing.T) {
	// 1) Real binary MCP stdio session.
	ordersBytes, err := os.ReadFile(RepoPath(t, "examples", "orders.json"))
	if err != nil {
		t.Fatal(err)
	}
	mcpProc := StartCLI(t, CLIOptions{InteractiveStdin: true}, "mcp")
	defer mcpProc.Kill()

	send := func(msg map[string]any) {
		b, _ := json.Marshal(msg)
		if _, err := mcpProc.Stdin().Write(append(b, '\n')); err != nil {
			t.Fatalf("write mcp stdin: %v", err)
		}
	}
	send(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "initialize",
		"params": map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "e2e", "version": "1"}},
	})
	send(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	send(map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "tools/call",
		"params": map[string]any{"name": "validate_suite", "arguments": map[string]any{"suite_json": string(ordersBytes)}},
	})
	if !mcpProc.WaitForOutput(`\"valid\":true`, 5*time.Second) && !mcpProc.WaitForOutput(`"valid":true`, 1*time.Second) {
		t.Fatalf("did not receive MCP validate_suite response: stdout=%q stderr=%q", mcpProc.StdoutString(), mcpProc.StderrString())
	}
	_ = mcpProc.CloseStdin()
	res := mcpProc.MustWait(t, 10*time.Second)
	RequireExitCode(t, res, 0)

	// 2) Real binary hardened serve with Bearer auth & baseline diff over /api/run.
	addr := ReserveLoopbackAddr(t)
	uiDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(uiDir, "index.html"), []byte("<!doctype html><title>EC</title>"), 0600)
	serveProc := StartCLI(t, CLIOptions{Env: map[string]string{"DASH_TOKEN": "e2e-bearer-token-long"}},
		"serve", "--listen", addr, "--ui", uiDir, "--auth-token-env", "DASH_TOKEN")
	defer serveProc.Kill()

	if !serveProc.WaitForOutput("Dashboard listening on", 5*time.Second) {
		t.Fatalf("serve did not start: stderr=%s", serveProc.StderrString())
	}

	client := &http.Client{Timeout: 5 * time.Second}
	healthResp, err := client.Get("http://" + addr + "/healthz")
	if err != nil || healthResp.StatusCode != http.StatusOK {
		t.Fatalf("/healthz failed: resp=%v err=%v", healthResp, err)
	}
	_ = healthResp.Body.Close()

	// Raw token without "Bearer " prefix must fail with 401.
	reqBody := fmt.Sprintf(`{"suite":%s,"split":"holdout"}`, string(ordersBytes))
	badReq, _ := http.NewRequest(http.MethodPost, "http://"+addr+"/api/run", bytes.NewBufferString(reqBody))
	badReq.Header.Set("Origin", "http://"+addr)
	badReq.Header.Set("Content-Type", "application/json")
	badReq.Header.Set("Authorization", "e2e-bearer-token-long")
	badResp, err := client.Do(badReq)
	if err != nil || badResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without Bearer prefix, got resp=%v err=%v", badResp, err)
	}
	_ = badResp.Body.Close()

	// Valid Bearer token succeeds with 200 and returns a real report.
	goodReq, _ := http.NewRequest(http.MethodPost, "http://"+addr+"/api/run", bytes.NewBufferString(reqBody))
	goodReq.Header.Set("Origin", "http://"+addr)
	goodReq.Header.Set("Content-Type", "application/json")
	goodReq.Header.Set("Authorization", "Bearer e2e-bearer-token-long")
	goodResp, err := client.Do(goodReq)
	if err != nil || goodResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 with Bearer token, got resp=%v err=%v", goodResp, err)
	}
	baseRepBytes, err := io.ReadAll(goodResp.Body)
	_ = goodResp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}

	// Second call with baseline attached must return a non-empty diff array.
	diffBody := fmt.Sprintf(`{"suite":%s,"split":"holdout","baseline":%s}`, string(ordersBytes), string(baseRepBytes))
	diffReq, _ := http.NewRequest(http.MethodPost, "http://"+addr+"/api/run", bytes.NewBufferString(diffBody))
	diffReq.Header.Set("Origin", "http://"+addr)
	diffReq.Header.Set("Content-Type", "application/json")
	diffReq.Header.Set("Authorization", "Bearer e2e-bearer-token-long")
	diffResp, err := client.Do(diffReq)
	if err != nil || diffResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 with baseline diff, got resp=%v err=%v", diffResp, err)
	}
	diffRespBytes, _ := io.ReadAll(diffResp.Body)
	_ = diffResp.Body.Close()
	if !strings.Contains(string(diffRespBytes), `"diff":[`) {
		t.Fatalf("expected diff array in /api/run response with baseline, got: %s", string(diffRespBytes))
	}

	_ = serveProc.SendSIGTERM()
	_, _ = serveProc.Wait(5 * time.Second)
}

func TestE2E_V03_AgentRAG_RBAC_AndAuditTamperDetection(t *testing.T) {
	dir := t.TempDir()
	agentSuitePath := RepoPath(t, "examples", "agent_rag.json")
	auditPath := filepath.Join(dir, "audit.jsonl")

	// 1) Real binary runs examples/agent_rag.json: agent_safe passes (exit 0), agent_risky blocked (exit 2).
	rSafe := RunCLI(t, CLIOptions{Env: map[string]string{"EVALCIRCUIT_ACTOR": "e2e-ci"}},
		"run", "--config", agentSuitePath, "--split", "holdout", "--variant", "agent_safe",
		"--audit-log", auditPath, "--out", filepath.Join(dir, "safe.json"))
	RequireExitCode(t, rSafe, 0)

	rRisky := RunCLI(t, CLIOptions{Env: map[string]string{"EVALCIRCUIT_ACTOR": "e2e-ci"}},
		"run", "--config", agentSuitePath, "--split", "holdout", "--variant", "agent_risky",
		"--audit-log", auditPath, "--out", filepath.Join(dir, "risky.json"))
	RequireExitCode(t, rRisky, 2)

	// 2) Real binary verifies intact hash chain (exit 0).
	rVerifyOK := RunCLI(t, CLIOptions{}, "audit-verify", "--audit-log", auditPath)
	RequireExitCode(t, rVerifyOK, 0)
	if !strings.Contains(string(rVerifyOK.Stdout), `"valid": true`) || !strings.Contains(string(rVerifyOK.Stdout), `"entries": 2`) {
		t.Fatalf("unexpected audit-verify stdout: %s", string(rVerifyOK.Stdout))
	}

	// 3) Real binary serve with --rbac-config and --audit-log.
	rbacPath := writeJSONFixture(t, dir, "rbac.json", map[string]any{
		"principals": []map[string]any{
			{"id": "viewer-user", "role": "viewer", "token_env": "E2E_VIEWER_TOK"},
			{"id": "runner-bot", "role": "runner", "token_env": "E2E_RUNNER_TOK"},
		},
	})
	addr := ReserveLoopbackAddr(t)
	uiDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(uiDir, "index.html"), []byte("<!doctype html><title>EC v0.3</title>"), 0600)

	serveProc := StartCLI(t, CLIOptions{
		Env: map[string]string{
			"E2E_VIEWER_TOK": "viewer-secret-e2e",
			"E2E_RUNNER_TOK": "runner-secret-e2e",
		},
	}, "serve", "--listen", addr, "--ui", uiDir, "--rbac-config", rbacPath, "--audit-log", auditPath)
	defer serveProc.Kill()

	if !serveProc.WaitForOutput("Dashboard listening on", 5*time.Second) {
		t.Fatalf("serve with rbac did not start: stderr=%s", serveProc.StderrString())
	}

	agentBytes, err := os.ReadFile(agentSuitePath)
	if err != nil {
		t.Fatal(err)
	}
	reqBody := fmt.Sprintf(`{"suite":%s,"split":"holdout"}`, string(agentBytes))
	client := &http.Client{Timeout: 5 * time.Second}

	// Viewer cannot execute /api/run (403 Forbidden).
	viewerRunReq, _ := http.NewRequest(http.MethodPost, "http://"+addr+"/api/run", bytes.NewBufferString(reqBody))
	viewerRunReq.Header.Set("Origin", "http://"+addr)
	viewerRunReq.Header.Set("Content-Type", "application/json")
	viewerRunReq.Header.Set("Authorization", "Bearer viewer-secret-e2e")
	viewerRunResp, err := client.Do(viewerRunReq)
	if err != nil || viewerRunResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for viewer /api/run, got resp=%v err=%v", viewerRunResp, err)
	}
	_ = viewerRunResp.Body.Close()

	// Runner can execute /api/run (200 OK).
	runnerRunReq, _ := http.NewRequest(http.MethodPost, "http://"+addr+"/api/run", bytes.NewBufferString(reqBody))
	runnerRunReq.Header.Set("Origin", "http://"+addr)
	runnerRunReq.Header.Set("Content-Type", "application/json")
	runnerRunReq.Header.Set("Authorization", "Bearer runner-secret-e2e")
	runnerRunResp, err := client.Do(runnerRunReq)
	if err != nil || runnerRunResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for runner /api/run, got resp=%v err=%v", runnerRunResp, err)
	}
	_ = runnerRunResp.Body.Close()

	// Viewer CAN verify the audit chain (200 OK, 4 entries: 2 CLI + 1 denied viewer + 1 runner).
	verifyReq, _ := http.NewRequest(http.MethodGet, "http://"+addr+"/api/audit/verify", nil)
	verifyReq.Header.Set("Authorization", "Bearer viewer-secret-e2e")
	verifyResp, err := client.Do(verifyReq)
	if err != nil || verifyResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for viewer /api/audit/verify, got resp=%v err=%v", verifyResp, err)
	}
	verifyBody, _ := io.ReadAll(verifyResp.Body)
	_ = verifyResp.Body.Close()
	if !strings.Contains(string(verifyBody), `"valid":true`) || !strings.Contains(string(verifyBody), `"entries":4`) {
		t.Fatalf("unexpected /api/audit/verify body: %s", string(verifyBody))
	}

	_ = serveProc.SendSIGTERM()
	_, _ = serveProc.Wait(5 * time.Second)

	// 4) Tamper with audit log on disk -> audit-verify must fail with exit 1.
	rawAudit, err := os.ReadFile(auditPath)
	if err != nil {
		t.Fatal(err)
	}
	tampered := strings.Replace(string(rawAudit), `"outcome":"blocked"`, `"outcome":"pass"`, 1)
	if err := os.WriteFile(auditPath, []byte(tampered), 0600); err != nil {
		t.Fatal(err)
	}
	rVerifyBad := RunCLI(t, CLIOptions{}, "audit-verify", "--audit-log", auditPath)
	RequireExitCode(t, rVerifyBad, 1)
}
