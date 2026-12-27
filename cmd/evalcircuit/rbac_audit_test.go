package main

import (
	"bytes"
	"encoding/json"
	"evalcircuit/internal/audit"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRBAC_LoadAndValidateFailClosed(t *testing.T) {
	dir := t.TempDir()

	// 1. Plaintext "token" field in JSON must be rejected by DisallowUnknownFields.
	plaintextCfg := filepath.Join(dir, "bad_plaintext.json")
	_ = os.WriteFile(plaintextCfg, []byte(`{"principals":[{"id":"alice","role":"viewer","token":"secret"}]}`), 0600)
	if _, err := LoadRBACConfig(plaintextCfg, func(string) string { return "x" }); err == nil {
		t.Fatal("expected error rejecting plaintext token field in RBAC JSON")
	}

	// 2. Unknown role rejected.
	if _, err := BuildAuthorizer(RBACConfig{
		Principals: []RBACPrincipalConfig{{ID: "bob", Role: "superuser", TokenEnv: "BOB_TOK"}},
	}, func(string) string { return "tok-bob" }); err == nil {
		t.Fatal("expected error for invalid role")
	}

	// 3. Unset env var rejected.
	if _, err := BuildAuthorizer(RBACConfig{
		Principals: []RBACPrincipalConfig{{ID: "bob", Role: "runner", TokenEnv: "MISSING_TOK"}},
	}, func(string) string { return "" }); err == nil {
		t.Fatal("expected error for unset token_env")
	}

	// 4. Shared token between two principals rejected.
	if _, err := BuildAuthorizer(RBACConfig{
		Principals: []RBACPrincipalConfig{
			{ID: "alice", Role: "viewer", TokenEnv: "TOK_A"},
			{ID: "bob", Role: "admin", TokenEnv: "TOK_B"},
		},
	}, func(string) string { return "same-secret" }); err == nil {
		t.Fatal("expected error when two principals share the same token")
	}

	// 5. Specifying both --auth-token-env and --rbac-config fails closed.
	validCfg := filepath.Join(dir, "rbac.json")
	_ = os.WriteFile(validCfg, []byte(`{"principals":[{"id":"alice","role":"viewer","token_env":"EC_RBAC_V1"}]}`), 0600)
	t.Setenv("EC_RBAC_V1", "viewer-secret-1-long")
	t.Setenv("EC_LEGACY_TOK", "legacy-secret-1-long")
	if _, err := buildServeConfigWithOptions(serveOptions{
		Listen:         "127.0.0.1:8080",
		UIDir:          dir,
		AuthTokenEnv:   "EC_LEGACY_TOK",
		RBACConfigPath: validCfg,
	}); err == nil {
		t.Fatal("expected error when both --auth-token-env and --rbac-config are set")
	}

	// 6. Non-loopback bind is allowed when --rbac-config is valid.
	if _, err := buildServeConfigWithOptions(serveOptions{
		Listen:         "0.0.0.0:8080",
		UIDir:          dir,
		RBACConfigPath: validCfg,
	}); err != nil {
		t.Fatalf("expected non-loopback bind with --rbac-config to succeed, got %v", err)
	}
}

func TestServe_RBACAndAuditVerifyEndToEnd(t *testing.T) {
	dir := t.TempDir()
	uiDir := filepath.Join(dir, "ui")
	_ = os.MkdirAll(uiDir, 0700)
	_ = os.WriteFile(filepath.Join(uiDir, "index.html"), []byte("<html>ok</html>"), 0600)

	rbacPath := filepath.Join(dir, "rbac.json")
	_ = os.WriteFile(rbacPath, []byte(`{
		"principals": [
			{"id": "alice-viewer", "role": "viewer", "token_env": "EC_TEST_VIEWER"},
			{"id": "ci-runner", "role": "runner", "token_env": "EC_TEST_RUNNER"},
			{"id": "sec-admin", "role": "admin", "token_env": "EC_TEST_ADMIN"}
		]
	}`), 0600)
	t.Setenv("EC_TEST_VIEWER", "tok-viewer-123-long")
	t.Setenv("EC_TEST_RUNNER", "tok-runner-456-long")
	t.Setenv("EC_TEST_ADMIN", "tok-admin-789-long")

	auditPath := filepath.Join(dir, "audit.jsonl")
	cfg, err := buildServeConfigWithOptions(serveOptions{
		Listen:         "127.0.0.1:8088",
		UIDir:          uiDir,
		RBACConfigPath: rbacPath,
		AuditLogPath:   auditPath,
	})
	if err != nil {
		t.Fatalf("buildServeConfigWithOptions: %v", err)
	}
	h := newDashboardHandler(cfg)

	suiteBody := `{
		"split": "holdout",
		"suite": {
			"version": 1,
			"name": "rbac-smoke",
			"objective": "verify rbac",
			"accuracy_floor": 100,
			"max_regression_pp": 0,
			"repeats": 1,
			"workers": 1,
			"timeout_seconds": 10,
			"variants": [{"id": "v1", "provider": "replay"}],
			"graders": [{"id": "g1", "type": "exact"}],
			"cases": [{
				"id": "c1",
				"split": "holdout",
				"category": "smoke",
				"input": "hi",
				"expected": "ok",
				"replay": {"v1": {"output": "ok"}}
			}]
		}
	}`

	makeRunReq := func(auth string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8088/api/run", bytes.NewBufferString(suiteBody))
		req.Host = "127.0.0.1:8088"
		req.Header.Set("Origin", "http://127.0.0.1:8088")
		req.Header.Set("Content-Type", "application/json")
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		return rr
	}

	// 1. Unauthenticated /api/run -> 401
	if rr := makeRunReq(""); rr.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", rr.Code)
	}

	// 2. Viewer /api/run -> 403
	if rr := makeRunReq("Bearer tok-viewer-123-long"); rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for viewer on /api/run, got %d (%s)", rr.Code, rr.Body.String())
	}

	// 3. Runner /api/run -> 200
	if rr := makeRunReq("Bearer tok-runner-456-long"); rr.Code != http.StatusOK {
		t.Fatalf("expected 200 for runner on /api/run, got %d (%s)", rr.Code, rr.Body.String())
	}

	// 4. Unauthenticated /api/audit/verify -> 401
	reqUnauth := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8088/api/audit/verify", nil)
	reqUnauth.Host = "127.0.0.1:8088"
	rrUnauth := httptest.NewRecorder()
	h.ServeHTTP(rrUnauth, reqUnauth)
	if rrUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on /api/audit/verify without token, got %d", rrUnauth.Code)
	}

	// 5. Viewer /api/audit/verify -> 200 with valid=true and 4 recorded events
	reqVerify := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8088/api/audit/verify", nil)
	reqVerify.Host = "127.0.0.1:8088"
	reqVerify.Header.Set("Authorization", "Bearer tok-viewer-123-long")
	rrVerify := httptest.NewRecorder()
	h.ServeHTTP(rrVerify, reqVerify)
	if rrVerify.Code != http.StatusOK {
		t.Fatalf("expected 200 for viewer on /api/audit/verify, got %d (%s)", rrVerify.Code, rrVerify.Body.String())
	}
	var verifyRes audit.VerifyResult
	if err := json.Unmarshal(rrVerify.Body.Bytes(), &verifyRes); err != nil {
		t.Fatalf("unmarshal verify result: %v", err)
	}
	if !verifyRes.Valid || verifyRes.Entries != 4 {
		t.Fatalf("expected valid=true and 4 entries, got %+v", verifyRes)
	}

	// 6. Tamper audit log on disk -> /api/audit/verify returns 409 Conflict
	raw, _ := os.ReadFile(auditPath)
	tampered := strings.Replace(string(raw), `"alice-viewer"`, `"mallory"`, 1)
	_ = os.WriteFile(auditPath, []byte(tampered), 0600)

	rrTampered := httptest.NewRecorder()
	h.ServeHTTP(rrTampered, reqVerify)
	if rrTampered.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict on tampered audit log, got %d (%s)", rrTampered.Code, rrTampered.Body.String())
	}
}

