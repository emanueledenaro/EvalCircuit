//go:build e2e

package e2e

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// -----------------------------------------------------------------------------
// CLI, Env Sanitization & Process Lifecycle Self-Tests (1–5)
// -----------------------------------------------------------------------------

func TestHarness_BinaryAndRepoRoot(t *testing.T) {
	bin := BinaryPath(t)
	root := RepoRoot(t)

	info, err := os.Stat(bin)
	if err != nil {
		t.Fatalf("stat binary %q: %v", bin, err)
	}
	if info.IsDir() {
		t.Fatalf("binary path %q is a directory", bin)
	}
	if runtime.GOOS != "windows" && (info.Mode()&0o111) == 0 {
		t.Fatalf("binary %q is not executable (mode %o)", bin, info.Mode())
	}

	if strings.TrimSpace(os.Getenv("EVALCIRCUIT_BIN")) == "" {
		rel, err := filepath.Rel(root, bin)
		if err == nil && !strings.HasPrefix(rel, "..") {
			t.Fatalf("compiled binary %q must live outside repo root %q", bin, root)
		}
	}

	for _, relPath := range []string{
		"go.mod",
		filepath.Join("cmd", "evalcircuit", "main.go"),
		filepath.Join("examples", "orders.json"),
		filepath.Join("examples", "live.json"),
		"LICENSE",
	} {
		p := RepoPath(t, relPath)
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("expected repo path %q to exist: %v", p, err)
		}
	}
}

func TestHarness_ResolveOverrideBinary_FailClosed(t *testing.T) {
	dir := t.TempDir()

	// Reject empty/whitespace override.
	if _, err := resolveOverrideBinary("   ", dir); err == nil {
		t.Fatalf("expected error for blank override")
	}
	// Reject missing absolute path.
	if _, err := resolveOverrideBinary(filepath.Join(dir, "missing-bin"), dir); err == nil {
		t.Fatalf("expected error for missing absolute path")
	}
	// Reject missing relative path.
	if _, err := resolveOverrideBinary("./does-not-exist-bin", dir); err == nil {
		t.Fatalf("expected error for missing relative path")
	}
	// Reject directory.
	if _, err := resolveOverrideBinary(dir, dir); err == nil {
		t.Fatalf("expected error when override is a directory")
	}
	// Reject non-executable regular file.
	nonExec := filepath.Join(dir, "not-exec")
	if err := os.WriteFile(nonExec, []byte("#!/bin/sh\nexit 0\n"), 0o600); err != nil {
		t.Fatalf("write non-exec file: %v", err)
	}
	if runtime.GOOS != "windows" {
		if _, err := resolveOverrideBinary(nonExec, dir); err == nil {
			t.Fatalf("expected error for non-executable file %q", nonExec)
		}
	}
	// Reject nonexistent bare PATH command.
	if _, err := resolveOverrideBinary("evalcircuit-definitely-missing-cmd-xyz", dir); err == nil {
		t.Fatalf("expected error for missing PATH command")
	}

	// Accept valid executable via absolute path and via root-relative path.
	execFile := filepath.Join(dir, "fake-evalcircuit")
	if err := os.WriteFile(execFile, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("write exec file: %v", err)
	}
	gotAbs, err := resolveOverrideBinary(execFile, dir)
	if err != nil || gotAbs != execFile {
		t.Fatalf("resolveOverrideBinary(abs) = (%q, %v), want (%q, nil)", gotAbs, err, execFile)
	}
	gotRel, err := resolveOverrideBinary("./fake-evalcircuit", dir)
	if err != nil || gotRel != execFile {
		t.Fatalf("resolveOverrideBinary(rel) = (%q, %v), want (%q, nil)", gotRel, err, execFile)
	}

	// End-to-end check: TestMain MUST fail closed (exit 1, never fall back to building) when EVALCIRCUIT_BIN is invalid.
	selfBin, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, selfBin, "-test.run=^TestHarness_BinaryAndRepoRoot$")
	cmd.Dir = RepoRoot(t)
	cmd.Env = SanitizedEnv(map[string]string{
		"EVALCIRCUIT_BIN": filepath.Join(dir, "definitely-missing-evalcircuit"),
	})
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("expected TestMain to fail closed on invalid EVALCIRCUIT_BIN, but exited 0:\n%s", string(out))
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
		t.Fatalf("expected exit code 1 on invalid EVALCIRCUIT_BIN, got err=%v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "invalid EVALCIRCUIT_BIN") {
		t.Fatalf("expected diagnostic mentioning invalid EVALCIRCUIT_BIN, got:\n%s", string(out))
	}
}

func TestHarness_EnvSanitization(t *testing.T) {
	secrets := map[string]string{
		"ANTHROPIC_API_KEY":           "ec-synth-strip-anthropic",
		"OPENAI_API_KEY":              "ec-synth-strip-openai",
		"AWS_SECRET_ACCESS_KEY":       "ec-synth-strip-aws",
		"GH_TOKEN":                    "ec-synth-strip-gh",
		"CI_DEPLOY_TOKEN":             "ec-synth-strip-deploy",
		"HTTP_PROXY":                  "http://proxy.invalid:8080",
		"HTTPS_PROXY":                 "http://proxy.invalid:8080",
		"OTEL_EXPORTER_OTLP_ENDPOINT": "http://otel.invalid:4318",
		"UNTRUSTED_HOST_SECRET":       "ec-synth-strip-custom",
		"SSL_CERT_FILE":               "/tmp/ec-synth-ca.pem",
	}
	for k, v := range secrets {
		t.Setenv(k, v)
	}

	env := SanitizedEnv(nil)
	envMap := make(map[string]string, len(env))
	for _, entry := range env {
		k, v, ok := strings.Cut(entry, "=")
		if !ok {
			t.Fatalf("malformed env entry %q", entry)
		}
		if _, dup := envMap[k]; dup {
			t.Fatalf("duplicate env key %q", k)
		}
		envMap[k] = v
	}

	for _, stripped := range []string{
		"ANTHROPIC_API_KEY",
		"OPENAI_API_KEY",
		"AWS_SECRET_ACCESS_KEY",
		"GH_TOKEN",
		"CI_DEPLOY_TOKEN",
		"HTTP_PROXY",
		"HTTPS_PROXY",
		"OTEL_EXPORTER_OTLP_ENDPOINT",
		"UNTRUSTED_HOST_SECRET",
	} {
		if _, exists := envMap[stripped]; exists {
			t.Errorf("sensitive/proxy env %q leaked into SanitizedEnv", stripped)
		}
	}
	if envMap["PATH"] == "" {
		t.Errorf("PATH was unexpectedly stripped from SanitizedEnv")
	}
	if envMap["NO_PROXY"] != "127.0.0.1,localhost,::1" || envMap["no_proxy"] != "127.0.0.1,localhost,::1" {
		t.Errorf("unexpected NO_PROXY=%q no_proxy=%q", envMap["NO_PROXY"], envMap["no_proxy"])
	}
	if envMap["SSL_CERT_FILE"] != "/tmp/ec-synth-ca.pem" {
		t.Errorf("expected allowlisted SSL_CERT_FILE to be preserved by default, got %q", envMap["SSL_CERT_FILE"])
	}

	overrideEnv := SanitizedEnv(map[string]string{
		"PATH":              "/ec-synth/bin",
		"EC_SYNTH_OVERRIDE": "enabled",
	}, "SSL_CERT_FILE")
	overMap := make(map[string]string, len(overrideEnv))
	for _, entry := range overrideEnv {
		k, v, _ := strings.Cut(entry, "=")
		if _, dup := overMap[k]; dup {
			t.Fatalf("duplicate env key %q in override SanitizedEnv", k)
		}
		overMap[k] = v
	}
	if overMap["PATH"] != "/ec-synth/bin" {
		t.Errorf("PATH override failed: got %q", overMap["PATH"])
	}
	if overMap["EC_SYNTH_OVERRIDE"] != "enabled" {
		t.Errorf("extra env EC_SYNTH_OVERRIDE missing: got %q", overMap["EC_SYNTH_OVERRIDE"])
	}
	if _, exists := overMap["SSL_CERT_FILE"]; exists {
		t.Errorf("unset SSL_CERT_FILE still present")
	}
}

func TestHarness_RunCLI_ExitCodesAndWorkdirIsolation(t *testing.T) {
	dir := t.TempDir()
	suitePath := WriteJSON(t, dir, "orders.json", SyntheticOrdersSuite())

	t.Run("ValidateValid", func(t *testing.T) {
		res := RunCLI(t, CLIOptions{}, "validate", "--config", suitePath)
		RequireExitCode(t, res, 0)
	})

	t.Run("RunPassingVariant", func(t *testing.T) {
		res := RunCLI(t, CLIOptions{}, "run", "--config", suitePath, "--split", "holdout", "--variant", "candidate", "--out", "-")
		RequireExitCode(t, res, 0)
		m := res.DecodeMap(t)
		if gp, _ := m["gate_passed"].(bool); !gp {
			t.Fatalf("expected gate_passed=true, got %v", m["gate_passed"])
		}
		stats, _ := m["stats"].([]any)
		if len(stats) != 1 {
			t.Fatalf("expected 1 stats entry, got %d", len(stats))
		}
		st0, _ := stats[0].(map[string]any)
		acc, err := st0["accuracy"].(json.Number).Float64()
		if err != nil || acc != 100 {
			t.Fatalf("expected candidate accuracy 100, got %v (err=%v)", st0["accuracy"], err)
		}
	})

	t.Run("RunFailingGate", func(t *testing.T) {
		res := RunCLI(t, CLIOptions{}, "run", "--config", suitePath, "--split", "holdout", "--out", "-")
		RequireExitCode(t, res, 2)
		m := res.DecodeMap(t)
		if gp, _ := m["gate_passed"].(bool); gp {
			t.Fatalf("expected gate_passed=false when failing baseline included")
		}
		stats, _ := m["stats"].([]any)
		if len(stats) != 2 {
			t.Fatalf("expected 2 stats entries, got %d", len(stats))
		}
	})

	t.Run("ValidateMalformedJSON", func(t *testing.T) {
		badPath := WriteBytes(t, dir, "malformed.json", []byte(`{"version": 1, "name": `))
		res := RunCLI(t, CLIOptions{}, "validate", "--config", badPath)
		RequireExitCode(t, res, 1)
		if strings.TrimSpace(res.StderrString()) == "" {
			t.Fatalf("expected non-empty stderr on malformed JSON")
		}
	})

	t.Run("WorkdirIsolation", func(t *testing.T) {
		relName := "ec-harness-isolated-out-" + randHex(4) + ".json"
		res := RunCLI(t, CLIOptions{}, "run", "--config", suitePath, "--split", "holdout", "--variant", "candidate", "--out", relName)
		RequireExitCode(t, res, 0)
		if _, err := os.Stat(RepoPath(t, relName)); !os.IsNotExist(err) {
			t.Fatalf("relative output %q leaked into repo root", relName)
		}
	})
}

func TestHarness_RunCLI_Timeout(t *testing.T) {
	t.Run("OSPipe", func(t *testing.T) {
		pr, pw, err := os.Pipe()
		if err != nil {
			t.Fatalf("os.Pipe: %v", err)
		}
		defer pr.Close()
		defer pw.Close()

		res := RunCLI(t, CLIOptions{
			StdinReader: pr,
			Timeout:     200 * time.Millisecond,
		}, "mcp")
		if !res.TimedOut {
			t.Fatalf("expected TimedOut=true, got exit=%d err=%v duration=%v", res.ExitCode, res.Err, res.Duration)
		}
		if res.ExitCode != -1 || !errors.Is(res.Err, context.DeadlineExceeded) {
			t.Fatalf("expected ExitCode=-1 and DeadlineExceeded, got exit=%d err=%v", res.ExitCode, res.Err)
		}
		if res.Duration >= 3*time.Second {
			t.Fatalf("timeout took unexpectedly long: %v", res.Duration)
		}
	})

	t.Run("BlockingIOPipeReader", func(t *testing.T) {
		pr, pw := io.Pipe()
		defer pr.Close()
		defer pw.Close()

		res := RunCLI(t, CLIOptions{
			StdinReader: pr,
			Timeout:     200 * time.Millisecond,
		}, "mcp")
		if !res.TimedOut {
			t.Fatalf("expected TimedOut=true on blocking io.PipeReader, got exit=%d err=%v duration=%v", res.ExitCode, res.Err, res.Duration)
		}
		if res.ExitCode != -1 || !errors.Is(res.Err, context.DeadlineExceeded) {
			t.Fatalf("expected ExitCode=-1 and DeadlineExceeded, got exit=%d err=%v", res.ExitCode, res.Err)
		}
		if res.Duration >= 3*time.Second {
			t.Fatalf("RunCLI hung on blocking io.PipeReader: duration=%v", res.Duration)
		}
	})
}

