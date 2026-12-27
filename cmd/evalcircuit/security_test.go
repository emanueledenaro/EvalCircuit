package main

import (
	"evalcircuit/internal/audit"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const testToken = "a-token-of-32-characters-or-more"

func protectedDashboard(t *testing.T) (http.Handler, string) {
	t.Helper()
	logPath := filepath.Join(t.TempDir(), "audit.jsonl")
	logger, err := audit.Open(logPath)
	if err != nil {
		t.Fatal(err)
	}
	return newDashboardHandler(serveConfig{
		UIDir:          t.TempDir(),
		AuthToken:      testToken,
		AuditLogger:    logger,
		AllowedHosts:   map[string]bool{"dash.test": true},
		AllowedOrigins: map[string]bool{"http://dash.test": true},
	}), logPath
}

func postRun(h http.Handler, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "http://dash.test/api/run", strings.NewReader(body))
	req.Header.Set("Origin", "http://dash.test")
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func suiteBody(name, graders string, cases int) string {
	list := make([]string, cases)
	for i := range list {
		list[i] = fmt.Sprintf(`{"id":"c%d","split":"holdout","category":"o","input":"x","expected":"a","replay":{"v":{"output":"a"}}}`, i)
	}
	return fmt.Sprintf(`{"split":"holdout","suite":{"version":1,"name":%q,"objective":"o","accuracy_floor":0,"max_regression_pp":0,"repeats":1,"workers":4,"timeout_seconds":1,"variants":[{"id":"v","provider":"replay"}],"graders":[%s],"cases":[%s]}}`, name, graders, strings.Join(list, ","))
}

// A name of a few hundred KB used to make the log unreadable, and the server refuse to start.
func TestLongNamesDoNotDamageTheAuditLog(t *testing.T) {
	h, logPath := protectedDashboard(t)
	if rec := postRun(h, testToken, suiteBody(strings.Repeat("<", 750_000), `{"id":"g","type":"exact"}`, 1)); rec.Code != http.StatusOK {
		t.Fatalf("run: %d %.200s", rec.Code, rec.Body)
	}
	if rec := postRun(h, testToken, suiteBody("next", `{"id":"g","type":"exact"}`, 1)); rec.Code != http.StatusOK {
		t.Fatalf("run: %d", rec.Code)
	}
	if _, err := audit.Open(logPath); err != nil {
		t.Fatalf("the server would not start again: %v", err)
	}
	if info, _ := os.Stat(logPath); info.Size() > 10_000 {
		t.Fatalf("two entries take %d bytes", info.Size())
	}
}

func TestAnonymousCallersCannotFillTheAuditLog(t *testing.T) {
	h, logPath := protectedDashboard(t)
	for range 500 {
		if rec := postRun(h, "", "{}"); rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401, got %d", rec.Code)
		}
	}
	res, err := audit.VerifyFile(logPath)
	if err != nil || res.Entries != anonymousLogsPerMin {
		t.Fatalf("expected %d entries, got %d (%v)", anonymousLogsPerMin, res.Entries, err)
	}
	// People with a token are always recorded.
	if rec := postRun(h, testToken, suiteBody("real", `{"id":"g","type":"exact"}`, 1)); rec.Code != http.StatusOK {
		t.Fatalf("run: %d", rec.Code)
	}
	if res, _ := audit.VerifyFile(logPath); res.Entries != anonymousLogsPerMin+1 {
		t.Fatalf("the run was not recorded: %d entries", res.Entries)
	}
}

func TestSkippedAnonymousCallersAreCounted(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "audit.jsonl")
	logger, err := audit.Open(logPath)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1000, 0)
	a := &anonymousAudit{log: logger, now: func() time.Time { return now }}
	for range anonymousLogsPerMin + 7 {
		a.deny("api.run", "unauthorized")
	}
	now = now.Add(time.Minute)
	a.deny("api.run", "unauthorized")
	b, _ := os.ReadFile(logPath)
	if !strings.Contains(string(b), `"not_recorded_before":7`) {
		t.Fatal("the skipped callers were not counted")
	}
}

