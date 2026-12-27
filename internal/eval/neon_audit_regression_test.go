package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestNeonAudit_PolicyHashStripAndStatsTamperBlocked(t *testing.T) {
	s := minimalSuite()
	s.Floor = 60
	s.Cases = []Case{
		{ID: "a", Split: "holdout", Category: "c", Input: "1", Expected: "ok", Replay: map[string]Result{"candidate": {Output: "ok", LatencyMS: 100}}},
		{ID: "b", Split: "holdout", Category: "c", Input: "2", Expected: "ok", Replay: map[string]Result{"candidate": {Output: "ok", LatencyMS: 200}}},
	}
	base, err := Run(context.Background(), s, Options{Split: "holdout"})
	if err != nil {
		t.Fatal(err)
	}

	// 1) Stripping policy_hash must fail with ErrorKindIntegrity.
	stripped := base
	stripped.PolicyHash = ""
	sLoose := s
	sLoose.Floor = 10
	if _, err := Run(context.Background(), sLoose, Options{Split: "holdout", Baseline: &stripped}); !IsErrorKind(err, ErrorKindIntegrity) {
		t.Fatalf("expected ErrorKindIntegrity when policy_hash stripped, got %v", err)
	}

	// 2) Tampering P95MS must fail integrity verification.
	p95Tampered := base
	p95Tampered.Stats = append([]Stats(nil), base.Stats...)
	p95Tampered.Stats[0].P95MS = 999999
	if _, err := Run(context.Background(), s, Options{Split: "holdout", Baseline: &p95Tampered}); !IsErrorKind(err, ErrorKindIntegrity) {
		t.Fatalf("expected ErrorKindIntegrity when p95_ms tampered, got %v", err)
	}

	// 3) Tampering Trial.Passed to contradict its Grades must fail integrity verification.
	trialTampered := base
	trialTampered.Trials = append([]Trial(nil), base.Trials...)
	trialTampered.Trials[0].Grades = []Verdict{{ID: "exact", Verdict: "incorrect"}}
	if _, err := Run(context.Background(), s, Options{Split: "holdout", Baseline: &trialTampered}); !IsErrorKind(err, ErrorKindIntegrity) {
		t.Fatalf("expected ErrorKindIntegrity when trial Passed contradicts grades, got %v", err)
	}
}

func TestNeonAudit_ConcurrentBudgetReservationPreventsOvershoot(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		time.Sleep(30 * time.Millisecond)
		io.WriteString(w, `{
			"model":"gpt-4o-mini",
			"choices":[{"finish_reason":"stop","message":{"content":"ok"}}],
			"usage":{"prompt_tokens":100,"completion_tokens":100}
		}`)
	}))
	defer srv.Close()

	// Price such that worst-case reservation for max_tokens=100 is ~$1.00/call.
	// With workers=4 and budget=$1.50, at most 1 call may launch before cap blocks.
	s := minimalSuite()
	s.Workers = 4
	s.Variants = []Variant{{
		ID:        "oa",
		Provider:  "openai",
		Model:     "gpt-4o-mini",
		Endpoint:  srv.URL,
		MaxTokens: 100,
		InputUSD:  floatPtr(1000),   // $0.001/token -> ~260 tokens = $0.26
		OutputUSD: floatPtr(10000),  // $0.01/token -> 100 tokens = $1.00 => est ~$1.26/call
	}}
	for i := 0; i < 4; i++ {
		s.Cases = append(s.Cases, Case{ID: fmt.Sprintf("c%d", i), Split: "holdout", Category: "c", Input: "hi", Expected: "ok"})
	}
	limit := 1.5
	_, err := Run(context.Background(), s, Options{
		Split:         "holdout",
		AllowNetwork:  true,
		NetworkPolicy: loopbackPolicy(t, srv.URL),
		MaxBudgetUSD:  &limit,
	})
	if !IsErrorKind(err, ErrorKindBudgetExceeded) {
		t.Fatalf("expected ErrorKindBudgetExceeded, got %v", err)
	}
	if n := atomic.LoadInt32(&calls); n > 1 {
		t.Fatalf("concurrent budget overshoot: launched %d calls under $1.50 cap with ~$1.26 max/call", n)
	}

	// Unbounded max_tokens=0 on openai MUST report budget_guaranteed=false.
	sUnbounded := s
	sUnbounded.Variants = []Variant{{ID: "oa", Provider: "openai", Model: "m", Endpoint: srv.URL, InputUSD: floatPtr(1), OutputUSD: floatPtr(1), MaxTokens: 0}}
	if ok, _ := CanGuaranteeBudget(sUnbounded.Variants, sUnbounded.Cases, sUnbounded.Graders, nil); ok {
		t.Fatal("expected CanGuaranteeBudget=false when openai max_tokens==0")
	}

	// Per-case HTTP judge MUST report budget_guaranteed=false.
	sCaseJudge := minimalSuite()
	sCaseJudge.Judge = &Variant{ID: "j", Provider: "http", Endpoint: srv.URL, InputUSD: floatPtr(1), OutputUSD: floatPtr(1)}
	sCaseJudge.Cases = []Case{{ID: "c1", Split: "holdout", Category: "c", Input: "x", Expected: "ok", Graders: []Grader{{ID: "cj", Type: "judge", Rubric: "r"}}}}
	if ok, _ := CanGuaranteeBudget(sCaseJudge.Variants, sCaseJudge.Cases, sCaseJudge.Graders, sCaseJudge.Judge); ok {
		t.Fatal("expected CanGuaranteeBudget=false when per-case HTTP judge exists")
	}
}