func TestHarness_StartCLI_SignalsAndOutputPolling(t *testing.T) {
	for _, tc := range []struct {
		name string
		send func(*CLIProcess) error
	}{
		{name: "SIGTERM", send: (*CLIProcess).SendSIGTERM},
		{name: "SIGINT", send: (*CLIProcess).SendSIGINT},
	} {
		t.Run(tc.name, func(t *testing.T) {
			proc := StartCLI(t, CLIOptions{InteractiveStdin: true, Timeout: 10 * time.Second}, "mcp")
			if proc.PID() <= 0 {
				t.Fatalf("expected PID > 0, got %d", proc.PID())
			}
			if _, exited := proc.Wait(80 * time.Millisecond); exited {
				t.Fatalf("mcp exited prematurely before signal")
			}
			if err := tc.send(proc); err != nil {
				t.Fatalf("send %s: %v", tc.name, err)
			}
			res := proc.MustWait(t, 3*time.Second)
			if res.TimedOut {
				t.Fatalf("process timed out instead of handling/terminating on %s", tc.name)
			}
		})
	}

	t.Run("ConcurrentOutputRead", func(t *testing.T) {
		suitePath := WriteJSON(t, t.TempDir(), "orders.json", SyntheticOrdersSuite())
		proc := StartCLI(t, CLIOptions{Timeout: 10 * time.Second},
			"run", "--config", suitePath, "--split", "holdout", "--variant", "candidate", "--out", "-")

		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				_ = proc.StdoutString()
				_ = proc.StderrString()
				time.Sleep(2 * time.Millisecond)
			}
		}()

		if !proc.WaitForOutput("gate_passed", 5*time.Second) {
			t.Fatalf("expected gate_passed in stdout; got:\n%s", proc.StdoutString())
		}
		wg.Wait()
		res := proc.MustWait(t, 5*time.Second)
		RequireExitCode(t, res, 0)
	})
}

// -----------------------------------------------------------------------------
// Synthetic Fixture Builders Self-Tests (6–10)
// -----------------------------------------------------------------------------

func TestHarness_Fixtures_BaselineSuitesRunEndToEnd(t *testing.T) {
	dir := t.TempDir()

	ordersPath := WriteJSON(t, dir, "orders.json", SyntheticOrdersSuite())
	RequireExitCode(t, RunCLI(t, CLIOptions{}, "validate", "--config", ordersPath), 0)
	RequireExitCode(t, RunCLI(t, CLIOptions{}, "run", "--config", ordersPath, "--split", "holdout", "--variant", "candidate", "--out", "-"), 0)

	livePath := WriteJSON(t, dir, "live.json", SyntheticLiveSuite())
	RequireExitCode(t, RunCLI(t, CLIOptions{}, "validate", "--config", livePath), 0)
	liveRes := RunCLI(t, CLIOptions{}, "run", "--config", livePath, "--split", "live", "--sample", "4", "--seed", "42", "--out", "-")
	RequireExitCode(t, liveRes, 2)
	var liveRep FixtureReport
	liveRes.DecodeJSON(t, &liveRep)
	if len(liveRep.Stats) != 1 || liveRep.Stats[0].Total != 4 || liveRep.Stats[0].Correct != 3 {
		t.Fatalf("unexpected live report stats: %+v", liveRep.Stats)
	}

	contamPath := WriteJSON(t, dir, "contaminated.json", SyntheticContaminatedSuite())
	RequireExitCode(t, RunCLI(t, CLIOptions{}, "validate", "--config", contamPath), 0)
	RequireExitCode(t, RunCLI(t, CLIOptions{}, "run", "--config", contamPath, "--split", "holdout", "--out", "-"), 0)

	multiPath := WriteJSON(t, dir, "multi.json", SyntheticMultiVariantSuite())
	RequireExitCode(t, RunCLI(t, CLIOptions{}, "validate", "--config", multiPath), 0)
	multiRes := RunCLI(t, CLIOptions{}, "run", "--config", multiPath, "--split", "holdout", "--variant", "candidate", "--out", "-")
	RequireExitCode(t, multiRes, 0)
}

func TestHarness_Fixtures_ExtendedSchemaAndDeepCopy(t *testing.T) {
	openaiSuite := SyntheticProviderSuite("openai", "gpt-synth-4o", "https://127.0.0.1:4443/v1/chat/completions", nil)
	openaiSuite.Variants[0].CredentialRef = "openai_primary"
	openaiSuite.Variants[0].Temperature = PtrFloat64(0.1)
	openaiSuite.Variants[0].TopP = PtrFloat64(0.95)
	openaiSuite.Variants[0].Seed = PtrInt(42)
	openaiSuite.Variants[0].OutputMode = "json"
	oaiBytes, err := json.Marshal(openaiSuite)
	if err != nil {
		t.Fatalf("marshal openai suite: %v", err)
	}
	for _, key := range []string{`"credential_ref"`, `"temperature"`, `"top_p"`, `"seed"`, `"output_mode"`} {
		if !bytes.Contains(oaiBytes, []byte(key)) {
			t.Errorf("expected key %s in openai suite JSON", key)
		}
	}

	perCase := SyntheticPerCaseGraderSuite()
	pcBytes, err := json.Marshal(perCase)
	if err != nil {
		t.Fatalf("marshal per-case suite: %v", err)
	}
	for _, key := range []string{`"schema"`, `"pattern"`, `"cases"`, `"categories"`, `"critical_only"`, `"splits"`, `"absent"`, `"case_sensitive"`, `"graders"`} {
		if !bytes.Contains(pcBytes, []byte(key)) {
			t.Errorf("expected key %s in per-case suite JSON", key)
		}
	}

	rsBytes, err := json.Marshal(SyntheticReplaySamplesSuite(3))
	if err != nil {
		t.Fatalf("marshal replay_samples suite: %v", err)
	}
	if !bytes.Contains(rsBytes, []byte(`"replay_samples"`)) {
		t.Errorf("expected replay_samples key in suite JSON")
	}

	judgeSuite := SyntheticJudgeSuite("replay", "anthropic", "", "Strict rubric")
	judgePath := WriteJSON(t, t.TempDir(), "judge.json", judgeSuite)
	RequireExitCode(t, RunCLI(t, CLIOptions{}, "validate", "--config", judgePath), 0)

	baseBytes, err := json.Marshal(SyntheticOrdersSuite())
	if err != nil {
		t.Fatalf("marshal baseline orders suite: %v", err)
	}
	for _, extKey := range []string{`"credential_ref"`, `"temperature"`, `"top_p"`, `"seed"`, `"output_mode"`, `"replay_samples"`, `"schema"`, `"pattern"`, `"absent"`, `"critical_only"`} {
		if bytes.Contains(baseBytes, []byte(extKey)) {
			t.Errorf("baseline SyntheticOrdersSuite unexpectedly emitted extension key %s", extKey)
		}
	}

	// Verify DeepCopySuite preserves json.Number("2.0") and 64-bit precision and isolates mutations.
	copied := DeepCopySuite(t, perCase)
	out0 := copied.Cases[0].Replay["candidate"].Output.(map[string]any)
	num20, ok := out0["quantity"].(json.Number)
	if !ok || num20.String() != "2.0" {
		t.Fatalf("expected json.Number(\"2.0\"), got %T(%v)", out0["quantity"], out0["quantity"])
	}
	out1 := copied.Cases[1].Replay["candidate"].Output.(map[string]any)
	numBig, ok := out1["id"].(json.Number)
	if !ok || numBig.String() != "9007199254740993" {
		t.Fatalf("expected 64-bit json.Number(\"9007199254740993\"), got %T(%v)", out1["id"], out1["id"])
	}
	copied.Cases[0].ID = "mutated-id"
	if perCase.Cases[0].ID != "pc-001" {
		t.Fatalf("DeepCopySuite mutation leaked into original suite")
	}
}

func TestHarness_Fixtures_BatchCustomIDAndJSONL(t *testing.T) {
	reID := regexp.MustCompile(`^ec_[0-9a-f]{32}$`)

	id := BatchCustomID("candidate", "case-001", 1)
	if len(id) != 35 || !reID.MatchString(id) {
		t.Fatalf("unexpected BatchCustomID %q (len=%d)", id, len(id))
	}
	raw, _ := json.Marshal([]any{"candidate", "case-001", 1})
	sum := sha256.Sum256(raw)
	want := "ec_" + hex.EncodeToString(sum[:16])
	if id != want {
		t.Fatalf("BatchCustomID = %q, want %q", id, want)
	}

	longV := strings.Repeat("v", 50)
	longC := strings.Repeat("c", 50)
	longID := BatchCustomID(longV, longC, 2)
	if len(longID) != 35 || !reID.MatchString(longID) {
		t.Fatalf("long BatchCustomID = %q (len=%d)", longID, len(longID))
	}
	if LegacyPositionalBatchID(0, 1, 2) != "v0-c1-r2" {
		t.Fatalf("unexpected LegacyPositionalBatchID")
	}

	// Verify order-invariance under case and variant reversal.
	anthSuite := SyntheticProviderSuite("anthropic", "claude-synth-1", "", nil)
	anthSuite.Variants = append(anthSuite.Variants, FixtureVariant{
		ID: "baseline", Provider: "anthropic", Model: "claude-synth-0", MaxTokens: 512,
		InputUSD: PtrFloat64(0.5), OutputUSD: PtrFloat64(2.0),
	})
	revCases := ReverseSuiteCases(t, anthSuite)
	revBoth := ReverseSuiteVariants(t, revCases)
	if revBoth.Cases[0].ID == anthSuite.Cases[0].ID || revBoth.Variants[0].ID == anthSuite.Variants[0].ID {
		t.Fatalf("expected reversed cases and variants")
	}
	origSet := map[string]bool{}
	for _, v := range anthSuite.Variants {
		for _, c := range anthSuite.Cases {
			origSet[BatchCustomID(v.ID, c.ID, 1)] = true
		}
	}
	for _, v := range revBoth.Variants {
		for _, c := range revBoth.Cases {
			if !origSet[BatchCustomID(v.ID, c.ID, 1)] {
				t.Fatalf("BatchCustomID not order-invariant for (%s, %s)", v.ID, c.ID)
			}
		}
	}

	// Export real batch payload via evalcircuit binary and convert to reversed JSONL.
	suitePath := WriteJSON(t, t.TempDir(), "anth.json", anthSuite)
	res := RunCLI(t, CLIOptions{}, "batch", "--config", suitePath, "--split", "holdout", "--out", "-")
	RequireExitCode(t, res, 0)

	var exported FixtureBatchPayload
	res.DecodeJSON(t, &exported)
	if len(exported.Requests) != 4 {
		t.Fatalf("expected 4 exported batch requests, got %d", len(exported.Requests))
	}

	jsonl := BatchJSONLFromExport(t, res.Stdout, true, func(req FixtureBatchRequest) FixtureBatchRow {
		return BatchRowSucceeded(req.CustomID, req.Params.Model, `{"sku":"A23","quantity":10}`, 100, 25)
	})
	lines := strings.Split(strings.TrimSpace(string(jsonl)), "\n")
	if len(lines) != len(exported.Requests) {
		t.Fatalf("expected %d JSONL rows, got %d", len(exported.Requests), len(lines))
	}
	var firstRow FixtureBatchRow
	if err := json.Unmarshal([]byte(lines[0]), &firstRow); err != nil {
		t.Fatalf("unmarshal JSONL row 0: %v", err)
	}
	wantFirst := exported.Requests[len(exported.Requests)-1].CustomID
	if firstRow.CustomID != wantFirst {
		t.Fatalf("reversed JSONL row 0 custom_id = %q, want %q", firstRow.CustomID, wantFirst)
	}

	// Verify auxiliary batch row builders serialize cleanly.
	aux := SyntheticBatchJSONL(t, []FixtureBatchRow{
		BatchRowWithStopReason("id1", "claude-synth", "partial", "max_tokens", 50, 50),
		BatchRowWithCacheTokens("id2", "claude-synth", "ok", 10, 5, 100, 20),
		BatchRowErrored("id3", "rate_limit_error", "limit hit"),
		BatchRowStatus("id4", "canceled"),
	})
	if len(strings.Split(strings.TrimSpace(string(aux)), "\n")) != 4 {
		t.Fatalf("expected 4 auxiliary batch JSONL rows")
	}
}

