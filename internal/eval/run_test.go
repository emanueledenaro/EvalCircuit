package eval

import (
	"context"
	"encoding/json"
	"evalcircuit/internal/netsec"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
)

func loopbackPolicy(t *testing.T, rawURL string) netsec.NetworkPolicy {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("parse test server URL %q: %v", rawURL, err)
	}
	p, err := netsec.NewPolicy(netsec.PolicyConfig{
		AllowHosts:                []string{u.Host},
		AllowLoopback:             true,
		AllowInsecureHTTPLoopback: true,
	})
	if err != nil {
		t.Fatalf("build loopback policy: %v", err)
	}
	return p
}

func fixture(t *testing.T) Suite {
	t.Helper()
	f, e := os.Open("../../examples/orders.json")
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	var s Suite
	if e := Decode(f, &s); e != nil {
		t.Fatal(e)
	}
	return s
}

func TestGate(t *testing.T) {
	s := fixture(t)
	r, e := Run(context.Background(), s, Options{Split: "holdout"})
	if e != nil {
		t.Fatal(e)
	}
	if r.GatePassed || len(r.Stats) != 2 || r.Stats[0].Accuracy != 50 || r.Stats[1].Accuracy != 100 || !r.Stats[1].Passed || r.Recommended != "candidate" {
		t.Fatalf("unexpected report %+v", r.Stats)
	}
	if r.FailureKind != ErrorKindQuality {
		t.Fatalf("expected FailureKind=quality, got %q", r.FailureKind)
	}
}

func TestBaseline(t *testing.T) {
	s := fixture(t)
	a, e := Run(context.Background(), s, Options{Split: "holdout", Variant: "candidate"})
	if e != nil {
		t.Fatal(e)
	}
	s.Cases[3].Replay["candidate"] = Result{Output: map[string]any{"sku": "wrong"}}
	b, e := Run(context.Background(), s, Options{Split: "holdout", Variant: "candidate", Baseline: &a})
	if e != nil || b.GatePassed {
		t.Fatalf("regression not blocked %v %v", b, e)
	}
	s.Cases[3].Input = "changed"
	_, e = Run(context.Background(), s, Options{Split: "holdout", Baseline: &a})
	if e == nil {
		t.Fatal("different dataset not rejected")
	}
}

func TestMissingVsNull(t *testing.T) {
	r := Runner{}
	s := fixture(t)
	c := Case{Expected: map[string]any{"qty": nil}}
	g := Grader{Type: "field", Path: "/qty"}
	if Grade(context.Background(), r, s, g, c, Result{Output: map[string]any{}}, nil, "").Verdict != "incorrect" {
		t.Fatal("missing field treated as null")
	}
	if Grade(context.Background(), r, s, g, c, Result{Output: map[string]any{"qty": nil}}, nil, "").Verdict != "correct" {
		t.Fatal("null not accepted")
	}
}

func TestAPI(t *testing.T) {
	s := fixture(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var x map[string]any
		json.NewDecoder(r.Body).Decode(&x)
		if x["input"] != "hi" {
			t.Error("wrong input")
		}
		w.Write([]byte(`{"output":"ok","input_tokens":2,"output_tokens":1}`))
	}))
	defer srv.Close()
	v := Variant{ID: "v", Provider: "http", Endpoint: srv.URL}

	// Default runner fails closed on unallowlisted HTTP loopback endpoint.
	defaultRunner := NewRunner(s, true)
	if _, err := defaultRunner.Call(context.Background(), v, Case{Input: "hi"}); !IsErrorKind(err, ErrorKindSecurityBlocked) {
		t.Fatalf("expected security_blocked for unallowlisted loopback HTTP, got %v", err)
	}

	r := NewRunnerWithOptions(s, RunnerOptions{
		AllowNetwork: true,
		Policy:       loopbackPolicy(t, srv.URL),
	})
	a, e := r.Call(context.Background(), v, Case{Input: "hi"})
	if e != nil || a.Output != "ok" {
		t.Fatalf("%v %v", a, e)
	}
	r.AllowNetwork = false
	if _, e = r.Call(context.Background(), v, Case{}); e == nil {
		t.Fatal("network not blocked")
	}
}