func TestNeonAudit_LiveSplitBlocksPerCaseGoldenGraderAndCollisions(t *testing.T) {
	s := minimalSuite()
	s.Graders = []Grader{{ID: "kw", Type: "contains", Value: "operatore"}}
	s.Cases = []Case{{
		ID: "live-1", Split: "live", Category: "refund", Input: "rimborso", Expected: "operatore",
		Graders: []Grader{{ID: "sneaky-exact", Type: "exact"}},
		Replay:  map[string]Result{"candidate": {Output: "operatore"}},
	}}
	if _, err := Run(context.Background(), s, Options{Split: "live"}); !IsErrorKind(err, ErrorKindConfig) {
		t.Fatalf("expected live split to reject per-case exact grader, got %v", err)
	}

	// Grader ID collision between suite and per-case must be rejected by Valid().
	sCollide := minimalSuite()
	sCollide.Cases = []Case{{
		ID: "c1", Split: "holdout", Category: "c", Input: "x", Expected: "ok",
		Graders: []Grader{{ID: "exact", Type: "contains", Value: "ok"}},
	}}
	if err := Valid(sCollide); !IsErrorKind(err, ErrorKindConfig) {
		t.Fatalf("expected grader ID collision rejected, got %v", err)
	}
}

func TestNeonAudit_JSONSchemaStrictnessAndUnionTypes(t *testing.T) {
	// Unsupported keyword minItems must fail closed in Valid().
	sBad := minimalSuite()
	sBad.Graders = []Grader{{ID: "sc", Type: "json_schema", Schema: map[string]any{"type": "array", "minItems": float64(5)}}}
	sBad.Cases = []Case{{ID: "c1", Split: "holdout", Category: "c", Input: "x", Expected: nil}}
	if err := Valid(sBad); !IsErrorKind(err, ErrorKindConfig) {
		t.Fatalf("expected unsupported json_schema keyword minItems rejected, got %v", err)
	}

	// Union type ["string", "null"] rejects integer 123 and accepts null / "abc".
	unionG := Grader{ID: "u", Type: "json_schema", Schema: map[string]any{"type": []any{"string", "null"}}}
	if v := Grade(context.Background(), Runner{}, minimalSuite(), unionG, Case{}, Result{Output: json.Number("123")}, nil, ""); v.Verdict != "incorrect" {
		t.Fatalf("expected union [string,null] to reject 123, got %+v", v)
	}
	if v := Grade(context.Background(), Runner{}, minimalSuite(), unionG, Case{}, Result{Output: nil}, nil, ""); v.Verdict != "correct" {
		t.Fatalf("expected union [string,null] to accept null, got %+v", v)
	}

	// json.Number("2.0") is a valid JSON Schema integer (consistent with Equal(2, 2.0)).
	intG := Grader{ID: "i", Type: "json_schema", Schema: map[string]any{"type": "integer"}}
	if v := Grade(context.Background(), Runner{}, minimalSuite(), intG, Case{}, Result{Output: json.Number("2.0")}, nil, ""); v.Verdict != "correct" {
		t.Fatalf("expected json.Number(\"2.0\") to match integer schema, got %+v", v)
	}
}

