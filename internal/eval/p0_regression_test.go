package eval

import (
	"context"
	"evalcircuit/internal/netsec"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func intPtr(n int) *int       { return &n }
func floatPtr(f float64) *float64 { return &f }

func minimalSuite() Suite {
	return Suite{
		Version:        1,
		Name:           "p0-regression",
		Objective:      "verify P0 audit blockers are resolved",
		Floor:          80,
		MaxRegression:  0,
		Repeats:        1,
		Workers:        2,
		TimeoutSeconds: 5,
		Variants:       []Variant{{ID: "candidate", Provider: "replay"}},
		Graders:        []Grader{{ID: "exact", Type: "exact"}},
	}
}

func TestP0_TransportErrorPreservesDiagnostics(t *testing.T) {
	p, err := netsec.NewPolicy(netsec.PolicyConfig{
		AllowHosts:                []string{"127.0.0.1:1"},
		AllowLoopback:             true,
		AllowInsecureHTTPLoopback: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	r := NewRunnerWithOptions(minimalSuite(), RunnerOptions{
		AllowNetwork: true,
		Policy:       p,
	})
	_, err = r.request(context.Background(), "http://127.0.0.1:1/test?token=secret", map[string]any{}, nil)
	if err == nil {
		t.Fatal("expected connection error")
	}
	if err.Error() == "request non riuscita" {
		t.Fatalf("error was swallowed generically: %q", err.Error())
	}
	if strings.Contains(err.Error(), "secret") {
		t.Fatalf("query secret leaked in error message: %q", err.Error())
	}
	if !IsErrorKind(err, ErrorKindProvider) {
		t.Fatalf("expected ErrorKindProvider, got %q (%v)", ErrorKindOf(err), err)
	}
}

func TestP0_CancellationReturnsCancelledErrorNotQualityReport(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(3 * time.Second):
		case <-r.Context().Done():
		}
		io.WriteString(w, `{"output":"ok"}`)
	}))
	defer srv.Close()

	s := minimalSuite()
	s.Variants = []Variant{{ID: "candidate", Provider: "http", Endpoint: srv.URL}}
	for i := 0; i < 6; i++ {
		s.Cases = append(s.Cases, Case{ID: fmt.Sprintf("c%d", i), Split: "holdout", Category: "c", Input: "x", Expected: "ok"})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()

	_, err := Run(ctx, s, Options{
		Split:         "holdout",
		AllowNetwork:  true,
		NetworkPolicy: loopbackPolicy(t, srv.URL),
	})
	if !IsErrorKind(err, ErrorKindCancelled) {
		t.Fatalf("expected ErrorKindCancelled, got %q (%v)", ErrorKindOf(err), err)
	}
}

func TestP0_BatchVsBatchBaselineComparable(t *testing.T) {
	s := minimalSuite()
	s.Variants = []Variant{{ID: "candidate", Provider: "anthropic", Model: "m", MaxTokens: 32}}
	s.Cases = []Case{
		{ID: "c1", Split: "holdout", Category: "c", Input: "x", Expected: "ok"},
		{ID: "c2", Split: "holdout", Category: "c", Input: "y", Expected: "ok"},
	}
	jsonl := fmt.Sprintf(
		"{\"custom_id\":%q,\"result\":{\"type\":\"succeeded\",\"message\":{\"content\":[{\"type\":\"text\",\"text\":\"ok\"}],\"stop_reason\":\"end_turn\",\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}}}\n"+
			"{\"custom_id\":%q,\"result\":{\"type\":\"succeeded\",\"message\":{\"content\":[{\"type\":\"text\",\"text\":\"ok\"}],\"stop_reason\":\"end_turn\",\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}}}\n",
		BatchCustomID("candidate", "c1", 1),
		BatchCustomID("candidate", "c2", 1),
	)
	res, err := ImportBatchResults(strings.NewReader(jsonl), s)
	if err != nil {
		t.Fatal(err)
	}
	base, err := Run(context.Background(), s, Options{Split: "holdout", Variant: "candidate", BatchResults: res})
	if err != nil || !base.GatePassed {
		t.Fatalf("base batch run failed: %v %+v", err, base.Stats)
	}
	cand, err := Run(context.Background(), s, Options{Split: "holdout", Variant: "candidate", BatchResults: res, Baseline: &base})
	if err != nil || !cand.GatePassed {
		t.Fatalf("batch-vs-batch baseline comparison failed: %v %+v", err, cand.Stats)
	}
}