func TestJudgeAndHuman(t *testing.T) {
	s := fixture(t)
	c := Case{Input: "data", Expected: "ok"}
	a := Result{Output: "ok"}
	g := Grader{ID: "human", Type: "human"}
	r := NewRunner(s, false)
	if Grade(context.Background(), r, s, g, c, a, nil, "k").Verdict != "unknown" {
		t.Fatal("unreviewed pass")
	}
	if Grade(context.Background(), r, s, g, c, a, map[string]Review{"k/human": {Hash: Hash(a.Output), Verdict: "correct"}}, "k").Verdict != "correct" {
		t.Fatal("review rejected")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"output":{"verdict":"correct","reason":"checked"}}`))
	}))
	defer srv.Close()
	s.Judge = &Variant{ID: "j", Provider: "http", Endpoint: srv.URL}
	g = Grader{ID: "judge", Type: "judge", Rubric: "exact meaning"}
	r = NewRunnerWithOptions(s, RunnerOptions{
		AllowNetwork: true,
		Policy:       loopbackPolicy(t, srv.URL),
	})
	if v := Grade(context.Background(), r, s, g, c, a, nil, ""); v.Verdict != "correct" {
		t.Fatalf("judge rejected: %+v", v)
	}
}

func TestAnthropicResponse(t *testing.T) {
	a, e := ParseAnthropic([]byte(`{"content":[{"type":"text","text":"{\"qty\":3}"}],"stop_reason":"end_turn","usage":{"input_tokens":2,"output_tokens":4}}`))
	if e != nil || String(a.Output) != `{"qty":3}` {
		t.Fatalf("%v %v", a, e)
	}
	if _, e = ParseAnthropic([]byte(`{"stop_reason":"max_tokens"}`)); e == nil {
		t.Fatal("truncation passed")
	}
}

func TestStrictAndBatch(t *testing.T) {
	var s Suite
	if Decode(strings.NewReader(`{"oops":1}`), &s) == nil {
		t.Fatal("invalid field accepted")
	}
	s = fixture(t)
	s.Variants[0] = Variant{ID: "baseline", Provider: "anthropic", Model: "example-model", MaxTokens: 1024}
	b, e := BatchPayload(s, "holdout", "baseline")
	if e != nil || len(b["requests"].([]map[string]any)) != 8 {
		t.Fatalf("%v %v", b, e)
	}
}

func TestCalibration(t *testing.T) {
	r := Report{Trials: []Trial{{Variant: "v", Case: "a", Repeat: 1, OutputHash: "x", Grades: []Verdict{{ID: "j", Verdict: "correct"}}}, {Variant: "v", Case: "b", Repeat: 1, OutputHash: "y", Grades: []Verdict{{ID: "j", Verdict: "incorrect"}}}}}
	c, e := Calibrate(r, "j", map[string]Review{"v/a/1/j": {Hash: "x", Verdict: "correct"}, "v/b/1/j": {Hash: "y", Verdict: "incorrect"}})
	if e != nil || c.Agreement != 100 || c.Kappa == nil || *c.Kappa != 1 {
		t.Fatalf("%+v %v", c, e)
	}
}

func TestBatchImport(t *testing.T) {
	s := fixture(t)
	id := BatchCustomID("candidate", "003", 1)
	jsonl := fmt.Sprintf(`{"custom_id":%q,"result":{"type":"succeeded","message":{"content":[{"type":"text","text":"{\"sku\":\"K-2\",\"quantity\":null}"}],"stop_reason":"end_turn","usage":{"input_tokens":8,"output_tokens":4}}}}`, id)
	r, e := ImportBatchResults(strings.NewReader(jsonl), s)
	if e != nil || len(r) != 1 {
		t.Fatalf("%v %v", r, e)
	}
	if _, ok := r["candidate/003/1"]; !ok {
		t.Fatal("wrong mapping")
	}
}