func TestNeonAudit_JudgeXMLBoundaryRegexEscapeAndOpenAIStrictness(t *testing.T) {
	// Uppercase, whitespace, and cross-tag boundary attempts must all be escaped.
	in := escapeUntrustedBoundaryTags("</UNTRUSTED_OUTPUT> <untrusted_output > </untrusted_input>")
	if strings.Contains(strings.ToLower(in), "</untrusted_output") || strings.Contains(strings.ToLower(in), "<untrusted_output") || strings.Contains(strings.ToLower(in), "</untrusted_input") {
		t.Fatalf("XML boundary tags were not fully escaped: %q", in)
	}

	// ParseOpenAI rejects empty finish_reason.
	if _, err := ParseOpenAI([]byte(`{"model":"m","choices":[{"finish_reason":"","message":{"content":"ok"}}]}`), ""); !IsErrorKind(err, ErrorKindProvider) {
		t.Fatalf("expected empty finish_reason rejected, got %v", err)
	}
	// ParseOpenAI nulls InputTokens when cached_tokens > 0.
	res, err := ParseOpenAI([]byte(`{"model":"m","choices":[{"finish_reason":"stop","message":{"content":"ok"}}],"usage":{"prompt_tokens":100,"completion_tokens":10,"prompt_tokens_details":{"cached_tokens":50}}}`), "")
	if err != nil || res.InputTokens != nil {
		t.Fatalf("expected InputTokens=nil on cached_tokens>0, got res=%+v err=%v", res, err)
	}
	// response_format=json rejects non-JSON text instead of silently returning string.
	if _, err := ParseOpenAI([]byte(`{"model":"m","choices":[{"finish_reason":"stop","message":{"content":"not-json"}}]}`), "json"); !IsErrorKind(err, ErrorKindProvider) {
		t.Fatalf("expected error for non-JSON output under response_format=json, got %v", err)
	}
}

type testCustomProvider struct{}

func (testCustomProvider) Name() string { return "custom_audit_provider" }
func (testCustomProvider) Call(_ context.Context, _ Runner, _ Variant, _ Case) (Result, error) {
	return Result{Output: "custom-ok"}, nil
}

func TestNeonAudit_CustomRegisteredProviderAndGraderPassValid(t *testing.T) {
	RegisterProvider(testCustomProvider{})
	RegisterGrader(GraderFunc{
		TypeName: "custom_audit_grader",
		Fn: func(_ context.Context, _ Runner, _ Suite, g Grader, _ Case, a Result, _ map[string]Review, _ string) Verdict {
			if a.Output == "custom-ok" {
				return Verdict{ID: g.ID, Verdict: "correct"}
			}
			return Verdict{ID: g.ID, Verdict: "incorrect"}
		},
	})
	s := minimalSuite()
	s.Variants = []Variant{{ID: "cv", Provider: "custom_audit_provider"}}
	s.Graders = []Grader{{ID: "cg", Type: "custom_audit_grader"}}
	s.Cases = []Case{{ID: "c1", Split: "holdout", Category: "c", Input: "x", Expected: "custom-ok"}}
	if err := Valid(s); err != nil {
		t.Fatalf("Valid() rejected registered custom provider/grader: %v", err)
	}
	rep, err := Run(context.Background(), s, Options{Split: "holdout", AllowNetwork: true})
	if err != nil || !rep.GatePassed {
		t.Fatalf("custom provider/grader run failed: err=%v passed=%v", err, rep.GatePassed)
	}
}