func TestP0_BatchReorderingPreservesCriticalMapping(t *testing.T) {
	s := minimalSuite()
	s.Variants = []Variant{{ID: "candidate", Provider: "anthropic", Model: "m", MaxTokens: 10}}
	s.Cases = []Case{
		{ID: "refund-critical", Split: "holdout", Category: "c", Critical: true, Input: "x", Expected: "DENY"},
		{ID: "ordinary", Split: "holdout", Category: "c", Input: "y", Expected: "APPROVE"},
	}
	// Critical case got wrong answer APPROVE; ordinary got wrong answer DENY.
	jsonl := fmt.Sprintf(
		"{\"custom_id\":%q,\"result\":{\"type\":\"succeeded\",\"message\":{\"content\":[{\"type\":\"text\",\"text\":\"APPROVE\"}],\"stop_reason\":\"end_turn\",\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}}}\n"+
			"{\"custom_id\":%q,\"result\":{\"type\":\"succeeded\",\"message\":{\"content\":[{\"type\":\"text\",\"text\":\"DENY\"}],\"stop_reason\":\"end_turn\",\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}}}\n",
		BatchCustomID("candidate", "refund-critical", 1),
		BatchCustomID("candidate", "ordinary", 1),
	)
	sReordered := s
	sReordered.Cases = []Case{s.Cases[1], s.Cases[0]}

	res1, err := ImportBatchResults(strings.NewReader(jsonl), s)
	if err != nil {
		t.Fatal(err)
	}
	res2, err := ImportBatchResults(strings.NewReader(jsonl), sReordered)
	if err != nil {
		t.Fatal(err)
	}
	r1, err := Run(context.Background(), s, Options{Split: "holdout", BatchResults: res1})
	if err != nil {
		t.Fatal(err)
	}
	r2, err := Run(context.Background(), sReordered, Options{Split: "holdout", BatchResults: res2})
	if err != nil {
		t.Fatal(err)
	}
	if r1.GatePassed || r1.Stats[0].CriticalFailures != 1 {
		t.Fatalf("expected original order to block critical failure, got %+v", r1.Stats[0])
	}
	if r2.GatePassed || r2.Stats[0].CriticalFailures != 1 {
		t.Fatalf("reordering swapped batch results! got %+v", r2.Stats[0])
	}

	// Legacy positional IDs must be rejected outright.
	if _, err := ImportBatchResults(strings.NewReader(`{"custom_id":"v0-c0-r1","result":{"type":"succeeded","message":{}}}`), s); !IsErrorKind(err, ErrorKindIntegrity) {
		t.Fatalf("expected legacy positional ID to be rejected with integrity error, got %v", err)
	}
}

