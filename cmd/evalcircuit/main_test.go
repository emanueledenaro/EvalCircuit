package main

import (
	"bytes"
	"evalcircuit/internal/eval"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLI_ValidateAndRunExitCodes(t *testing.T) {
	if code := execute([]string{"validate", "--config", "../../examples/orders.json"}); code != 0 {
		t.Fatalf("expected exit 0 for valid suite, got %d", code)
	}
	// Default orders.json has failing baseline -> pure quality gate exit 2.
	outPath := filepath.Join(t.TempDir(), "report.json")
	if code := execute([]string{"run", "--config", "../../examples/orders.json", "--split", "holdout", "--out", outPath}); code != 2 {
		t.Fatalf("expected exit 2 for quality failure, got %d", code)
	}
	// Passing candidate -> exit 0.
	candPath := filepath.Join(t.TempDir(), "cand.json")
	if code := execute([]string{"run", "--config", "../../examples/orders.json", "--split", "holdout", "--variant", "candidate", "--out", candPath}); code != 0 {
		t.Fatalf("expected exit 0 for passing candidate, got %d", code)
	}
	// --require-real rejects replay -> exit 1.
	if code := execute([]string{"run", "--config", "../../examples/orders.json", "--split", "holdout", "--variant", "candidate", "--baseline", candPath, "--require-real", "--allow-network"}); code != 1 {
		t.Fatalf("expected exit 1 for --require-real with replay, got %d", code)
	}
	// Unsupported command -> exit 1.
	if code := execute([]string{"nonexistent"}); code != 1 {
		t.Fatalf("expected exit 1 for unknown command, got %d", code)
	}
	// Unknown flag on subcommand -> exit 1.
	if code := execute([]string{"validate", "--allow-network"}); code != 1 {
		t.Fatalf("expected exit 1 for foreign flag on validate, got %d", code)
	}
}

func TestCLI_SignedReportAndBaselineVerification(t *testing.T) {
	t.Setenv("EC_TEST_SIGN_KEY", "super-secret-signing-key-32-bytes")
	dir := t.TempDir()
	basePath := filepath.Join(dir, "base.json")
	if code := execute([]string{
		"run", "--config", "../../examples/orders.json", "--split", "holdout",
		"--variant", "candidate", "--sign-key-env", "EC_TEST_SIGN_KEY", "--out", basePath,
	}); code != 0 {
		t.Fatalf("signed baseline run failed: %d", code)
	}
	if code := execute([]string{
		"run", "--config", "../../examples/orders.json", "--split", "holdout",
		"--variant", "candidate", "--baseline", basePath,
		"--baseline-key-env", "EC_TEST_SIGN_KEY", "--require-signed-baseline", "--out", filepath.Join(dir, "next.json"),
	}); code != 0 {
		t.Fatalf("signed baseline verify failed: %d", code)
	}
	// Wrong key fails closed with exit 1.
	t.Setenv("EC_WRONG_KEY", "different-signing-key-32-bytes!!")
	if code := execute([]string{
		"run", "--config", "../../examples/orders.json", "--split", "holdout",
		"--variant", "candidate", "--baseline", basePath,
		"--baseline-key-env", "EC_WRONG_KEY", "--require-signed-baseline",
	}); code != 1 {
		t.Fatalf("expected exit 1 for wrong baseline key, got %d", code)
	}
}

func TestServeConfigAndHardenedDashboard(t *testing.T) {
	// Non-loopback bind without auth token fails closed unless explicitly opted in.
	if _, err := buildServeConfig("0.0.0.0:8080", "ui/dist", "", false, nil, nil); err == nil {
		t.Fatal("expected refusal to bind 0.0.0.0 without auth")
	}
	if _, err := buildServeConfig("0.0.0.0:8080", "ui/dist", "", true, nil, nil); err != nil {
		t.Fatalf("expected explicit unauthenticated bind opt-in to succeed: %v", err)
	}
	t.Setenv("EC_DASH_TOKEN", "tok-123-long-enough")
	cfg, err := buildServeConfig("127.0.0.1:8080", t.TempDir(), "EC_DASH_TOKEN", false, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	h := newDashboardHandler(cfg)

	// /healthz returns 200.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/healthz", nil)
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("X-Frame-Options") != "DENY" || rec.Header().Get("Content-Security-Policy") == "" {
		t.Fatalf("unexpected /healthz response: code=%d headers=%v", rec.Code, rec.Header())
	}

	// Host localhost:8080 allowed on loopback.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "http://localhost:8080/healthz", nil)
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for localhost:8080, got %d", rec.Code)
	}

	// Disallowed Host rejected with 403.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "http://evil.example.com/", nil)
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for evil host, got %d", rec.Code)
	}

	// /api/run rejects bad Origin, missing Bearer token, and text/plain Content-Type.
	suiteRaw, err := os.ReadFile("../../examples/orders.json")
	if err != nil {
		t.Fatal(err)
	}
	body := `{"suite":` + string(suiteRaw) + `,"split":"holdout"}`

	for _, tc := range []struct {
		name   string
		origin string
		auth   string
		ct     string
		want   int
	}{
		{"evil origin", "http://evil.example.com", "Bearer tok-123-long-enough", "application/json", http.StatusForbidden},
		{"missing auth", "http://127.0.0.1:8080", "", "application/json", http.StatusUnauthorized},
		{"raw token without Bearer prefix", "http://127.0.0.1:8080", "tok-123-long-enough", "application/json", http.StatusUnauthorized},
		{"text/plain", "http://127.0.0.1:8080", "Bearer tok-123-long-enough", "text/plain", http.StatusUnsupportedMediaType},
		{"valid request", "http://127.0.0.1:8080", "Bearer tok-123-long-enough", "application/json", http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/run", bytes.NewBufferString(body))
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			if tc.auth != "" {
				req.Header.Set("Authorization", tc.auth)
			}
			req.Header.Set("Content-Type", tc.ct)
			h.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("%s: got %d (%s), want %d", tc.name, rec.Code, strings.TrimSpace(rec.Body.String()), tc.want)
			}
		})
	}

	// Directory listing without index.html must return 404.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/", nil)
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for directory without index.html, got %d", rec.Code)
	}
}