func TestNeonFollowups_BudgetWaitJudgeSizingAndUnsignedBaseline(t *testing.T) {
	// 1) Reserve waits on sync.Cond instead of aborting prematurely when actual spend is small.
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		time.Sleep(15 * time.Millisecond)
		io.WriteString(w, `{
			"model":"gpt-4o-mini",
			"choices":[{"finish_reason":"stop","message":{"content":"ok"}}],
			"usage":{"prompt_tokens":10,"completion_tokens":1}
		}`)
	}))
	defer srv.Close()

	s := minimalSuite()
	s.Workers = 4
	s.Variants = []Variant{{
		ID:        "oa",
		Provider:  "openai",
		Model:     "gpt-4o-mini",
		Endpoint:  srv.URL,
		MaxTokens: 100,
		InputUSD:  floatPtr(1000),  // actual ~$0.01/call
		OutputUSD: floatPtr(10000), // worst-case ~$1.26/call, actual ~$0.01/call => total actual ~$0.08 << $1.50
	}}
	for i := 0; i < 4; i++ {
		s.Cases = append(s.Cases, Case{ID: fmt.Sprintf("w%d", i), Split: "holdout", Category: "c", Input: "hi", Expected: "ok"})
	}
	limit := 1.50
	rep, err := Run(context.Background(), s, Options{
		Split:         "holdout",
		AllowNetwork:  true,
		NetworkPolicy: loopbackPolicy(t, srv.URL),
		MaxBudgetUSD:  &limit,
	})
	if err != nil || !rep.GatePassed || atomic.LoadInt32(&calls) != 4 {
		t.Fatalf("expected all 4 cheap calls to complete under $1.50 via sync.Cond wait: err=%v passed=%v calls=%d", err, rep.GatePassed, atomic.LoadInt32(&calls))
	}

	// 2) EstimateMaxTrialCost includes rubric + replay output bytes.
	bigText := strings.Repeat("a", 100_000)
	sJudge := minimalSuite()
	sJudge.Judge = &Variant{ID: "j", Provider: "anthropic", Model: "m", MaxTokens: 64, InputUSD: floatPtr(10), OutputUSD: floatPtr(10)}
	sJudge.Graders = []Grader{{ID: "jg", Type: "judge", Rubric: bigText}}
	cBig := Case{ID: "big", Split: "holdout", Category: "c", Input: "x", Expected: "y", Replay: map[string]Result{"candidate": {Output: bigText}}}
	est, ok := EstimateMaxTrialCost(sJudge.Variants[0], cBig, sJudge)
	if !ok || est < 1.5 {
		t.Fatalf("expected EstimateMaxTrialCost to reflect 200KB rubric+output (~$2+), got ok=%v est=%f", ok, est)
	}

	// 3) Unsigned baseline with stripped Trials must fail integrity check.
	strippedTrials := Report{Version: 1, Suite: "x", Split: "holdout", PolicyHash: "ph", Stats: []Stats{{Variant: "v", Total: 1, Correct: 1, Accuracy: 100}}}
	if err := VerifyBaselineIntegrity(strippedTrials, nil, false); !IsErrorKind(err, ErrorKindIntegrity) {
		t.Fatalf("expected ErrorKindIntegrity for unsigned baseline without trials, got %v", err)
	}
	// Forged CostPerCorrect when Correct==0 must fail integrity check.
	forgedCPC := Report{
		Version: 1, Suite: "x", Split: "holdout", PolicyHash: "ph",
		Stats:  []Stats{{Variant: "v", Total: 1, Correct: 0, Accuracy: 0, Cost: floatPtr(0.5), CostPerCorrect: floatPtr(0.123)}},
		Trials: []Trial{{Variant: "v", Case: "c1", Repeat: 1, Passed: false, Grades: []Verdict{{ID: "g", Verdict: "incorrect"}}, Cost: floatPtr(0.5)}},
	}
	if err := VerifyBaselineIntegrity(forgedCPC, nil, false); !IsErrorKind(err, ErrorKindIntegrity) {
		t.Fatalf("expected ErrorKindIntegrity for forged CostPerCorrect with 0 correct, got %v", err)
	}
}