// 0.7 MB with 2000 checks on 5000 cases used to take 2.6 GB of memory.
func TestRequestsCannotMultiplyTheWork(t *testing.T) {
	h, _ := protectedDashboard(t)
	graders := make([]string, 2000)
	for i := range graders {
		graders[i] = fmt.Sprintf(`{"id":"g%d","type":"contains","value":"a"}`, i)
	}
	if rec := postRun(h, testToken, suiteBody("n", strings.Join(graders, ","), 5000)); rec.Code != http.StatusBadRequest {
		t.Fatalf("2000 checks: %d", rec.Code)
	}
	// Texts of a check are copied in every trial.
	for name, grader := range map[string]string{
		"path": fmt.Sprintf(`{"id":"g","type":"field","path":"/%s"}`, strings.Repeat("a", 1_000_000)),
		"tool": fmt.Sprintf(`{"id":"g","type":"tool_calls","required_tools":["%s"]}`, strings.Repeat("a", 1_000_000)),
	} {
		if rec := postRun(h, testToken, suiteBody("n", grader, 200)); rec.Body.Len() > 1_000_000 {
			t.Errorf("%s: the answer is %d bytes", name, rec.Body.Len())
		}
	}
	if rec := postRun(h, testToken, suiteBody("n", strings.Join(graders[:100], ","), 5)); rec.Code != http.StatusOK {
		t.Fatalf("100 checks must be accepted: %d", rec.Code)
	}
}

func TestShortTokensAreRefused(t *testing.T) {
	t.Setenv("EC_SHORT", "hunter2")
	_, err := buildServeConfig("127.0.0.1:0", "", "EC_SHORT", false, nil, nil)
	if err == nil || strings.Contains(err.Error(), "hunter2") {
		t.Fatalf("expected a refusal without the token in it, got %v", err)
	}
	if _, err := BuildAuthorizer(RBACConfig{Principals: []RBACPrincipalConfig{{ID: "a", Role: RoleViewer, TokenEnv: "EC_SHORT"}}}, os.Getenv); err == nil {
		t.Fatal("rbac accepted a short token")
	}
}

func TestMCPKeysNeedAnAddress(t *testing.T) {
	args := []string{"mcp", "--allow-network", "--model", "m=1/2", "--max-budget-usd", "1", "--allow-host", "a.example", "--bind-key", "KEY=KEY"}
	if code := execute(args); code != 1 {
		t.Fatalf("a key for every address was accepted: exit %d", code)
	}
}

func TestOnlyAFewRunsTogether(t *testing.T) {
	h, _ := protectedDashboard(t)
	graders := make([]string, 100)
	for i := range graders {
		graders[i] = fmt.Sprintf(`{"id":"g%d","type":"contains","value":"a"}`, i)
	}
	body := suiteBody("n", strings.Join(graders, ","), 3000)
	const callers = 16
	codes := make(chan int, callers)
	for range callers {
		go func() { codes <- postRun(h, testToken, body).Code }()
	}
	seen := map[int]int{}
	for range callers {
		seen[<-codes]++
	}
	if seen[http.StatusOK] == 0 || seen[http.StatusServiceUnavailable] == 0 || seen[http.StatusOK]+seen[http.StatusServiceUnavailable] != callers {
		t.Fatalf("unexpected answers: %v", seen)
	}
	// The places are given back.
	if rec := postRun(h, testToken, suiteBody("n", graders[0], 1)); rec.Code != http.StatusOK {
		t.Fatalf("after the rush: %d", rec.Code)
	}
}

func TestSessionTellsTheRoleOnlyToItsOwner(t *testing.T) {
	ask := func(h http.Handler, header string) (int, string) {
		req := httptest.NewRequest(http.MethodGet, "http://dash.test/api/session", nil)
		if header != "" {
			req.Header.Set("Authorization", header)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code, strings.TrimSpace(rec.Body.String())
	}
	h, logPath := protectedDashboard(t)
	if code, body := ask(h, ""); code != http.StatusOK || body != `{"access":"token","can_run":false}` {
		t.Errorf("no token: %d %s", code, body)
	}
	if code, body := ask(h, "Bearer wrong-token-0123456789"); code != http.StatusUnauthorized || strings.Contains(body, "role") {
		t.Errorf("wrong token: %d %s", code, body)
	}
	if b, _ := os.ReadFile(logPath); !strings.Contains(string(b), "api.session") {
		t.Error("a wrong token left no trace")
	}
	if code, body := ask(h, "Bearer "+testToken); code != http.StatusOK || !strings.Contains(body, `"can_run":true`) {
		t.Errorf("right token: %d %s", code, body)
	}
}

func TestLargeTestsSayTheyAreLarge(t *testing.T) {
	h, _ := protectedDashboard(t)
	rec := postRun(h, testToken, `{"suite":{"name":"`+strings.Repeat("a", maxRunBytes)+`"}}`)
	if rec.Code != http.StatusRequestEntityTooLarge || !strings.Contains(rec.Body.String(), "4 MB") {
		t.Errorf("%d %s", rec.Code, rec.Body.String())
	}
}