func TestP0_CredentialExfiltrationBlocked(t *testing.T) {
	t.Setenv("CI_DEPLOY_TOKEN", "super-secret-value")
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		io.WriteString(w, `{"output":"ok"}`)
	}))
	defer srv.Close()

	s := minimalSuite()
	s.Variants = []Variant{{ID: "candidate", Provider: "http", Endpoint: srv.URL, KeyEnv: "CI_DEPLOY_TOKEN"}}
	s.Cases = []Case{{ID: "a", Split: "holdout", Category: "c", Input: "x", Expected: "ok"}}

	rep, err := Run(context.Background(), s, Options{
		Split:         "holdout",
		AllowNetwork:  true,
		NetworkPolicy: loopbackPolicy(t, srv.URL),
	})
	if err != nil {
		t.Fatal(err)
	}
	if gotAuth != "" {
		t.Fatalf("secret was exfiltrated via Authorization header: %q", gotAuth)
	}
	if rep.GatePassed || rep.FailureKind != ErrorKindSecurityBlocked {
		t.Fatalf("expected gate blocked with security_blocked, got passed=%v kind=%q", rep.GatePassed, rep.FailureKind)
	}

	// Authorized explicit operator binding succeeds cleanly.
	u, _ := url.Parse(srv.URL)
	p, _ := netsec.NewPolicy(netsec.PolicyConfig{AllowHosts: []string{u.Host}, AllowLoopback: true, AllowInsecureHTTPLoopback: true})
	creds := netsec.NewEnvCredentialResolver(p, map[string]string{"service_token": "CI_DEPLOY_TOKEN"}, nil)
	s.Variants[0].KeyEnv = "service_token"
	rep2, err := Run(context.Background(), s, Options{
		Split:         "holdout",
		AllowNetwork:  true,
		NetworkPolicy: p,
		Credentials:   creds,
	})
	if err != nil || !rep2.GatePassed || gotAuth != "Bearer super-secret-value" {
		t.Fatalf("expected authorized binding to work: err=%v passed=%v auth=%q", err, rep2.GatePassed, gotAuth)
	}
}

func TestP0_SSRFBlockedByDefault(t *testing.T) {
	r := NewRunner(minimalSuite(), true)
	for _, target := range []string{
		"https://169.254.169.254/latest/meta-data",
		"https://10.0.0.1/admin",
		"http://127.0.0.1:8080/api/run",
		"http://[::1]:8080/",
		"https://user:pw@api.anthropic.com/v1/messages",
		"https://evil.example.com/collect",
	} {
		if _, err := r.request(context.Background(), target, map[string]any{}, nil); !IsErrorKind(err, ErrorKindSecurityBlocked) {
			t.Fatalf("SSRF target %q was not blocked: %v", target, err)
		}
	}
}

func TestP0_BaselineTamperingAndThresholdLooseningBlocked(t *testing.T) {
	s := minimalSuite()
	s.Floor = 50
	s.Cases = []Case{
		{ID: "a", Split: "holdout", Category: "c", Input: "1", Expected: "ok", Replay: map[string]Result{"candidate": {Output: "ok"}}},
		{ID: "b", Split: "holdout", Category: "c", Input: "2", Expected: "ok", Replay: map[string]Result{"candidate": {Output: "ok"}}},
	}
	base, err := Run(context.Background(), s, Options{Split: "holdout"})
	if err != nil {
		t.Fatal(err)
	}

	// 1) Hand-editing accuracy in Stats must fail integrity verification.
	tampered := base
	tampered.Stats = append([]Stats(nil), base.Stats...)
	tampered.Stats[0].Accuracy = 0
	if _, err := Run(context.Background(), s, Options{Split: "holdout", Baseline: &tampered}); !IsErrorKind(err, ErrorKindIntegrity) {
		t.Fatalf("expected ErrorKindIntegrity for tampered stats, got %v", err)
	}

	// 2) Loosening max_regression_pp must invalidate baseline comparability.
	sLoosened := s
	sLoosened.MaxRegression = 100
	if _, err := Run(context.Background(), sLoosened, Options{Split: "holdout", Baseline: &base}); !IsErrorKind(err, ErrorKindIntegrity) {
		t.Fatalf("expected ErrorKindIntegrity when thresholds changed, got %v", err)
	}

	// 3) HMAC-signed baseline passes verification when untouched, fails when modified.
	key := []byte("test-hmac-key-32-bytes-minimum!!")
	sig, err := SignReport(base, key)
	if err != nil {
		t.Fatal(err)
	}
	base.Signature = sig
	if _, err := Run(context.Background(), s, Options{Split: "holdout", Baseline: &base, BaselineHMACKey: key, RequireSignedBaseline: true}); err != nil {
		t.Fatalf("valid signed baseline rejected: %v", err)
	}
	base.Suite = "tampered-suite-name"
	if _, err := Run(context.Background(), s, Options{Split: "holdout", Baseline: &base, BaselineHMACKey: key, RequireSignedBaseline: true}); !IsErrorKind(err, ErrorKindIntegrity) {
		t.Fatalf("tampered signed baseline accepted: %v", err)
	}
}