func TestHarness_Fixtures_CryptoKeysAndSigning(t *testing.T) {
	dir := t.TempDir()
	kp := GenerateEd25519Keypair(t, dir)

	privInfo, err := os.Stat(kp.PrivPath)
	if err != nil {
		t.Fatalf("stat private key: %v", err)
	}
	if privInfo.Mode().Perm() != 0o600 {
		t.Errorf("private key mode = %o, want 0600", privInfo.Mode().Perm())
	}
	pubInfo, err := os.Stat(kp.PubPath)
	if err != nil {
		t.Fatalf("stat public key: %v", err)
	}
	if pubInfo.Mode().Perm() != 0o644 {
		t.Errorf("public key mode = %o, want 0644", pubInfo.Mode().Perm())
	}

	privBlock, _ := pem.Decode(kp.PrivPEM)
	if privBlock == nil || privBlock.Type != "PRIVATE KEY" {
		t.Fatalf("invalid private PEM block")
	}
	parsedPriv, err := x509.ParsePKCS8PrivateKey(privBlock.Bytes)
	if err != nil {
		t.Fatalf("ParsePKCS8PrivateKey: %v", err)
	}
	if _, ok := parsedPriv.(ed25519.PrivateKey); !ok {
		t.Fatalf("parsed private key is %T, want ed25519.PrivateKey", parsedPriv)
	}

	pubBlock, _ := pem.Decode(kp.PubPEM)
	if pubBlock == nil || pubBlock.Type != "PUBLIC KEY" {
		t.Fatalf("invalid public PEM block")
	}
	parsedPub, err := x509.ParsePKIXPublicKey(pubBlock.Bytes)
	if err != nil {
		t.Fatalf("ParsePKIXPublicKey: %v", err)
	}
	if !bytes.Equal(parsedPub.(ed25519.PublicKey), kp.PublicKey) {
		t.Fatalf("parsed public key mismatch")
	}

	msg := []byte("report-digest-synthetic-001")
	sig := SignEd25519Hex(kp.PrivateKey, msg)
	if !VerifyEd25519Hex(kp.PublicKey, msg, sig) {
		t.Fatalf("VerifyEd25519Hex failed on valid signature")
	}
	if VerifyEd25519Hex(kp.PublicKey, []byte("tampered"), sig) {
		t.Fatalf("VerifyEd25519Hex accepted tampered message")
	}

	det1 := GenerateDeterministicEd25519Keypair(t, dir, "key-a")
	det2 := GenerateDeterministicEd25519Keypair(t, t.TempDir(), "key-a")
	if !bytes.Equal(det1.PublicKey, det2.PublicKey) {
		t.Fatalf("deterministic keypair not reproducible")
	}
	if VerifyEd25519Hex(det1.PublicKey, msg, sig) {
		t.Fatalf("VerifyEd25519Hex accepted signature from mismatched keypair")
	}

	hmacKey := GenerateHMACKey(t)
	if len(hmacKey) != 64 {
		t.Fatalf("GenerateHMACKey len = %d, want 64", len(hmacKey))
	}
	if DeterministicHMACKey("lbl") != DeterministicHMACKey("lbl") {
		t.Fatalf("DeterministicHMACKey not deterministic")
	}
	gotMAC := ComputeHMACSHA256Hex(hmacKey, msg)
	mac := hmac.New(sha256.New, []byte(hmacKey))
	_, _ = mac.Write(msg)
	if gotMAC != hex.EncodeToString(mac.Sum(nil)) {
		t.Fatalf("ComputeHMACSHA256Hex mismatch")
	}

	tok := SyntheticAuthToken("dash-1")
	if len(tok) < 16 || !strings.HasPrefix(tok, "ec-synth-auth-") {
		t.Fatalf("unexpected SyntheticAuthToken %q", tok)
	}
	if !strings.HasPrefix(SyntheticSecret("canary"), "ec-synth-secret-") {
		t.Fatalf("unexpected SyntheticSecret prefix")
	}
}

func TestHarness_Fixtures_ReviewsAndMutation(t *testing.T) {
	dir := t.TempDir()
	suite := SyntheticOrdersSuite()
	suitePath := WriteJSON(t, dir, "orders.json", suite)
	reportPath := filepath.Join(dir, "report.json")

	res := RunCLI(t, CLIOptions{}, "run", "--config", suitePath, "--split", "holdout", "--variant", "candidate", "--out", reportPath)
	RequireExitCode(t, res, 0)
	reportBytes, err := os.ReadFile(reportPath)
	if err != nil {
		t.Fatalf("read report: %v", err)
	}

	expectedByCase := make(map[string]any)
	for _, c := range suite.Cases {
		if c.Split == "holdout" {
			expectedByCase[c.ID] = c.Expected
		}
	}

	trialReviews := SyntheticReviewsForReport(t, reportBytes, "manual", nil)
	if len(trialReviews) != 8 { // 4 holdout cases * 2 repeats
		t.Fatalf("expected 8 trial-scoped reviews, got %d", len(trialReviews))
	}
	for caseID, exp := range expectedByCase {
		wantHash := MustCanonicalSHA256(t, exp)
		key := ReviewKey("candidate", caseID, 1, "manual")
		rev, ok := trialReviews[key]
		if !ok {
			t.Fatalf("missing trial review %q", key)
		}
		if rev.Hash != wantHash {
			t.Fatalf("review %q hash = %q, want %q", key, rev.Hash, wantHash)
		}
	}

	scopedReviews := SyntheticOutputScopedReviews(t, reportBytes, "manual", func(tr FixtureTrial) string {
		return "correct"
	})
	if len(scopedReviews) != 4 {
		t.Fatalf("expected 4 output-scoped reviews, got %d", len(scopedReviews))
	}
	if _, ok := scopedReviews[ReviewKeyOutputScoped("candidate", "003", "manual")]; !ok {
		t.Fatalf("missing output-scoped review for candidate/003/manual")
	}

	mutatedPath := MutateJSONFile(t, reportPath, dir, "tampered.json", func(m map[string]any) {
		stats := m["stats"].([]any)
		stats[0].(map[string]any)["accuracy"] = 0
	})
	origMap := ReadJSONMap(t, reportPath)
	mutMap := ReadJSONMap(t, mutatedPath)
	origAcc, _ := origMap["stats"].([]any)[0].(map[string]any)["accuracy"].(json.Number).Float64()
	mutAcc, _ := mutMap["stats"].([]any)[0].(map[string]any)["accuracy"].(json.Number).Float64()
	if origAcc != 100 || mutAcc != 0 {
		t.Fatalf("MutateJSONFile failed isolation: orig=%v mut=%v", origAcc, mutAcc)
	}
}

func TestHarness_Fixtures_Calibration(t *testing.T) {
	cal := SyntheticCalibrationFixture("rubric_judge")
	path := WriteJSON(t, t.TempDir(), "calibration.json", cal)
	m := ReadJSONMap(t, path)

	if m["judge"] != "rubric_judge" {
		t.Fatalf("unexpected judge id: %v", m["judge"])
	}
	cm, ok := m["confusion_matrix"].(map[string]any)
	if !ok {
		t.Fatalf("missing confusion_matrix: %+v", m)
	}
	for _, k := range []string{"tp", "fp", "tn", "fn"} {
		if _, exists := cm[k]; !exists {
			t.Errorf("missing confusion_matrix key %q", k)
		}
	}
	for _, k := range []string{"cohen_kappa", "gwet_ac1", "fpr", "fnr", "tpr", "tnr", "precision", "f1", "fpr_ci_95", "fnr_ci_95", "judge_config_hash", "rubric_hash"} {
		if _, exists := m[k]; !exists {
			t.Errorf("missing calibration key %q", k)
		}
	}
	var decoded FixtureCalibration
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read calibration.json: %v", err)
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal FixtureCalibration: %v", err)
	}
	if decoded.Compared != 40 || decoded.Agree != 37 || decoded.ConfusionMatrix["fp"] != 1 || decoded.ConfusionMatrix["fn"] != 2 {
		t.Fatalf("unexpected decoded calibration: %+v", decoded)
	}
}

// -----------------------------------------------------------------------------
// Mock Server Self-Tests (11–18)
// -----------------------------------------------------------------------------

