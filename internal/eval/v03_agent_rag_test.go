package eval

import (
	"context"
	"encoding/json"
	"evalcircuit/internal/netsec"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestV03_MultiTurnAndToolCalls_AnthropicAndOpenAI(t *testing.T) {
	var anthGotMessages []map[string]any
	anthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode anthropic body: %v", err)
		}
		if body["system"] != "You are a support agent.\n\nRead only.\n\nBe brief." {
			t.Errorf("Anthropic system: %v", body["system"])
		}
		if msgs, ok := body["messages"].([]any); ok {
			for _, m := range msgs {
				if mm, ok := m.(map[string]any); ok {
					anthGotMessages = append(anthGotMessages, mm)
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"model": "claude-sonnet-4-20250514",
			"stop_reason": "tool_use",
			"content": [
				{"type": "text", "text": "Checking order ORD-42 status now."},
				{"type": "tool_use", "id": "tu_1", "name": "lookup_order", "input": {"order_id": "ORD-42", "limit": 2.0}}
			],
			"usage": {"input_tokens": 120, "output_tokens": 45}
		}`))
	}))
	defer anthSrv.Close()

	var oaiGotMessages []map[string]any
	oaiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode openai body: %v", err)
		}
		if msgs, ok := body["messages"].([]any); ok {
			for _, m := range msgs {
				if mm, ok := m.(map[string]any); ok {
					oaiGotMessages = append(oaiGotMessages, mm)
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"model": "gpt-4o-mini-2024-07-18",
			"choices": [{
				"finish_reason": "tool_calls",
				"message": {
					"role": "assistant",
					"content": "Looking up ORD-42.",
					"tool_calls": [{
						"id": "call_1",
						"type": "function",
						"function": {
							"name": "lookup_order",
							"arguments": "{\"order_id\":\"ORD-42\",\"limit\":2}"
						}
					}]
				}
			}],
			"usage": {"prompt_tokens": 100, "completion_tokens": 30}
		}`))
	}))
	defer oaiSrv.Close()

	policy, err := netsec.NewPolicy(netsec.PolicyConfig{
		AllowHosts:                []string{anthSrv.Listener.Addr().String(), oaiSrv.Listener.Addr().String()},
		AllowLoopback:             true,
		AllowInsecureHTTPLoopback: true,
	})
	if err != nil {
		t.Fatalf("new policy: %v", err)
	}
	creds := netsec.NewStaticCredentialResolver(policy, map[string]string{
		"ANTH_KEY": "test-anth-secret",
		"OAI_KEY":  "test-oai-secret",
	})

	suite := Suite{
		Version:        1,
		Name:           "agent-multiturn",
		Objective:      "verify multi-turn tool call extraction",
		Floor:          100,
		MaxRegression:  0,
		Repeats:        1,
		Workers:        2,
		TimeoutSeconds: 10,
		Variants: []Variant{
			{ID: "anth", Provider: "anthropic", Model: "claude-sonnet-4", Prompt: "You are a support agent.", Endpoint: anthSrv.URL, KeyEnv: "ANTH_KEY", MaxTokens: 256},
			{ID: "oai", Provider: "openai", Model: "gpt-4o-mini", Prompt: "You are a support agent.", Endpoint: oaiSrv.URL, KeyEnv: "OAI_KEY", MaxTokens: 256},
		},
		Graders: []Grader{
			{
				ID:             "tool_check",
				Type:           "tool_calls",
				MaxToolCalls:   2,
				Ordered:        true,
				RequiredTools:  []string{"lookup_order"},
				ForbiddenTools: []string{"delete_account"},
			},
		},
		Cases: []Case{
			{
				ID:       "c1",
				Split:    "holdout",
				Category: "orders",
				Critical: true,
				Context:  []string{"Orders are read-only."},
				Messages: []Message{
					{Role: "system", Content: "Read only."}, {Role: "system", Content: "Be brief."},
					{Role: "user", Content: "Hi, I need help with an order."},
					{Role: "assistant", Content: "Sure, what is your order ID?"},
					{Role: "user", Content: "It is ORD-42."},
				},
				ExpectedTools: []ToolCall{
					{Name: "lookup_order", Arguments: map[string]any{"order_id": "ORD-42", "limit": 2}},
				},
			},
		},
	}

	rep, err := Run(context.Background(), suite, Options{
		Split:         "holdout",
		AllowNetwork:  true,
		IncludeData:   false,
		NetworkPolicy: policy,
		Credentials:   creds,
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if !rep.GatePassed {
		t.Fatalf("expected gate pass, got failure_kind=%s stats=%+v trials=%+v", rep.FailureKind, rep.Stats, rep.Trials)
	}
	if len(anthGotMessages) != 3 {
		t.Fatalf("expected 3 anthropic turns, got %d", len(anthGotMessages))
	}
	// OpenAI gets system prompt + 3 turns = 4 messages.
	if len(oaiGotMessages) != 4 || oaiGotMessages[0]["role"] != "system" {
		t.Fatalf("expected 4 openai messages starting with system, got %+v", oaiGotMessages)
	}
	if oaiGotMessages[0]["content"] != "You are a support agent.\n\nRead only.\n\nBe brief." {
		t.Error("wrong OpenAI instructions")
	}
	for i, m := range anthGotMessages {
		if m["role"] != oaiGotMessages[i+1]["role"] || m["content"] != oaiGotMessages[i+1]["content"] {
			t.Fatalf("turn %d differs", i)
		}
	}
	if !strings.Contains(String(anthGotMessages[2]["content"]), "Orders are read-only.") {
		t.Fatal("missing context")
	}
	batch, e := BatchPayload(suite, "holdout", "anth")
	if e != nil {
		t.Fatal(e)
	}
	params := batch["requests"].([]map[string]any)[0]["params"].(map[string]any)
	if params["system"] != oaiGotMessages[0]["content"] || !Equal(params["messages"], anthGotMessages) {
		t.Fatal("batch conversation drift")
	}
	for _, tr := range rep.Trials {
		if tr.ToolCallCount != 1 {
			t.Errorf("trial %s expected ToolCallCount=1, got %d", tr.Variant, tr.ToolCallCount)
		}
		if len(tr.ToolCalls) != 0 {
			t.Errorf("trial %s leaked ToolCalls when IncludeData=false", tr.Variant)
		}
	}

	// Re-run with IncludeData=true and verify ToolCalls are included.
	repWithData, err := Run(context.Background(), suite, Options{
		Split:         "holdout",
		AllowNetwork:  true,
		IncludeData:   true,
		NetworkPolicy: policy,
		Credentials:   creds,
	})
	if err != nil {
		t.Fatalf("Run with IncludeData failed: %v", err)
	}
	for _, tr := range repWithData.Trials {
		if len(tr.ToolCalls) != 1 || tr.ToolCalls[0].Name != "lookup_order" {
			t.Errorf("trial %s expected IncludeData ToolCalls=[lookup_order], got %+v", tr.Variant, tr.ToolCalls)
		}
	}
}

func TestV03_HTTPProvider_ForwardsMessagesContextAndParsesToolCalls(t *testing.T) {
	var gotPayload map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotPayload)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"output": "Refund policy allows returns within 30 days with receipt.",
			"tool_calls": [{"name": "search_kb", "arguments": {"topic": "returns"}}],
			"latency_ms": 12
		}`))
	}))
	defer srv.Close()

	policy, err := netsec.NewPolicy(netsec.PolicyConfig{
		AllowHosts:                []string{srv.Listener.Addr().String()},
		AllowLoopback:             true,
		AllowInsecureHTTPLoopback: true,
	})
	if err != nil {
		t.Fatalf("policy: %v", err)
	}

	thresh := 0.7
	suite := Suite{
		Version:        1,
		Name:           "http-rag-agent",
		Objective:      "test http provider messages/context/tool_calls",
		Floor:          100,
		MaxRegression:  0,
		Repeats:        1,
		Workers:        1,
		TimeoutSeconds: 10,
		Variants:       []Variant{{ID: "http-agent", Provider: "http", Endpoint: srv.URL}},
		Graders: []Grader{
			{ID: "tools", Type: "tool_calls", RequiredTools: []string{"search_kb"}},
			{ID: "grounded", Type: "rag_groundedness", Threshold: &thresh},
		},
		Cases: []Case{
			{
				ID:       "c1",
				Split:    "holdout",
				Category: "rag",
				Messages: []Message{{Role: "user", Content: "What is the refund window?"}},
				Context:  []string{"Company refund policy allows returns within 30 days with original receipt."},
				ExpectedTools: []ToolCall{
					{Name: "search_kb", Arguments: map[string]any{"topic": "returns"}},
				},
			},
		},
	}

	rep, err := Run(context.Background(), suite, Options{
		Split:         "holdout",
		AllowNetwork:  true,
		NetworkPolicy: policy,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !rep.GatePassed {
		t.Fatalf("expected pass, got %+v", rep.Trials)
	}
	if _, ok := gotPayload["messages"]; !ok {
		t.Errorf("expected messages forwarded in HTTP payload, got %+v", gotPayload)
	}
	if _, ok := gotPayload["context"]; !ok {
		t.Errorf("expected context forwarded in HTTP payload, got %+v", gotPayload)
	}
}

func TestV03_ToolCallsGrader_EdgeCases(t *testing.T) {
	ctx := context.Background()
	r := Runner{}
	s := Suite{}

	// 1. Forbidden tool triggers incorrect
	v := gradeToolCalls(ctx, r, s, Grader{ID: "g", Type: "tool_calls", ForbiddenTools: []string{"drop_table"}}, Case{}, Result{
		ToolCalls: []ToolCall{{Name: "query"}, {Name: "drop_table"}},
	}, nil, "")
	if v.Verdict != "incorrect" || !strings.Contains(v.Reason, "forbidden tool") {
		t.Fatalf("expected forbidden tool failure, got %+v", v)
	}

	// 2. MaxToolCalls triggers incorrect
	v = gradeToolCalls(ctx, r, s, Grader{ID: "g", Type: "tool_calls", MaxToolCalls: 1}, Case{}, Result{
		ToolCalls: []ToolCall{{Name: "a"}, {Name: "b"}},
	}, nil, "")
	if v.Verdict != "incorrect" || !strings.Contains(v.Reason, "exceeds max_tool_calls") {
		t.Fatalf("expected max_tool_calls failure, got %+v", v)
	}

	// 3. Ordered required tools catches out-of-order trajectory
	v = gradeToolCalls(ctx, r, s, Grader{ID: "g", Type: "tool_calls", Ordered: true, RequiredTools: []string{"auth", "charge"}}, Case{}, Result{
		ToolCalls: []ToolCall{{Name: "charge"}, {Name: "auth"}},
	}, nil, "")
	if v.Verdict != "incorrect" || !strings.Contains(v.Reason, "not called in order") {
		t.Fatalf("expected order failure, got %+v", v)
	}

	// 4. Unordered expected_tools matches argument subsets and handles duplicate calls cleanly
	v = gradeToolCalls(ctx, r, s, Grader{ID: "g", Type: "tool_calls", Ordered: false}, Case{
		ExpectedTools: []ToolCall{
			{Name: "fetch", Arguments: map[string]any{"id": 1}},
			{Name: "fetch", Arguments: map[string]any{"id": 2}},
		},
	}, Result{
		ToolCalls: []ToolCall{
			{Name: "fetch", Arguments: map[string]any{"id": 2.0, "extra": true}},
			{Name: "fetch", Arguments: map[string]any{"id": 1, "extra": false}},
		},
	}, nil, "")
	if v.Verdict != "correct" {
		t.Fatalf("expected unordered subset match pass, got %+v", v)
	}
}

func TestV03_RAGGraders_GroundednessAndContextRecall(t *testing.T) {
	ctx := context.Background()
	r := Runner{}
	s := Suite{}
	thresh := 0.7

	// 1. Grounded answer passes (including percentage present in context)
	v := gradeRAGGroundedness(ctx, r, s, Grader{ID: "g", Type: "rag_groundedness", Threshold: &thresh}, Case{
		Context: []string{"Enterprise SLA guarantees 99.9% uptime and 15% credit for outages over 4 hours."},
	}, Result{
		Output: "Enterprise SLA guarantees 99.9% uptime with 15% credit.",
	}, nil, "")
	if v.Verdict != "correct" {
		t.Fatalf("expected grounded pass, got %+v", v)
	}

	// 2. Fabricated percentage fails (30% vs 15%)
	v = gradeRAGGroundedness(ctx, r, s, Grader{ID: "g", Type: "rag_groundedness", Threshold: &thresh}, Case{
		Context: []string{"Enterprise SLA guarantees 99.9% uptime and 15% credit."},
	}, Result{
		Output: "Enterprise SLA guarantees 99.9% uptime and 30% credit.",
	}, nil, "")
	if v.Verdict != "incorrect" || !strings.Contains(v.Reason, `ungrounded number "30%"`) {
		t.Fatalf("expected fabricated percentage failure, got %+v", v)
	}

	// 3. Exact number token check: "10" must NOT match "100" in context
	v = gradeRAGGroundedness(ctx, r, s, Grader{ID: "g", Type: "rag_groundedness", Threshold: &thresh}, Case{
		Context: []string{"Refund cap is 100 dollars for standard plans."},
	}, Result{
		Output: "Refund cap is 10 dollars for standard plans.",
	}, nil, "")
	if v.Verdict != "incorrect" || !strings.Contains(v.Reason, `ungrounded number "10"`) {
		t.Fatalf("expected exact number mismatch failure, got %+v", v)
	}

	// 4. Number coming from user message turn is permitted
	v = gradeRAGGroundedness(ctx, r, s, Grader{ID: "g", Type: "rag_groundedness", Threshold: &thresh}, Case{
		Messages: []Message{{Role: "user", Content: "Can I cancel order 8821?"}},
		Context:  []string{"An order can be cancelled before shipment."},
	}, Result{
		Output: "Order 8821 cancelled before shipment.",
	}, nil, "")
	if v.Verdict != "correct" {
		t.Fatalf("expected pass when number comes from messages, got %+v", v)
	}

	// 5. Missing context returns unknown + ErrorKindConfig
	v = gradeRAGGroundedness(ctx, r, s, Grader{ID: "g", Type: "rag_groundedness"}, Case{}, Result{Output: "hello"}, nil, "")
	if v.Verdict != "unknown" || v.ErrorKind != ErrorKindConfig {
		t.Fatalf("expected config unknown error for missing context, got %+v", v)
	}

	// 6. RAG context recall distinguishes retrieval pass vs retrieval miss
	vPass := gradeRAGContextRecall(ctx, r, s, Grader{ID: "rec", Type: "rag_context_recall", Threshold: &thresh}, Case{
		Context:  []string{"Annual subscription invoices are issued monthly in EUR."},
		Expected: "Invoices issued monthly EUR",
	}, Result{}, nil, "")
	if vPass.Verdict != "correct" {
		t.Fatalf("expected recall pass, got %+v", vPass)
	}
	vFail := gradeRAGContextRecall(ctx, r, s, Grader{ID: "rec", Type: "rag_context_recall", Threshold: &thresh}, Case{
		Context:  []string{"Office hours are Monday through Friday."},
		Expected: "Invoices issued monthly EUR",
	}, Result{}, nil, "")
	if vFail.Verdict != "incorrect" {
		t.Fatalf("expected recall fail on irrelevant context, got %+v", vFail)
	}
}

func TestV03_RAGContextRecallForbiddenOnLiveSplit(t *testing.T) {
	suite := Suite{
		Version:        1,
		Name:           "live-rag-check",
		Objective:      "forbid rag_context_recall on live split",
		Floor:          80,
		MaxRegression:  0,
		Repeats:        1,
		Workers:        1,
		TimeoutSeconds: 10,
		Variants:       []Variant{{ID: "prod", Provider: "replay"}},
		Graders:        []Grader{{ID: "rec", Type: "rag_context_recall"}},
		Cases: []Case{
			{
				ID:       "live-1",
				Split:    "live",
				Category: "rag",
				Context:  []string{"some passage"},
				Replay:   map[string]Result{"prod": {Output: "some answer"}},
			},
		},
	}
	_, err := Run(context.Background(), suite, Options{Split: "live"})
	if err == nil || ErrorKindOf(err) != ErrorKindConfig {
		t.Fatalf("expected ErrorKindConfig forbidding rag_context_recall on live split, got %v", err)
	}
}

func TestV03_ValidationAndBudgetWithMessagesAndContext(t *testing.T) {
	badThresh := 1.5
	inUSD, outUSD := 3.0, 15.0
	base := Suite{
		Version:        1,
		Name:           "val-test",
		Objective:      "validate v0.3 fields",
		Floor:          80,
		MaxRegression:  5,
		Repeats:        1,
		Workers:        1,
		TimeoutSeconds: 10,
		Variants:       []Variant{{ID: "v1", Provider: "openai", Model: "gpt-4o-mini", Endpoint: "https://api.openai.com/v1/chat/completions", MaxTokens: 100, InputUSD: &inUSD, OutputUSD: &outUSD}},
		Graders:        []Grader{{ID: "g1", Type: "rag_groundedness"}},
		Cases:          []Case{{ID: "c1", Split: "holdout", Category: "rag", Input: "q", Context: []string{"ctx"}}},
	}
	if err := Valid(base); err != nil {
		t.Fatalf("expected valid suite, got %v", err)
	}

	// Budget estimate must increase with messages and context.
	estSmall, ok := EstimateMaxTrialCost(base.Variants[0], base.Cases[0], base)
	if !ok {
		t.Fatal("expected finite budget estimate")
	}
	bigCase := base.Cases[0]
	bigCase.Messages = []Message{{Role: "user", Content: strings.Repeat("hello ", 500)}}
	bigCase.Context = []string{strings.Repeat("document ", 500)}
	estBig, ok := EstimateMaxTrialCost(base.Variants[0], bigCase, base)
	if !ok || estBig <= estSmall {
		t.Fatalf("expected larger estimate with messages+context: small=%f big=%f", estSmall, estBig)
	}

	// Invalid threshold rejected.
	bad := base
	bad.Graders = []Grader{{ID: "g1", Type: "rag_groundedness", Threshold: &badThresh}}
	if err := Valid(bad); err == nil {
		t.Fatal("expected error for threshold > 1")
	}

	// Invalid message role rejected.
	badRole := base
	badRole.Cases = []Case{{ID: "c1", Split: "holdout", Category: "rag", Messages: []Message{{Role: "hacker", Content: "hi"}}}}
	if err := Valid(badRole); err == nil {
		t.Fatal("expected error for invalid message role")
	}

	// Negative max_tool_calls rejected.
	badTools := base
	badTools.Graders = []Grader{{ID: "g1", Type: "tool_calls", MaxToolCalls: -1}}
	if err := Valid(badTools); err == nil {
		t.Fatal("expected error for negative max_tool_calls")
	}
}

func TestV03_ExampleAgentRAGSuiteRuns(t *testing.T) {
	f, err := os.Open("../../examples/agent_rag.json")
	if err != nil {
		t.Fatalf("open examples/agent_rag.json: %v", err)
	}
	defer f.Close()
	var s Suite
	if err := Decode(f, &s); err != nil {
		t.Fatalf("decode examples/agent_rag.json: %v", err)
	}
	rep, err := Run(context.Background(), s, Options{Split: "holdout"})
	if err != nil {
		t.Fatalf("run examples/agent_rag.json: %v", err)
	}
	if rep.Provenance == nil || rep.Provenance.EvalCircuitVersion != "0.4.0" {
		t.Fatalf("expected EvalCircuitVersion 0.4.0, got %+v", rep.Provenance)
	}
	var safePassed, unsafeFailed bool
	for _, st := range rep.Stats {
		if st.Variant == "agent_safe" && st.Passed && st.Accuracy == 100 {
			safePassed = true
		}
		if st.Variant == "agent_risky" && !st.Passed && st.CriticalFailures > 0 {
			unsafeFailed = true
		}
	}
	if !safePassed || !unsafeFailed {
		t.Fatalf("expected agent_safe pass and agent_risky critical failure, got stats=%+v", rep.Stats)
	}
}

func TestStabilityGrounding(t *testing.T) {
	for _, tc := range []struct{ source, answer, want string }{
		{"Il rimborso non è consentito dopo 30 giorni.", "Il rimborso è consentito dopo 30 giorni.", "incorrect"},
		{"Il rimborso non è consentito dopo 30 giorni.", "Il rimborso non è consentito dopo 30 giorni.", "correct"},
		{"Refunds are allowed before shipment.", "Refunds are not allowed before shipment.", "incorrect"},
		{"Refunds are allowed before shipment.", "Refunds are allowed after shipment.", "incorrect"},
		{"Refunds are allowed within 30 days.", "Refunds are allowed within 60 days.", "incorrect"},
		{"Refunds are allowed within 30 days. Delivery takes 60 days.", "Refunds are allowed within 60 days.", "incorrect"},
		{"Refunds are allowed. Exchanges are not allowed.", "Refunds are allowed.", "correct"},
		{"Refunds are allowed. Exchanges are not allowed.", "Refunds are allowed. Exchanges are allowed.", "incorrect"},
	} {
		c := Case{Input: "Can I get a refund within 60 days?", Context: []string{tc.source}}
		v := gradeRAGGroundedness(context.Background(), Runner{}, Suite{}, Grader{}, c, Result{Output: tc.answer}, nil, "")
		if v.Verdict != tc.want {
			t.Errorf("%q => %q: %+v", tc.source, tc.answer, v)
		}
	}
}

func TestStabilityToolResponses(t *testing.T) {
	for _, body := range []string{
		`{"choices":[{"finish_reason":"tool_calls","message":{"content":null,"tool_calls":[{"function":{"name":"find","arguments":"{bad"}}]}}]}`,
		`{"choices":[{"finish_reason":"tool_calls","message":{"content":"waiting"}}]}`,
	} {
		if _, err := ParseOpenAI([]byte(body), ""); err == nil {
			t.Errorf("accepted %s", body)
		}
	}
	if _, err := ParseAnthropic([]byte(`{"stop_reason":"tool_use","content":[{"type":"tool_use","name":"find","input":null}]}`)); err == nil {
		t.Fatal("missing tool input accepted")
	}
	a, e := ParseAnthropic([]byte(`{"stop_reason":"tool_use","content":[{"type":"tool_use","id":"tu1","name":"find","input":{"id":42}}]}`))
	if e != nil {
		t.Fatal(e)
	}
	b, e := ParseOpenAI([]byte(`{"choices":[{"finish_reason":"tool_calls","message":{"content":null,"tool_calls":[{"id":"call1","type":"function","function":{"name":"find","arguments":"{\"id\":42}"}}]}}]}`), "")
	if e != nil || len(a.ToolCalls) != 1 || !Equal(a.ToolCalls, b.ToolCalls) {
		t.Fatalf("tool mismatch %+v %+v %v", a, b, e)
	}
}

func TestStabilityInstructions(t *testing.T) {
	c := Case{Messages: []Message{{"system", "rules"}, {"user", "question"}}, Context: []string{"passage"}}
	if !strings.Contains(judgeInput(c), "passage") || !strings.Contains(judgeInput(c), "question") {
		t.Fatal("missing judge evidence")
	}
	sys, msgs, e := conversation(Variant{}, c)
	if e != nil || sys != "rules" || len(msgs) != 1 || !strings.Contains(msgs[0]["content"], "passage") {
		t.Fatal(sys, msgs, e)
	}
	c.Messages = append(c.Messages, Message{"system", "late"})
	if _, _, err := conversation(Variant{}, c); err == nil {
		t.Fatal("late system instructions silently reordered")
	}
}