func TestCLI_CalibrateAndBatchSubcommands(t *testing.T) {
	dir := t.TempDir()
	repPath := filepath.Join(dir, "rep.json")
	revPath := filepath.Join(dir, "rev.json")
	calPath := filepath.Join(dir, "cal.json")

	rep := eval.Report{
		Version: 1, Suite: "s", Split: "holdout",
		Trials: []eval.Trial{
			{Variant: "v", Case: "c1", Repeat: 1, OutputHash: "h1", Grades: []eval.Verdict{{ID: "j", Verdict: "correct"}}},
			{Variant: "v", Case: "c2", Repeat: 1, OutputHash: "h2", Grades: []eval.Verdict{{ID: "j", Verdict: "incorrect"}}},
		},
	}
	revs := map[string]eval.Review{
		"v/c1/1/j": {Hash: "h1", Verdict: "correct"},
		"v/c2/1/j": {Hash: "h2", Verdict: "incorrect"},
	}
	if err := writeJSONFile(repPath, rep); err != nil {
		t.Fatal(err)
	}
	if err := writeJSONFile(revPath, revs); err != nil {
		t.Fatal(err)
	}
	if code := execute([]string{"calibrate", "--report", repPath, "--judge", "j", "--reviews", revPath, "--out", calPath}); code != 0 {
		t.Fatalf("calibrate failed: %d", code)
	}
	// Missing required flags -> exit 1.
	if code := execute([]string{"calibrate"}); code != 1 {
		t.Fatalf("expected exit 1 for missing calibrate flags, got %d", code)
	}
	// Batch on replay-only suite -> exit 1.
	if code := execute([]string{"batch", "--config", "../../examples/orders.json", "--split", "holdout"}); code != 1 {
		t.Fatalf("expected exit 1 for replay batch export, got %d", code)
	}
}

func TestCLI_StoreOTelHistoryDriftAndCheckDataset(t *testing.T) {
	dir := t.TempDir()
	storeDir := filepath.Join(dir, "store")
	otelPath := filepath.Join(dir, "otel.json")
	if code := execute([]string{"check-dataset", "--config", "../../examples/orders.json"}); code != 0 {
		t.Fatalf("check-dataset failed: %d", code)
	}
	// Run twice into the same store directory so drift has >=2 entries.
	for i := 0; i < 2; i++ {
		if code := execute([]string{
			"run", "--config", "../../examples/orders.json", "--split", "holdout",
			"--variant", "candidate", "--store-dir", storeDir, "--otel-out", otelPath,
			"--out", filepath.Join(dir, "r.json"),
		}); code != 0 {
			t.Fatalf("run %d with store/otel failed: %d", i, code)
		}
	}
	if _, err := os.Stat(otelPath); err != nil {
		t.Fatalf("expected OTLP export file: %v", err)
	}
	histPath := filepath.Join(dir, "history.json")
	if code := execute([]string{"history", "--store-dir", storeDir, "--out", histPath}); code != 0 {
		t.Fatalf("history failed: %d", code)
	}
	if code := execute([]string{"drift", "--store-dir", storeDir, "--variant", "candidate", "--out", filepath.Join(dir, "drift.json")}); code != 0 {
		t.Fatalf("expected no drift across identical runs, got %d", code)
	}
}