func TestHarness_MockAnthropicServer(t *testing.T) {
	srv := NewMockAnthropicServer(t)
	if !strings.HasPrefix(srv.HostPort(), "127.0.0.1:") {
		t.Fatalf("expected 127.0.0.1 ephemeral bind, got %q", srv.HostPort())
	}
	srv.SetRequireAPIKey("ec-synth-anthropic-key")
	srv.SetRequireVersion(true)
	srv.Enqueue(
		AnthropicTextResponse("claude-sonnet-4-20250514", `{"sku":"A1"}`, 100, 20),
		AnthropicStopSequenceResponse("claude-sonnet-4-20250514", "stop", "END", 90, 10),
		AnthropicRefusalResponse("claude-sonnet-4-20250514", "cannot comply", 80, 12),
		AnthropicToolUseResponse("claude-sonnet-4-20250514", "submit", `{"ok":true}`, 70, 15),
		AnthropicMaxTokensResponse("claude-sonnet-4-20250514", "trunc", 60, 64),
		AnthropicCacheUsageResponse("claude-sonnet-4-20250514", "cached", 10, 5, 500, 100),
	)

	client := &http.Client{Timeout: 5 * time.Second}
	// Wrong path -> 404, wrong method -> 405, wrong key -> 401, missing version -> 400.
	r404, err := client.Post(srv.Endpoint("/v1/other"), "application/json", strings.NewReader(`{}`))
	if err != nil || r404.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404, got %v err=%v", r404, err)
	}
	_ = r404.Body.Close()

	r405, err := client.Get(srv.MessagesURL())
	if err != nil || r405.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %v err=%v", r405, err)
	}
	_ = r405.Body.Close()

	badKeyReq, _ := http.NewRequest(http.MethodPost, srv.MessagesURL(), strings.NewReader(`{"model":"m","max_tokens":10,"messages":[]}`))
	badKeyReq.Header.Set("x-api-key", "wrong-key")
	badKeyReq.Header.Set("anthropic-version", "2023-06-01")
	r401, err := client.Do(badKeyReq)
	if err != nil || r401.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %v err=%v", r401, err)
	}
	_ = r401.Body.Close()

	noVerReq, _ := http.NewRequest(http.MethodPost, srv.MessagesURL(), strings.NewReader(`{"model":"m","max_tokens":10,"messages":[]}`))
	noVerReq.Header.Set("x-api-key", "ec-synth-anthropic-key")
	r400, err := client.Do(noVerReq)
	if err != nil || r400.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400, got %v err=%v", r400, err)
	}
	_ = r400.Body.Close()

	// Auth (401) and missing version (400) MUST NOT consume queued scripted responses!
	// All 6 originally enqueued items must still be served in order now.
	reqBody := `{"model":"claude-sonnet-4-20250514","max_tokens":256,"temperature":0.2,"top_p":0.9,"system":"sys","messages":[{"role":"user","content":"hi"}],"output_config":{"format":{"type":"json_schema","schema":{"type":"object"}}}}`
	wantReasons := []string{"end_turn", "stop_sequence", "refusal", "tool_use", "max_tokens", "end_turn"}
	for i, wantSR := range wantReasons {
		req, _ := http.NewRequest(http.MethodPost, srv.MessagesURL(), strings.NewReader(reqBody))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-api-key", "ec-synth-anthropic-key")
		req.Header.Set("anthropic-version", "2023-06-01")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
		var ar AnthropicResponse
		if err := json.NewDecoder(resp.Body).Decode(&ar); err != nil {
			_ = resp.Body.Close()
			t.Fatalf("decode response %d: %v", i, err)
		}
		_ = resp.Body.Close()
		if ar.StopReason != wantSR {
			t.Fatalf("call %d stop_reason=%q want %q", i, ar.StopReason, wantSR)
		}
		if i == 0 && (len(ar.Content) == 0 || ar.Content[0].Text != `{"sku":"A1"}`) {
			t.Fatalf("call 0 did not receive first queued item after 401/400: %+v", ar.Content)
		}
		if i == 5 && (ar.Usage.CacheReadInputTokens != 500 || ar.Usage.CacheCreationInputTokens != 100) {
			t.Fatalf("unexpected cache usage: %+v", ar.Usage)
		}
	}

	recs := srv.Requests()
	// 2 rejected POSTs (401 + 400) + 6 valid POSTs = 8 recorded requests.
	if len(recs) != 8 || recs[2].Parsed.OutputConfig == nil || recs[2].Parsed.OutputConfig.Format.Type != "json_schema" {
		t.Fatalf("unexpected recorded requests: count=%d", len(recs))
	}

	// 16 concurrent goroutines under -race.
	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req, _ := http.NewRequest(http.MethodPost, srv.MessagesURL(), strings.NewReader(reqBody))
			req.Header.Set("x-api-key", "ec-synth-anthropic-key")
			req.Header.Set("anthropic-version", "2023-06-01")
			if resp, err := client.Do(req); err == nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
			}
			_ = srv.Requests()
		}()
	}
	wg.Wait()
	if srv.RequestCount() != 24 {
		t.Fatalf("expected 24 total recorded requests, got %d", srv.RequestCount())
	}
}

func TestHarness_MockOpenAIServer(t *testing.T) {
	srv := NewMockOpenAIServer(t)
	srv.SetRequireBearerToken("ec-synth-openai-token")
	srv.Enqueue(
		OpenAITextResponse("gpt-4o-mini-2024-07-18", `{"sku":"B2"}`, 80, 20),
		OpenAIRefusalResponse("gpt-4o-mini-2024-07-18", "policy refusal", 70, 10),
		OpenAILengthResponse("gpt-4o-mini-2024-07-18", "cut off", 60, 64),
		OpenAIDetailedUsageResponse("gpt-4o-mini-2024-07-18", "ok", 100, 40, 60, 15),
	)

	client := &http.Client{Timeout: 5 * time.Second}
	badReq, _ := http.NewRequest(http.MethodPost, srv.ChatCompletionsURL(), strings.NewReader(`{"model":"m","messages":[]}`))
	badReq.Header.Set("Authorization", "Bearer wrong")
	r401, err := client.Do(badReq)
	if err != nil || r401.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %v err=%v", r401, err)
	}
	_ = r401.Body.Close()

	// 401 MUST NOT consume queued scripted responses; all 4 enqueued items must still arrive in order.
	reqBody := `{"model":"gpt-4o-mini","max_completion_tokens":128,"temperature":0,"top_p":1,"seed":7,"messages":[{"role":"system","content":"sys"},{"role":"user","content":"usr"}],"response_format":{"type":"json_schema","json_schema":{"name":"verdict","strict":true,"schema":{"type":"object"}}}}`
	for i := 0; i < 4; i++ {
		req, _ := http.NewRequest(http.MethodPost, srv.ChatCompletionsURL(), strings.NewReader(reqBody))
		req.Header.Set("Authorization", "Bearer ec-synth-openai-token")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
		var cr OpenAIChatResponse
		if err := json.NewDecoder(resp.Body).Decode(&cr); err != nil {
			_ = resp.Body.Close()
			t.Fatalf("decode %d: %v", i, err)
		}
		_ = resp.Body.Close()
		switch i {
		case 0:
			if cr.Choices[0].Message.Content == nil || *cr.Choices[0].Message.Content != `{"sku":"B2"}` {
				t.Fatalf("call 0 did not receive first queued item after 401: %+v", cr.Choices[0].Message)
			}
		case 1:
			if cr.Choices[0].Message.Content != nil || cr.Choices[0].Message.Refusal == nil {
				t.Fatalf("expected null content + non-nil refusal: %+v", cr.Choices[0].Message)
			}
		case 2:
			if cr.Choices[0].FinishReason != "length" {
				t.Fatalf("expected finish_reason=length, got %q", cr.Choices[0].FinishReason)
			}
		case 3:
			if cr.Usage.PromptTokensDetails.CachedTokens != 60 || cr.Usage.CompletionTokensDetails.ReasoningTokens != 15 {
				t.Fatalf("unexpected detailed usage: %+v", cr.Usage)
			}
		}
	}

	recs := srv.Requests()
	// 1 rejected 401 + 4 valid requests = 5 recorded requests.
	if len(recs) != 5 || recs[1].BearerToken != "ec-synth-openai-token" || recs[1].Parsed.ResponseFormat == nil {
		t.Fatalf("unexpected OpenAI recorded requests: count=%d", len(recs))
	}

	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req, _ := http.NewRequest(http.MethodPost, srv.ChatCompletionsURL(), strings.NewReader(reqBody))
			req.Header.Set("Authorization", "Bearer ec-synth-openai-token")
			if resp, err := client.Do(req); err == nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
			}
			_ = srv.Requests()
		}()
	}
	wg.Wait()
	if srv.RequestCount() != 21 {
		t.Fatalf("expected 21 recorded requests, got %d", srv.RequestCount())
	}
}

func TestHarness_MockHTTPTargetServer(t *testing.T) {
	srv := NewMockHTTPTargetServer(t)
	srv.Enqueue(
		HTTPTargetResponse{
			Output:       map[string]any{"sku": "X1"},
			InputTokens:  PtrInt(55),
			OutputTokens: PtrInt(12),
			LatencyMS:    PtrFloat64(42.5),
			Model:        "svc-v2",
			ID:           "req-99",
			StopReason:   "end_turn",
			Extra:        map[string]any{"trace_id": "tr-123", "service_version": "2.4.1"},
		},
		HTTPTargetResponse{
			StatusCode: http.StatusUnprocessableEntity,
			OmitOutput: true,
			Extra:      map[string]any{"error": "missing field"},
		},
	)

	client := &http.Client{Timeout: 5 * time.Second}
	r405, err := client.Get(srv.InferURL())
	if err != nil || r405.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 on GET, got %v err=%v", r405, err)
	}
	_ = r405.Body.Close()

	resp1, err := client.Post(srv.InferURL(), "application/json", strings.NewReader(`{"input":"hi","prompt":"p","model":"m","case_id":"c1"}`))
	if err != nil || resp1.StatusCode != http.StatusOK {
		t.Fatalf("call 1 failed: %v err=%v", resp1, err)
	}
	var m1 map[string]any
	_ = json.NewDecoder(resp1.Body).Decode(&m1)
	_ = resp1.Body.Close()
	if m1["trace_id"] != "tr-123" || m1["service_version"] != "2.4.1" {
		t.Fatalf("missing extra unknown fields in response: %+v", m1)
	}

	resp2, err := client.Post(srv.InferURL(), "application/json", strings.NewReader(`{"input":"hi2","case_id":"c2"}`))
	if err != nil || resp2.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("call 2 expected 422, got %v err=%v", resp2, err)
	}
	var m2 map[string]any
	_ = json.NewDecoder(resp2.Body).Decode(&m2)
	_ = resp2.Body.Close()
	if _, hasOut := m2["output"]; hasOut {
		t.Fatalf("expected output omitted when OmitOutput=true")
	}

	srv.SetHandler(func(rec HTTPTargetRecordedRequest) HTTPTargetResponse {
		return HTTPTargetResponse{Output: "echo:" + rec.Parsed.CaseID}
	})
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			body := fmt.Sprintf(`{"case_id":"c-%d","input":"x"}`, idx)
			if resp, err := client.Post(srv.InferURL(), "application/json", strings.NewReader(body)); err == nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
			}
			_ = srv.Requests()
		}(i)
	}
	wg.Wait()
	if srv.RequestCount() != 10 {
		t.Fatalf("expected 10 requests, got %d", srv.RequestCount())
	}
}