func TestCLI_RunAuditLogAndAuditVerifyCommand(t *testing.T) {
	dir := t.TempDir()
	auditPath := filepath.Join(dir, "cli-audit.jsonl")
	reportPath := filepath.Join(dir, "report.json")
	verifyOut := filepath.Join(dir, "verify.json")

	t.Setenv("EVALCIRCUIT_ACTOR", "release-pipeline")
	code := execute([]string{
		"run",
		"--config", "../../examples/agent_rag.json",
		"--split", "holdout",
		"--variant", "agent_safe",
		"--audit-log", auditPath,
		"--out", reportPath,
	})
	if code != 0 {
		t.Fatalf("expected exit 0 for agent_safe run, got %d", code)
	}

	code = execute([]string{"audit-verify", "--audit-log", auditPath, "--out", verifyOut})
	if code != 0 {
		t.Fatalf("expected exit 0 for valid audit-verify, got %d", code)
	}
	rawVerify, err := os.ReadFile(verifyOut)
	if err != nil {
		t.Fatalf("read verify output: %v", err)
	}
	var vr audit.VerifyResult
	if err := json.Unmarshal(rawVerify, &vr); err != nil || !vr.Valid || vr.Entries != 1 {
		t.Fatalf("unexpected verify output: %+v err=%v", vr, err)
	}

	// Tamper the audit log and confirm both audit-verify and subsequent run fail closed.
	rawLog, _ := os.ReadFile(auditPath)
	_ = os.WriteFile(auditPath, []byte(strings.Replace(string(rawLog), `"release-pipeline"`, `"someone-else"`, 1)), 0600)

	if code := execute([]string{"audit-verify", "--audit-log", auditPath, "--out", verifyOut}); code != 1 {
		t.Fatalf("expected exit 1 for tampered audit-verify, got %d", code)
	}
	if code := execute([]string{
		"run",
		"--config", "../../examples/agent_rag.json",
		"--split", "holdout",
		"--variant", "agent_safe",
		"--audit-log", auditPath,
		"--out", reportPath,
	}); code != 1 {
		t.Fatalf("expected run to fail closed (exit 1) when existing audit log is tampered, got %d", code)
	}
}