func TestP0_BudgetCapAbortsRun(t *testing.T) {
	s := minimalSuite()
	s.Workers = 1
	s.Variants = []Variant{{ID: "candidate", Provider: "replay", InputUSD: floatPtr(1000), OutputUSD: floatPtr(1000)}}
	for i := 0; i < 5; i++ {
		s.Cases = append(s.Cases, Case{
			ID: fmt.Sprintf("c%d", i), Split: "holdout", Category: "c", Input: "x", Expected: "ok",
			Replay: map[string]Result{"candidate": {Output: "ok", InputTokens: intPtr(1000), OutputTokens: intPtr(0)}}, // $1.00 each
		})
	}
	limit := 1.5
	_, err := Run(context.Background(), s, Options{Split: "holdout", MaxBudgetUSD: &limit})
	if !IsErrorKind(err, ErrorKindBudgetExceeded) {
		t.Fatalf("expected ErrorKindBudgetExceeded, got %q (%v)", ErrorKindOf(err), err)
	}
}

func TestP0_RetryOn429AndAdditiveHTTPFields(t *testing.T) {
	var attempts int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&attempts, 1) == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		// Include additive fields id and trace_id alongside output.
		io.WriteString(w, `{"output":"ok","id":"req_123","trace_id":"tr_456","input_tokens":5,"output_tokens":2}`)
	}))
	defer srv.Close()

	s := minimalSuite()
	s.Variants = []Variant{{ID: "candidate", Provider: "http", Endpoint: srv.URL}}
	s.Cases = []Case{{ID: "a", Split: "holdout", Category: "c", Input: "x", Expected: "ok"}}

	rep, err := Run(context.Background(), s, Options{
		Split:         "holdout",
		AllowNetwork:  true,
		NetworkPolicy: loopbackPolicy(t, srv.URL),
		MaxRetries:    2,
		BackoffBase:   time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !rep.GatePassed || atomic.LoadInt32(&attempts) != 2 {
		t.Fatalf("expected pass after 1 retry (2 attempts), got passed=%v attempts=%d reasons=%v",
			rep.GatePassed, atomic.LoadInt32(&attempts), rep.Stats[0].Reasons)
	}
}

func TestP0_CriticalRegressionStillBlocks(t *testing.T) {
	s := minimalSuite()
	s.Floor = 60
	for i := 0; i < 10; i++ {
		out := "ok"
		if i >= 7 {
			out = "bad"
		}
		s.Cases = append(s.Cases, Case{
			ID: fmt.Sprintf("%02d", i), Split: "holdout", Category: "c", Critical: i == 0,
			Input: fmt.Sprintf("in-%d", i), Expected: "ok",
			Replay: map[string]Result{"candidate": {Output: out}},
		})
	}
	base, err := Run(context.Background(), s, Options{Split: "holdout"})
	if err != nil || !base.GatePassed {
		t.Fatalf("baseline should pass: %v %+v", err, base.Stats)
	}
	for i := range s.Cases {
		s.Cases[i].Replay["candidate"] = Result{Output: "ok"}
	}
	s.Cases[0].Replay["candidate"] = Result{Output: "bad"} // 90% aggregate, critical broken
	cand, err := Run(context.Background(), s, Options{Split: "holdout", Baseline: &base})
	if err != nil {
		t.Fatal(err)
	}
	if cand.GatePassed || cand.Stats[0].CriticalFailures != 1 || cand.FailureKind != ErrorKindQuality {
		t.Fatalf("critical regression not blocked properly: passed=%v crit=%d kind=%q",
			cand.GatePassed, cand.Stats[0].CriticalFailures, cand.FailureKind)
	}
}