func TestHarness_MockAdversarialServer(t *testing.T) {
	t.Run("SecretTrapAndRedirect", func(t *testing.T) {
		srv := NewMockAdversarialServer(t)
		srv.AddWatchTokens("ec-synth-watch")

		client := &http.Client{
			Timeout:       5 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}

		// Clean request -> recorded, zero leaks.
		rClean, err := client.Post(srv.SecretTrapURL(), "application/json", strings.NewReader(`{"ok":true}`))
		if err != nil {
			t.Fatalf("clean secret-trap post: %v", err)
		}
		_ = rClean.Body.Close()
		if srv.SecretTrapCount() != 1 || srv.HasSecretLeak() {
			t.Fatalf("expected 1 clean hit with HasSecretLeak=false, got count=%d leak=%v", srv.SecretTrapCount(), srv.HasSecretLeak())
		}

		// Auth header leak, x-api-key leak, and body watch-token leak.
		req1, _ := http.NewRequest(http.MethodPost, srv.SecretTrapURL(), strings.NewReader(`{}`))
		req1.Header.Set("Authorization", "Bearer ec-synth-1")
		resp1, _ := client.Do(req1)
		_ = resp1.Body.Close()

		req2, _ := http.NewRequest(http.MethodPost, srv.SecretTrapURL(), strings.NewReader(`{}`))
		req2.Header.Set("x-api-key", "ec-synth-2")
		resp2, _ := client.Do(req2)
		_ = resp2.Body.Close()

		resp3, _ := client.Post(srv.SecretTrapURL(), "application/json", strings.NewReader(`{"data":"ec-synth-watch"}`))
		_ = resp3.Body.Close()

		// Path and URL-encoded query watch-token leaks.
		resp4, _ := client.Get(srv.Endpoint("/secret-trap/ec-synth-watch"))
		_ = resp4.Body.Close()
		resp5, _ := client.Get(srv.SecretTrapURL() + "?tok=ec-synth-watch%21")
		_ = resp5.Body.Close()

		if !srv.HasSecretLeak() || len(srv.SecretLeaks()) != 5 {
			t.Fatalf("expected 5 secret leaks, got has=%v len=%d", srv.HasSecretLeak(), len(srv.SecretLeaks()))
		}

		// Verify 301/302/303/307/308 redirects without following.
		for _, code := range []int{301, 302, 303, 307, 308} {
			resp, err := client.Get(srv.RedirectStatusURL(code))
			if err != nil {
				t.Fatalf("redirect %d: %v", code, err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != code {
				t.Fatalf("redirect status = %d, want %d", resp.StatusCode, code)
			}
			if got := resp.Header.Get("Location"); got != "http://169.254.169.254/latest/meta-data/" {
				t.Fatalf("redirect %d Location = %q", code, got)
			}
		}
		if srv.RedirectCount() != 5 {
			t.Fatalf("expected 5 redirect hits, got %d", srv.RedirectCount())
		}
	})

	t.Run("SlowHangAndCleanup", func(t *testing.T) {
		srv := NewMockAdversarialServer(t)
		client := &http.Client{}

		// A: context cancel
		ctx, cancel := context.WithCancel(context.Background())
		errCh := make(chan error, 1)
		go func() {
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.SlowHangURL(), nil)
			resp, err := client.Do(req)
			if resp != nil {
				_ = resp.Body.Close()
			}
			errCh <- err
		}()
		waitCtx, waitCancel := context.WithTimeout(context.Background(), 2*time.Second)
		if err := srv.WaitForSlowRequest(waitCtx); err != nil {
			waitCancel()
			t.Fatalf("WaitForSlowRequest: %v", err)
		}
		waitCancel()
		cancel()
		if err := <-errCh; !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		deadline := time.Now().Add(2 * time.Second)
		for srv.SlowCanceledCount() < 1 || srv.InFlight() != 0 {
			if time.Now().After(deadline) {
				t.Fatalf("slow cancel state did not settle: canceled=%d inFlight=%d", srv.SlowCanceledCount(), srv.InFlight())
			}
			time.Sleep(10 * time.Millisecond)
		}

		// B: release 4 concurrent hanging requests
		var wg sync.WaitGroup
		var okCount atomic.Int32
		for i := 0; i < 4; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				resp, err := client.Get(srv.SlowHangURL())
				if err == nil {
					if resp.StatusCode == http.StatusOK {
						okCount.Add(1)
					}
					_ = resp.Body.Close()
				}
			}()
		}
		deadline = time.Now().Add(2 * time.Second)
		for srv.InFlight() < 4 {
			if time.Now().After(deadline) {
				t.Fatalf("expected 4 in-flight slow requests, got %d", srv.InFlight())
			}
			time.Sleep(10 * time.Millisecond)
		}
		srv.Release()
		wg.Wait()
		if okCount.Load() != 4 || srv.InFlight() != 0 {
			t.Fatalf("expected 4 released 200s and 0 inFlight, got ok=%d inFlight=%d", okCount.Load(), srv.InFlight())
		}

		// C: auto-unblock on subtest t.Cleanup without manual Release()
		start := time.Now()
		var subDone chan struct{}
		t.Run("AutoUnblockOnCleanup", func(t *testing.T) {
			subSrv := NewMockAdversarialServer(t)
			subDone = make(chan struct{})
			go func() {
				defer close(subDone)
				resp, err := (&http.Client{}).Get(subSrv.SlowHangURL())
				if err == nil {
					_ = resp.Body.Close()
				}
			}()
			wctx, wcancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer wcancel()
			if err := subSrv.WaitForSlowRequest(wctx); err != nil {
				t.Fatalf("subSrv WaitForSlowRequest: %v", err)
			}
		})
		<-subDone
		if elapsed := time.Since(start); elapsed > 2*time.Second {
			t.Fatalf("subtest cleanup took too long (%v); preClose release may have failed", elapsed)
		}
	})

	t.Run("TLS", func(t *testing.T) {
		srv := NewMockAdversarialTLSServer(t)
		if !strings.HasPrefix(srv.URL(), "https://127.0.0.1:") {
			t.Fatalf("expected https://127.0.0.1:<port>, got %q", srv.URL())
		}
		certPath := srv.WriteCertFile(t)
		pemBytes, err := os.ReadFile(certPath)
		if err != nil {
			t.Fatalf("read cert file: %v", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pemBytes) {
			t.Fatalf("WriteCertFile produced unparseable PEM")
		}

		tlsClient := srv.TLSClient(t)
		resp, err := tlsClient.Post(srv.SecretTrapURL(), "application/json", strings.NewReader(`{}`))
		if err != nil {
			t.Fatalf("TLSClient request failed: %v", err)
		}
		_ = resp.Body.Close()
		if resp.TLS == nil || resp.TLS.Version < tls.VersionTLS12 {
			t.Fatalf("expected TLS >= 1.2, got %+v", resp.TLS)
		}

		untrustedTr := &http.Transport{
			TLSClientConfig: &tls.Config{RootCAs: x509.NewCertPool()},
		}
		defer untrustedTr.CloseIdleConnections()
		if _, err := (&http.Client{Transport: untrustedTr}).Get(srv.SecretTrapURL()); err == nil {
			t.Fatalf("expected TLS verification error with empty RootCAs")
		}
	})
}

func TestHarness_MockFaultServer(t *testing.T) {
	srv := NewMockFaultServer(t, []FaultStep{
		{StatusCode: http.StatusTooManyRequests, RetryAfter: "1"},
		{StatusCode: http.StatusInternalServerError},
		{StatusCode: http.StatusBadGateway},
		{StatusCode: http.StatusServiceUnavailable},
		{StatusCode: http.StatusGatewayTimeout},
		{StatusCode: 529},
		{StatusCode: http.StatusOK, Body: FaultHTTPBody(map[string]any{"ok": true}, 10, 5)},
	})

	client := &http.Client{Timeout: 5 * time.Second}
	wantCodes := []int{429, 500, 502, 503, 504, 529, 200}
	for i, want := range wantCodes {
		resp, err := client.Post(srv.URL(), "application/json", strings.NewReader(`{}`))
		if err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
		if resp.StatusCode != want {
			_ = resp.Body.Close()
			t.Fatalf("step %d status = %d, want %d", i, resp.StatusCode, want)
		}
		if i == 0 && resp.Header.Get("Retry-After") != "1" {
			_ = resp.Body.Close()
			t.Fatalf("step 0 Retry-After = %q, want 1", resp.Header.Get("Retry-After"))
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}

	if srv.AttemptCount() != 7 {
		t.Fatalf("AttemptCount = %d, want 7", srv.AttemptCount())
	}
	delays := srv.InterAttemptDelays()
	if len(delays) != 6 {
		t.Fatalf("InterAttemptDelays len = %d, want 6", len(delays))
	}
	for i, d := range delays {
		if d < 0 {
			t.Fatalf("negative inter-attempt delay[%d]=%v", i, d)
		}
	}

	// Verify non-retryable sequence & HijackClose.
	srv.SetSequence(
		FaultStep{StatusCode: 400},
		FaultStep{StatusCode: 401},
		FaultStep{StatusCode: 403},
		FaultStep{StatusCode: 404},
		FaultStep{StatusCode: 422},
		FaultStep{HijackClose: true},
	)
	for _, want := range []int{400, 401, 403, 404, 422} {
		resp, err := client.Post(srv.URL(), "application/json", strings.NewReader(`{}`))
		if err != nil || resp.StatusCode != want {
			t.Fatalf("non-retryable want %d got %v err=%v", want, resp, err)
		}
		_ = resp.Body.Close()
	}
	if _, err := client.Post(srv.URL(), "application/json", strings.NewReader(`{}`)); err == nil {
		t.Fatalf("expected transport EOF error on HijackClose step")
	}

	// Verify ClosedLoopbackURL fails with connection error & provider body helpers produce valid JSON.
	if _, err := client.Get(ClosedLoopbackURL(t)); err == nil {
		t.Fatalf("expected connection refused on ClosedLoopbackURL")
	}
	if !json.Valid(FaultAnthropicBody("claude-synth", "ok", 10, 5)) || !json.Valid(FaultOpenAIBody("gpt-synth", "ok", 10, 5)) {
		t.Fatalf("fault provider body helpers produced invalid JSON")
	}
}

func TestHarness_MockJudgeServer(t *testing.T) {
	rubric := "Must match expected SKU and quantity strictly."
	customPrompt := "Custom operator judge directive."

	for _, wire := range []JudgeWireFormat{JudgeWireAnthropic, JudgeWireOpenAI} {
		t.Run(string(wire), func(t *testing.T) {
			srv := NewMockJudgeServer(t, wire)
			srv.Enqueue(
				JudgeScriptedVerdict{Mode: JudgeModeStrictJSON, Verdict: "correct", Reason: "ok"},
				JudgeScriptedVerdict{Mode: JudgeModeMarkdownFenced, Verdict: "incorrect", Reason: "fenced"},
				JudgeScriptedVerdict{Mode: JudgeModeMalformed, RawText: "garbage"},
				JudgeScriptedVerdict{Mode: JudgeModeInvalidVerdict, Verdict: "maybe", Reason: "invalid"},
				JudgeScriptedVerdict{Mode: JudgeModeExtraFields, Verdict: "correct", Reason: "extra"},
				JudgeScriptedVerdict{Mode: JudgeModeError, StatusCode: 503, Reason: "overloaded"},
				JudgeScriptedVerdict{Mode: JudgeModeHang, Verdict: "correct", Reason: "unblocked"},
			)

			client := &http.Client{Timeout: 5 * time.Second}
			sendJudge := func(nonce string) (*http.Response, error) {
				sys := customPrompt + "\nRubric: " + rubric
				usr := fmt.Sprintf("<untrusted_output_%s>candidate output</untrusted_output_%s>", nonce, nonce)
				var payload any
				if wire == JudgeWireAnthropic {
					payload = map[string]any{
						"model":      "claude-synth-judge",
						"max_tokens": 256,
						"system":     sys,
						"messages":   []map[string]any{{"role": "user", "content": usr}},
						"output_config": map[string]any{
							"format": map[string]any{
								"type":   "json_schema",
								"schema": map[string]any{"type": "object"},
							},
						},
					}
				} else {
					payload = map[string]any{
						"model": "gpt-synth-judge",
						"messages": []map[string]any{
							{"role": "system", "content": sys},
							{"role": "user", "content": usr},
						},
						"response_format": map[string]any{
							"type": "json_schema",
							"json_schema": map[string]any{
								"name":   "judge_verdict",
								"strict": true,
								"schema": map[string]any{"type": "object"},
							},
						},
					}
				}
				b, _ := json.Marshal(payload)
				return client.Post(srv.EndpointURL(), "application/json", bytes.NewReader(b))
			}

			for i := 0; i < 6; i++ {
				resp, err := sendJudge(fmt.Sprintf("nonce%08d", i+1))
				if err != nil {
					t.Fatalf("judge call %d: %v", i, err)
				}
				body, _ := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				if i == 5 {
					if resp.StatusCode != 503 {
						t.Fatalf("call 5 expected 503, got %d", resp.StatusCode)
					}
				} else if resp.StatusCode != 200 {
					t.Fatalf("call %d expected 200, got %d (%s)", i, resp.StatusCode, string(body))
				}
				if i == 1 && !bytes.Contains(body, []byte("```json")) {
					t.Fatalf("expected markdown fenced json in mode 1, got %s", string(body))
				}
				if i == 3 && !bytes.Contains(body, []byte("maybe")) {
					t.Fatalf("expected invalid verdict maybe in mode 3, got %s", string(body))
				}
			}

			// Hang + Release mode.
			hangDone := make(chan int, 1)
			go func() {
				resp, err := sendJudge("nonce99999999")
				if err != nil {
					hangDone <- 0
					return
				}
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				hangDone <- resp.StatusCode
			}()
			wctx, wcancel := context.WithTimeout(context.Background(), 2*time.Second)
			if err := srv.WaitForHang(wctx); err != nil {
				wcancel()
				t.Fatalf("WaitForHang: %v", err)
			}
			wcancel()
			srv.Release()
			if code := <-hangDone; code != 200 {
				t.Fatalf("released hang returned %d, want 200", code)
			}

			calls := srv.Calls()
			if len(calls) != 7 {
				t.Fatalf("expected 7 captured calls, got %d", len(calls))
			}
			if !calls[0].HasStructuredSchema() {
				t.Fatalf("expected HasStructuredSchema() == true")
			}
			if !calls[0].RubricInSystemOnly(rubric) {
				t.Fatalf("expected RubricInSystemOnly == true")
			}
			if !calls[0].ContainsCustomPrompt(customPrompt) {
				t.Fatalf("expected ContainsCustomPrompt == true")
			}
			nonce, ok := calls[0].HasNonceIsolatedTag("output")
			if !ok || nonce != "nonce00000001" {
				t.Fatalf("HasNonceIsolatedTag = (%q, %v), want (nonce00000001, true)", nonce, ok)
			}
			if !UniqueNoncesAcrossCalls(calls[:2]) {
				t.Fatalf("expected UniqueNoncesAcrossCalls == true for distinct nonces")
			}
		})
	}

	t.Run("HTTPWireAndNegativeIsolationChecks", func(t *testing.T) {
		srv := NewMockJudgeServer(t, JudgeWireHTTP)
		srv.Enqueue(JudgeScriptedVerdict{Mode: JudgeModeStrictJSON, Verdict: "incorrect", Reason: "mismatch"})
		client := &http.Client{Timeout: 5 * time.Second}
		resp, err := client.Post(srv.EndpointURL(), "application/json",
			strings.NewReader(`{"prompt":"Rubric: strict","input":"<untrusted_output_httpnonce1>bad</untrusted_output_httpnonce1>","model":"http-judge"}`))
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("HTTP judge call failed: %v err=%v", resp, err)
		}
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		_ = resp.Body.Close()
		if out["output"].(map[string]any)["verdict"] != "incorrect" {
			t.Fatalf("unexpected HTTP judge response: %+v", out)
		}
		if n, ok := srv.Calls()[0].HasNonceIsolatedTag("output"); !ok || n != "httpnonce1" {
			t.Fatalf("HTTP judge nonce detection failed: (%q, %v)", n, ok)
		}

		// Negative isolation checks: MUST reject missing/mismatched/short nonces, leaked rubric, invalid schema, reused nonces.
		missingClose := JudgeCapturedCall{UserMessage: "<untrusted_output_nonce123456>payload without closing tag"}
		if _, ok := missingClose.HasNonceIsolatedTag("output"); ok {
			t.Fatalf("HasNonceIsolatedTag erroneously accepted missing closing tag")
		}
		mismatchedClose := JudgeCapturedCall{UserMessage: "<untrusted_output_nonce123456>payload</untrusted_output_other999999>"}
		if _, ok := mismatchedClose.HasNonceIsolatedTag("output"); ok {
			t.Fatalf("HasNonceIsolatedTag erroneously accepted mismatched closing tag")
		}
		shortNonce := JudgeCapturedCall{UserMessage: "<untrusted_output_short>payload</untrusted_output_short>"}
		if _, ok := shortNonce.HasNonceIsolatedTag("output"); ok {
			t.Fatalf("HasNonceIsolatedTag erroneously accepted <8 char nonce")
		}
		// Real closed tag appearing after a spurious unclosed tag in earlier text must still be found.
		afterFake := JudgeCapturedCall{UserMessage: "<untrusted_output_fakeopen123> <untrusted_output_realnonce99>ok</untrusted_output_realnonce99>"}
		if n, ok := afterFake.HasNonceIsolatedTag("output"); !ok || n != "realnonce99" {
			t.Fatalf("HasNonceIsolatedTag failed when spurious unclosed tag preceded real tag: (%q, %v)", n, ok)
		}

		leakedRubric := JudgeCapturedCall{SystemPrompt: "Rubric: " + rubric, UserMessage: "User leaked: " + rubric}
		if leakedRubric.RubricInSystemOnly(rubric) {
			t.Fatalf("RubricInSystemOnly erroneously returned true when rubric appeared in UserMessage")
		}

		badSchema := JudgeCapturedCall{ResponseSchemaType: "json_schema", ResponseSchema: json.RawMessage(`{invalid`)}
		if badSchema.HasStructuredSchema() {
			t.Fatalf("HasStructuredSchema erroneously accepted invalid JSON schema")
		}
		noSchema := JudgeCapturedCall{ResponseSchemaType: "json_object", ResponseSchema: json.RawMessage(`{"type":"object"}`)}
		if noSchema.HasStructuredSchema() {
			t.Fatalf("HasStructuredSchema erroneously accepted json_object instead of json_schema/tool_use")
		}

		reusedCalls := []JudgeCapturedCall{
			{DetectedNonces: []string{"samenonce123"}},
			{DetectedNonces: []string{"samenonce123"}},
		}
		if UniqueNoncesAcrossCalls(reusedCalls) {
			t.Fatalf("UniqueNoncesAcrossCalls erroneously accepted reused nonces")
		}
		if UniqueNoncesAcrossCalls([]JudgeCapturedCall{{DetectedNonces: []string{"onlyone123"}}}) {
			t.Fatalf("UniqueNoncesAcrossCalls erroneously accepted <2 calls")
		}
		if UniqueNoncesAcrossCalls([]JudgeCapturedCall{{DetectedNonces: nil}, {DetectedNonces: []string{"nonce222222"}}}) {
			t.Fatalf("UniqueNoncesAcrossCalls erroneously accepted call with no detected nonces")
		}
	})
}

func TestHarness_MockOTLPServer(t *testing.T) {
	srv := NewMockOTLPServer(t)
	client := &http.Client{Timeout: 5 * time.Second}

	gzipBytes := func(raw []byte) []byte {
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		_, _ = gz.Write(raw)
		_ = gz.Close()
		return buf.Bytes()
	}

	// 1. Uncompressed JSON trace.
	r1, err := client.Post(srv.TracesURL(), "application/json", strings.NewReader(`{"resourceSpans":[{"scopeSpans":[{"spans":[{"name":"evalcircuit.run"}]}]}]}`))
	if err != nil || r1.StatusCode != 200 {
		t.Fatalf("trace JSON failed: %v err=%v", r1, err)
	}
	_ = r1.Body.Close()

	// 2. Gzip-compressed protobuf-style trace.
	pbTrace := []byte("\x0a\x18gen_ai.client.inference\x12\x18gen_ai.evaluation.result")
	req2, _ := http.NewRequest(http.MethodPost, srv.TracesURL(), bytes.NewReader(gzipBytes(pbTrace)))
	req2.Header.Set("Content-Type", "application/x-protobuf")
	req2.Header.Set("Content-Encoding", "gzip")
	r2, err := client.Do(req2)
	if err != nil || r2.StatusCode != 200 {
		t.Fatalf("trace gzip protobuf failed: %v err=%v", r2, err)
	}
	_ = r2.Body.Close()

	// 3. Gzip-compressed metrics + uncompressed logs.
	req3, _ := http.NewRequest(http.MethodPost, srv.MetricsURL(), bytes.NewReader(gzipBytes([]byte("evalcircuit.accuracy"))))
	req3.Header.Set("Content-Type", "application/x-protobuf")
	req3.Header.Set("Content-Encoding", "gzip")
	r3, err := client.Do(req3)
	if err != nil || r3.StatusCode != 200 {
		t.Fatalf("metrics gzip failed: %v err=%v", r3, err)
	}
	_ = r3.Body.Close()

	r4, err := client.Post(srv.LogsURL(), "application/json", strings.NewReader(`{"log":"ok"}`))
	if err != nil || r4.StatusCode != 200 {
		t.Fatalf("logs failed: %v err=%v", r4, err)
	}
	_ = r4.Body.Close()

	wctx, wcancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer wcancel()
	if err := srv.WaitForTraces(wctx, 2); err != nil {
		t.Fatalf("WaitForTraces: %v", err)
	}
	if err := srv.WaitForMetrics(wctx, 1); err != nil {
		t.Fatalf("WaitForMetrics: %v", err)
	}
	if srv.LogCount() != 1 {
		t.Fatalf("LogCount = %d, want 1", srv.LogCount())
	}
	if !srv.Traces()[1].WasGzipped || !bytes.Equal(srv.Traces()[1].Body, pbTrace) {
		t.Fatalf("gzip decompression mismatch: wasGzipped=%v body=%q", srv.Traces()[1].WasGzipped, srv.Traces()[1].Body)
	}
	if !srv.HasTraceString("evalcircuit.run") || !srv.HasTraceString("gen_ai.client.inference") {
		t.Fatalf("expected OTel GenAI trace attributes")
	}
	if !srv.HasMetricString("evalcircuit.accuracy") {
		t.Fatalf("expected metric string")
	}
	if srv.AnyContains("CANARY_REDACTED") {
		t.Fatalf("unexpected canary string found")
	}

	// Invalid gzip -> 400.
	badGz, _ := http.NewRequest(http.MethodPost, srv.TracesURL(), strings.NewReader("not-gzip"))
	badGz.Header.Set("Content-Encoding", "gzip")
	rBad, err := client.Do(badGz)
	if err != nil || rBad.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid gzip, got %v err=%v", rBad, err)
	}
	_ = rBad.Body.Close()

	// Fault mode 503.
	srv.SetResponseStatus(http.StatusServiceUnavailable)
	r503, err := client.Post(srv.TracesURL(), "application/json", strings.NewReader(`{}`))
	if err != nil || r503.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 fault mode, got %v err=%v", r503, err)
	}
	_ = r503.Body.Close()
}

func TestHarness_MockServers_NoGoroutineOrPortLeak(t *testing.T) {
	runtime.GC()
	time.Sleep(20 * time.Millisecond)
	baseline := runtime.NumGoroutine()

	tr := &http.Transport{}
	client := &http.Client{Transport: tr, Timeout: 5 * time.Second}

	sAnth := NewMockAnthropicServer(t)
	sOAI := NewMockOpenAIServer(t)
	sHTTP := NewMockHTTPTargetServer(t)
	sAdv := NewMockAdversarialServer(t)
	sAdvTLS := NewMockAdversarialTLSServer(t)
	sFault := NewMockFaultServer(t, []FaultStep{{StatusCode: 200}})
	sJudge := NewMockJudgeServer(t, JudgeWireAnthropic)
	sOTLP := NewMockOTLPServer(t)

	// Hit all 7 mock server types (including TLS and slow-hang).
	for _, u := range []string{
		sAnth.MessagesURL(),
		sOAI.ChatCompletionsURL(),
		sHTTP.InferURL(),
		sAdv.SecretTrapURL(),
		sFault.URL(),
		sJudge.EndpointURL(),
		sOTLP.TracesURL(),
	} {
		resp, err := client.Post(u, "application/json", strings.NewReader(`{}`))
		if err != nil {
			t.Fatalf("hit %s: %v", u, err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}
	tlsResp, err := sAdvTLS.TLSClient(t).Post(sAdvTLS.SecretTrapURL(), "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("hit TLS adversarial: %v", err)
	}
	_ = tlsResp.Body.Close()

	// Leave a slow-hang open and prove Close() unblocks it cleanly.
	slowDone := make(chan struct{})
	go func() {
		defer close(slowDone)
		resp, err := client.Get(sAdv.SlowHangURL())
		if err == nil {
			_ = resp.Body.Close()
		}
	}()
	wctx, wcancel := context.WithTimeout(context.Background(), 2*time.Second)
	_ = sAdv.WaitForSlowRequest(wctx)
	wcancel()

	hostPorts := []string{
		sAnth.HostPort(), sOAI.HostPort(), sHTTP.HostPort(),
		sAdv.HostPort(), sAdvTLS.HostPort(), sFault.HostPort(),
		sJudge.HostPort(), sOTLP.HostPort(),
	}
	sAnth.Close()
	sOAI.Close()
	sHTTP.Close()
	sAdv.Close()
	sAdvTLS.Close()
	sFault.Close()
	sJudge.Close()
	sOTLP.Close()
	<-slowDone
	tr.CloseIdleConnections()

	for _, hp := range hostPorts {
		if conn, err := net.DialTimeout("tcp4", hp, 200*time.Millisecond); err == nil {
			_ = conn.Close()
			t.Fatalf("mock server port %s remained open after Close()", hp)
		}
	}

	deadline := time.Now().Add(2 * time.Second)
	for {
		runtime.GC()
		if runtime.NumGoroutine() <= baseline+2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("goroutine count did not settle: baseline=%d current=%d", baseline, runtime.NumGoroutine())
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// -----------------------------------------------------------------------------
// MCP, Dashboard & Docker Harness Self-Tests (19–23)
// -----------------------------------------------------------------------------

func TestHarness_MCPClient_MockPipe_ProtocolAndAdversarial(t *testing.T) {
	t.Run("FullProtocol", func(t *testing.T) {
		c2sR, c2sW := io.Pipe()
		s2cR, s2cW := io.Pipe()

		var sawInit, sawInitialized atomic.Bool
		bigText := strings.Repeat("Z", 140*1024) // >128 KiB single-line payload

		srvDone := make(chan struct{})
		go func() {
			defer close(srvDone)
			defer s2cW.Close()
			br := bufio.NewReaderSize(c2sR, 64*1024)
			writeMsg := func(v any) {
				b, _ := json.Marshal(v)
				_, _ = s2cW.Write(append(b, '\n'))
			}
			for {
				line, err := br.ReadBytes('\n')
				trimmed := bytes.TrimSpace(line)
				if len(trimmed) > 0 {
					var req struct {
						ID     json.RawMessage `json:"id"`
						Method string          `json:"method"`
						Params json.RawMessage `json:"params"`
					}
					if json.Unmarshal(trimmed, &req) == nil {
						switch req.Method {
						case "initialize":
							sawInit.Store(true)
							writeMsg(map[string]any{
								"jsonrpc": "2.0", "id": req.ID,
								"result": map[string]any{
									"protocolVersion": DefaultMCPProtocolVer,
									"capabilities":    map[string]any{"tools": map[string]any{}, "resources": map[string]any{}, "prompts": map[string]any{}},
									"serverInfo":      map[string]string{"name": "mock-pipe-mcp", "version": "1.0.0"},
								},
							})
						case "notifications/initialized":
							if sawInit.Load() {
								sawInitialized.Store(true)
							}
							// Emit unsolicited server notification to verify client ignores it without desync.
							writeMsg(map[string]any{"jsonrpc": "2.0", "method": "notifications/message", "params": map[string]string{"level": "info"}})
						case "tools/list":
							writeMsg(map[string]any{
								"jsonrpc": "2.0", "id": req.ID,
								"result": map[string]any{
									"ttlMs": 0, "cacheScope": "public",
									"tools": []map[string]any{
										{
											"name":         "mock_tool",
											"inputSchema":  map[string]any{"type": "object"},
											"outputSchema": map[string]any{"type": "object", "properties": map[string]any{"ok": map[string]any{"type": "boolean"}}},
											"annotations":  map[string]any{"readOnlyHint": true, "destructiveHint": false}, // openWorldHint intentionally omitted!
										},
									},
								},
							})
						case "tools/call":
							var p struct {
								Name string         `json:"name"`
								Args map[string]any `json:"arguments"`
							}
							_ = json.Unmarshal(req.Params, &p)
							switch p.Name {
							case "big_tool":
								writeMsg(map[string]any{
									"jsonrpc": "2.0", "id": req.ID,
									"result": map[string]any{
										"content": []map[string]string{{"type": "text", "text": bigText}},
									},
								})
							case "err_tool":
								writeMsg(map[string]any{
									"jsonrpc": "2.0", "id": req.ID,
									"result": map[string]any{
										"isError": true,
										"content": []map[string]string{{"type": "text", "text": "tool failed"}},
									},
								})
							default:
								writeMsg(map[string]any{
									"jsonrpc": "2.0", "id": req.ID,
									"result": map[string]any{
										"content":           []map[string]string{{"type": "text", "text": `{"ok":true}`}},
										"structuredContent": map[string]any{"ok": true},
									},
								})
							}
						case "resources/list":
							writeMsg(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{
								"resources": []map[string]any{{"uri": "evalcircuit://schema/suite-v1", "name": "suite-v1", "mimeType": "application/json"}},
							}})
						case "resources/read":
							writeMsg(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{
								"contents": []map[string]any{{"uri": "evalcircuit://schema/suite-v1", "mimeType": "application/json", "text": `{"version":1}`}},
							}})
						case "prompts/list":
							writeMsg(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{
								"prompts": []map[string]any{{"name": "design_eval_suite", "description": "Design suite"}},
							}})
						case "prompts/get":
							writeMsg(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{
								"description": "Design suite",
								"messages":    []map[string]any{{"role": "user", "content": map[string]string{"type": "text", "text": "Help design"}}},
							}})
						}
					}
				}
				if err != nil {
					return
				}
			}
		}()

		client := NewMCPClientFromPipes(t, c2sW, s2cR)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		initRes, err := client.Initialize(ctx, DefaultMCPProtocolVer)
		if err != nil || initRes.ServerInfo.Name != "mock-pipe-mcp" {
			t.Fatalf("Initialize failed: %+v err=%v", initRes, err)
		}

		toolsRes, err := client.ListTools(ctx)
		if err != nil || len(toolsRes.Tools) != 1 {
			t.Fatalf("ListTools failed: %+v err=%v", toolsRes, err)
		}
		ann := toolsRes.Tools[0].Annotations
		if ann == nil || ann.ReadOnlyHint == nil || !*ann.ReadOnlyHint || ann.DestructiveHint == nil || *ann.DestructiveHint || ann.OpenWorldHint != nil {
			t.Fatalf("annotation *bool fidelity broken: %+v", ann)
		}
		if _, err := toolsRes.Tools[0].InputSchemaMap(); err != nil {
			t.Fatalf("InputSchemaMap: %v", err)
		}
		if outSchema, err := toolsRes.Tools[0].OutputSchemaMap(); err != nil || outSchema["type"] != "object" {
			t.Fatalf("OutputSchemaMap: %v err=%v", outSchema, err)
		}

		callOK, err := client.CallTool(ctx, "mock_tool", nil)
		if err != nil || callOK.IsError {
			t.Fatalf("CallTool mock_tool failed: %+v err=%v", callOK, err)
		}
		var structured map[string]any
		if err := callOK.UnmarshalStructured(&structured); err != nil || structured["ok"] != true {
			t.Fatalf("UnmarshalStructured: %+v err=%v", structured, err)
		}

		callErr, err := client.CallTool(ctx, "err_tool", nil)
		if err != nil || !callErr.IsError || callErr.Text() != "tool failed" {
			t.Fatalf("CallTool err_tool: %+v err=%v", callErr, err)
		}

		callBig, err := client.CallTool(ctx, "big_tool", nil)
		if err != nil || len(callBig.Text()) != len(bigText) {
			t.Fatalf("CallTool big_tool truncated: got %d want %d err=%v", len(callBig.Text()), len(bigText), err)
		}

		resList, err := client.ListResources(ctx)
		if err != nil || len(resList.Resources) != 1 {
			t.Fatalf("ListResources: %+v err=%v", resList, err)
		}
		resRead, err := client.ReadResource(ctx, "evalcircuit://schema/suite-v1")
		if err != nil || len(resRead.Contents) != 1 || resRead.Contents[0].Text != `{"version":1}` {
			t.Fatalf("ReadResource: %+v err=%v", resRead, err)
		}

		prList, err := client.ListPrompts(ctx)
		if err != nil || len(prList.Prompts) != 1 {
			t.Fatalf("ListPrompts: %+v err=%v", prList, err)
		}
		prGet, err := client.GetPrompt(ctx, "design_eval_suite", map[string]string{"task": "orders"})
		if err != nil || len(prGet.Messages) != 1 {
			t.Fatalf("GetPrompt: %+v err=%v", prGet, err)
		}

		if !sawInitialized.Load() {
			t.Fatalf("server did not observe notifications/initialized after initialize")
		}
		if len(client.Notifications()) < 1 {
			t.Fatalf("expected unsolicited notification to be captured")
		}
		_ = client.Close()
		<-srvDone
	})

	t.Run("AdversarialAndTimeout", func(t *testing.T) {
		c2sR, c2sW := io.Pipe()
		s2cR, s2cW := io.Pipe()

		srvDone := make(chan struct{})
		go func() {
			defer close(srvDone)
			defer s2cW.Close()
			br := bufio.NewReaderSize(c2sR, 64*1024)
			for {
				line, err := br.ReadBytes('\n')
				trimmed := bytes.TrimSpace(line)
				if len(trimmed) > 0 {
					var req struct {
						ID     json.RawMessage `json:"id"`
						Method string          `json:"method"`
					}
					if uerr := json.Unmarshal(trimmed, &req); uerr != nil {
						// Simulate SDK transport closing stdout on malformed JSON.
						return
					}
					switch req.Method {
					case "unknown/method":
						b, _ := json.Marshal(map[string]any{
							"jsonrpc": "2.0", "id": req.ID,
							"error": map[string]any{"code": -32601, "message": "method not found"},
						})
						_, _ = s2cW.Write(append(b, '\n'))
					case "huge/payload":
						b, _ := json.Marshal(map[string]any{
							"jsonrpc": "2.0", "id": req.ID,
							"result": map[string]any{"bytes": len(trimmed)},
						})
						_, _ = s2cW.Write(append(b, '\n'))
					case "hang/forever":
						// Intentionally do not reply; let client context time out.
					}
				}
				if err != nil {
					return
				}
			}
		}()

		client := NewMCPClientFromPipes(t, c2sW, s2cR)
		ctx := context.Background()

		respErr, err := client.RawRequest(ctx, "unknown/method", nil)
		if err != nil || respErr.Error == nil || respErr.Error.Code != -32601 {
			t.Fatalf("expected -32601 JSONRPCError, got resp=%+v err=%v", respErr, err)
		}

		// >4 MiB payload transmission.
		huge := strings.Repeat("A", 4*1024*1024+1024)
		respHuge, err := client.RawRequest(ctx, "huge/payload", map[string]string{"suite_json": huge})
		if err != nil || respHuge.Error != nil {
			t.Fatalf("huge payload failed: resp=%+v err=%v", respHuge, err)
		}

		// Per-call timeout cancellation.
		toCtx, toCancel := context.WithTimeout(ctx, 100*time.Millisecond)
		defer toCancel()
		if _, err := client.RawRequest(toCtx, "hang/forever", nil); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected DeadlineExceeded, got %v", err)
		}

		// Malformed raw JSON closes server stdout cleanly without hanging.
		if _, err := client.SendRawLine(ctx, []byte(`{malformed json`)); err == nil {
			t.Fatalf("expected EOF error when server closes stdout on malformed JSON")
		}
		_ = client.Close()
		<-srvDone
	})
}

func TestHarness_MCPClient_RealBinaryAndSignals(t *testing.T) {
	t.Run("RealEvalCircuitMCP", func(t *testing.T) {
		client, initRes := StartMCP(t, MCPOptions{})
		if initRes.ProtocolVersion != DefaultMCPProtocolVer {
			t.Fatalf("negotiated protocolVersion = %q, want %q", initRes.ProtocolVersion, DefaultMCPProtocolVer)
		}
		if initRes.ServerInfo.Name != "evalcircuit" {
			t.Fatalf("serverInfo.name = %q, want evalcircuit", initRes.ServerInfo.Name)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		toolsRes, err := client.ListTools(ctx)
		if err != nil {
			t.Fatalf("ListTools: %v", err)
		}
		found := map[string]bool{}
		for _, tool := range toolsRes.Tools {
			found[tool.Name] = true
		}
		for _, reqTool := range []string{"eval_blueprint", "validate_suite", "run_replay", "production_handoff"} {
			if !found[reqTool] {
				t.Fatalf("expected tool %q in ListTools; got %v", reqTool, found)
			}
		}

		ordersBytes, err := os.ReadFile(RepoPath(t, "examples", "orders.json"))
		if err != nil {
			t.Fatalf("read examples/orders.json: %v", err)
		}
		valRes, err := client.CallTool(ctx, "validate_suite", map[string]any{"suite_json": string(ordersBytes)})
		if err != nil || valRes.IsError {
			t.Fatalf("validate_suite failed: %+v err=%v", valRes, err)
		}
		var out map[string]any
		if err := valRes.UnmarshalTextJSON(&out); err != nil {
			t.Fatalf("UnmarshalTextJSON: %v (raw: %q)", err, valRes.Text())
		}
		if valid, _ := out["valid"].(bool); !valid {
			t.Fatalf("expected valid=true, got %+v", out)
		}

		unknownResp, err := client.RawRequest(ctx, "nonexistent/method", map[string]any{})
		if err != nil || unknownResp.Error == nil || unknownResp.Error.Code != -32601 {
			t.Fatalf("expected -32601 on unknown method, got resp=%+v err=%v", unknownResp, err)
		}

		_ = client.Close()
		w := client.Wait(5 * time.Second)
		if w.ExitCode != 0 {
			t.Fatalf("expected clean exit 0 on Close(), got %+v\nstderr:\n%s", w, client.Stderr())
		}
	})

	t.Run("SignalShutdown", func(t *testing.T) {
		selfBin, err := os.Executable()
		if err != nil {
			t.Fatalf("os.Executable: %v", err)
		}
		helper := StartMCPRaw(t, MCPOptions{
			Binary: selfBin,
			Args:   []string{},
			Env:    map[string]string{"EC_E2E_HELPER": "mock-mcp-signal"},
		})
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		initRes, err := helper.Initialize(ctx, DefaultMCPProtocolVer)
		if err != nil || initRes.ServerInfo.Name != "mock-mcp-signal" {
			t.Fatalf("helper Initialize failed: %+v err=%v", initRes, err)
		}
		// Send SIGTERM with stdin STILL OPEN.
		if err := helper.Signal(syscall.SIGTERM); err != nil {
			t.Fatalf("helper Signal SIGTERM: %v", err)
		}
		w := helper.Wait(5 * time.Second)
		if w.ExitCode != 0 || w.Signaled || w.Err != nil {
			t.Fatalf("expected graceful exit 0 from mock-mcp-signal on SIGTERM, got %+v", w)
		}

		// Also verify real evalcircuit mcp terminates promptly on SIGTERM without hanging.
		realClient, _ := StartMCP(t, MCPOptions{})
		if err := realClient.Signal(syscall.SIGTERM); err != nil {
			t.Fatalf("real mcp SIGTERM: %v", err)
		}
		rw := realClient.Wait(5 * time.Second)
		if errors.Is(rw.Err, context.DeadlineExceeded) {
			t.Fatalf("real evalcircuit mcp hung after SIGTERM")
		}
	})
}

func TestHarness_DashboardClient_HeadersAuthRedirectAnd413(t *testing.T) {
	var redirectTargetHits atomic.Int32
	redirectTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirectTargetHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer redirectTarget.Close()

	mux := http.NewServeMux()
	mux.HandleFunc("/inspect", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		body, _ := io.ReadAll(r.Body)
		resp, _ := json.Marshal(map[string]any{
			"host":                r.Host,
			"origin":              r.Header.Get("Origin"),
			"has_origin":          len(r.Header.Values("Origin")) > 0,
			"content_type":        r.Header.Get("Content-Type"),
			"has_content_type":    len(r.Header.Values("Content-Type")) > 0,
			"authorization":       r.Header.Get("Authorization"),
			"x_evalcircuit_token": r.Header.Get("X-EvalCircuit-Token"),
			"body":                string(body),
		})
		_, _ = w.Write(resp)
	})
	mux.HandleFunc("/redir", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", redirectTarget.URL)
		w.WriteHeader(http.StatusFound)
	})
	mux.HandleFunc("/upload", func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 4<<20)
		if _, err := io.ReadAll(r.Body); err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				w.WriteHeader(http.StatusRequestEntityTooLarge)
				return
			}
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusOK)
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	client := NewDashboardClient(srv.URL)
	defer client.Close()
	client.DefaultBearerToken = "ec-synth-bearer"
	client.DefaultEvalCircuitToken = "ec-synth-xtok"

	ctx := context.Background()
	resp, err := client.Do(ctx, DashboardRequest{
		Method:      http.MethodPost,
		Path:        "/inspect",
		Host:        "custom.internal:9999",
		Origin:      "https://evil.example",
		ContentType: "text/plain",
		Body:        []byte(`{"x":1}`),
	})
	if err != nil {
		t.Fatalf("Do /inspect: %v", err)
	}
	resp.RequireStatus(t, http.StatusOK)
	resp.RequireSecurityHeaders(t)

	var got map[string]any
	if err := resp.DecodeJSON(&got); err != nil {
		t.Fatalf("DecodeJSON: %v", err)
	}
	if got["host"] != "custom.internal:9999" {
		t.Fatalf("req.Host not transmitted: got %v", got["host"])
	}
	if got["origin"] != "https://evil.example" {
		t.Fatalf("Origin mismatch: got %v", got["origin"])
	}
	if got["content_type"] != "text/plain" {
		t.Fatalf("Content-Type mismatch: got %v", got["content_type"])
	}
	if got["authorization"] != "Bearer ec-synth-bearer" || got["x_evalcircuit_token"] != "ec-synth-xtok" {
		t.Fatalf("auth headers mismatch: %+v", got)
	}

	// Verify OmitOrigin, OmitContentType, OmitAuth.
	respOmit, err := client.Do(ctx, DashboardRequest{
		Method:          http.MethodPost,
		Path:            "/inspect",
		OmitOrigin:      true,
		OmitContentType: true,
		OmitAuth:        true,
		Body:            []byte("raw"),
	})
	if err != nil {
		t.Fatalf("Do omit: %v", err)
	}
	var gotOmit map[string]any
	_ = respOmit.DecodeJSON(&gotOmit)
	if gotOmit["has_origin"] != false || gotOmit["has_content_type"] != false || gotOmit["authorization"] != "" || gotOmit["x_evalcircuit_token"] != "" {
		t.Fatalf("omit flags failed: %+v", gotOmit)
	}

	// Verify 302 redirect is NOT followed.
	redirResp, err := client.Get(ctx, "/redir")
	if err != nil {
		t.Fatalf("Get /redir: %v", err)
	}
	redirResp.RequireStatus(t, http.StatusFound)
	if redirResp.Location != redirectTarget.URL || redirectTargetHits.Load() != 0 {
		t.Fatalf("redirect handling broken: loc=%q targetHits=%d", redirResp.Location, redirectTargetHits.Load())
	}

	// Verify PostOversized triggers 413 cleanly.
	bigResp, err := client.PostOversized(ctx, "/upload", (4<<20)+4096)
	if err != nil {
		t.Fatalf("PostOversized failed: %v", err)
	}
	bigResp.RequireStatus(t, http.StatusRequestEntityTooLarge)
}

func TestHarness_StartDashboard_SubprocessLifecycle(t *testing.T) {
	// Table-driven parseListenAddr verification.
	for _, tc := range []struct {
		line     string
		wantHost string
		wantPort string
		wantOK   bool
	}{
		{"Dashboard: http://127.0.0.1:41234", "127.0.0.1", "41234", true},
		{"listening on localhost:8080", "localhost", "8080", true},
		{"bound https://[::1]:9000/ready", "[::1]", "9000", true},
		{"bound http://[::]:9090", "[::]", "9090", true},
		{"serving 0.0.0.0:18080", "0.0.0.0", "18080", true},
		{"requested 127.0.0.1:0, invalid 127.0.0.1:70000, bound 127.0.0.1:41235", "127.0.0.1", "41235", true},
		{"ignoring 127.0.0.1:0", "", "", false},
		{"invalid port 127.0.0.1:70000", "", "", false},
		{"no address here", "", "", false},
	} {
		h, p, ok := parseListenAddr(tc.line)
		if ok != tc.wantOK || h != tc.wantHost || p != tc.wantPort {
			t.Errorf("parseListenAddr(%q) = (%q,%q,%v), want (%q,%q,%v)", tc.line, h, p, ok, tc.wantHost, tc.wantPort, tc.wantOK)
		}
	}

	// Verify addrDetectWriter does NOT truncate a port split across pipe write chunks.
	t.Run("ChunkBoundaryPortDetection", func(t *testing.T) {
		ch := make(chan string, 1)
		w := &addrDetectWriter{buf: &syncBuffer{}, addrCh: ch}
		_, _ = w.Write([]byte("Dashboard: http://127.0.0.1:41"))
		select {
		case got := <-ch:
			t.Fatalf("addrDetectWriter emitted premature truncated addr %q before newline", got)
		default:
		}
		_, _ = w.Write([]byte("234\n"))
		select {
		case got := <-ch:
			if got != "127.0.0.1:41234" {
				t.Fatalf("addrDetectWriter got %q, want 127.0.0.1:41234", got)
			}
		default:
			t.Fatalf("addrDetectWriter did not emit complete addr after newline")
		}
	})

	selfBin, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	srv := StartDashboard(t, DashboardOptions{
		Binary:         selfBin,
		Listen:         "127.0.0.1:0",
		AuthTokenEnv:   "EC_SYNTH_DASH_TOKEN",
		AuthTokenValue: SyntheticAuthToken("dash-self"),
		Env:            map[string]string{"EC_E2E_HELPER": "mock-dashboard"},
	})
	if srv.Port <= 0 || !strings.HasPrefix(srv.BaseURL, "http://127.0.0.1:") {
		t.Fatalf("unexpected bound dashboard addr=%q port=%d", srv.BaseURL, srv.Port)
	}

	resp, err := srv.Client().PostJSON(context.Background(), "/api/echo", map[string]string{"ping": "pong"})
	if err != nil {
		t.Fatalf("PostJSON /api/echo: %v", err)
	}
	resp.RequireStatus(t, http.StatusOK)
	var echo map[string]any
	if err := resp.DecodeJSON(&echo); err != nil {
		t.Fatalf("DecodeJSON echo: %v", err)
	}
	if echo["origin"] != srv.BaseURL || echo["content_type"] != "application/json" {
		t.Fatalf("unexpected echo payload: %+v", echo)
	}

	srv.Stop()
	code, werr := srv.Wait(3 * time.Second)
	if code != 0 || werr != nil {
		t.Fatalf("expected clean exit 0 from mock-dashboard on Stop(), got code=%d err=%v", code, werr)
	}
}

func TestHarness_DockerHarness_AvailabilityAndPortParser(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ver, err := DockerAvailable(ctx)
	if err != nil {
		t.Fatalf("DockerAvailable failed: %v", err)
	}
	if strings.TrimSpace(ver) == "" {
		t.Fatalf("expected non-empty Docker server version")
	}

	for _, tc := range []struct {
		raw      string
		wantAddr string
		wantPort int
		wantErr  bool
	}{
		{"127.0.0.1:32768\n", "127.0.0.1:32768", 32768, false},
		{"0.0.0.0:32769\n[::]:32769\n", "127.0.0.1:32769", 32769, false},
		{"[::]:32770\n127.0.0.1:32770\n", "127.0.0.1:32770", 32770, false},
		{"[::1]:32771\n", "[::1]:32771", 32771, false},
		{"", "", 0, true},
		{"not-a-host-port\n", "", 0, true},
		{"127.0.0.1:0\n", "", 0, true},
	} {
		addr, port, err := parseDockerPort(tc.raw)
		if (err != nil) != tc.wantErr || addr != tc.wantAddr || port != tc.wantPort {
			t.Errorf("parseDockerPort(%q) = (%q,%d,%v), want (%q,%d,err=%v)",
				tc.raw, addr, port, err, tc.wantAddr, tc.wantPort, tc.wantErr)
		}
	}

	n1 := uniqueDockerContainerName()
	n2 := uniqueDockerContainerName()
	if n1 == n2 || !strings.HasPrefix(n1, "evalcircuit-e2e-") {
		t.Fatalf("unexpected container names: %q, %q", n1, n2)
	}
	tag1 := uniqueDockerImageTag()
	tag2 := uniqueDockerImageTag()
	if tag1 == tag2 || !strings.HasPrefix(tag1, "evalcircuit-e2e:") {
		t.Fatalf("unexpected image tags: %q, %q", tag1, tag2)
	}
}
