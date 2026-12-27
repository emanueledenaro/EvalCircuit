package eval

import (
	"fmt"
	"strings"
	"testing"
)

// The key name and the address end up in commands to paste in a terminal.
func TestSuiteCannotCarryShellCommands(t *testing.T) {
	suite := func(v Variant) Suite {
		return Suite{Version: 1, Name: "n", Objective: "o", Repeats: 1, Workers: 1, TimeoutSeconds: 1,
			Variants: []Variant{v}, Graders: []Grader{{ID: "g", Type: "exact"}}, Cases: []Case{{ID: "c", Split: "holdout"}}}
	}
	for _, bad := range []string{"K;touch x", "K$(id)", "K`id`", "K&id", "K|id", "K\nid", "K id", "K'", `K"`, "K>f", "K@h", "K=V", "K,L"} {
		v := Variant{ID: "v", Provider: "http", Endpoint: "https://a.example/x", KeyEnv: bad}
		if Valid(suite(v)) == nil {
			t.Errorf("key_env %q was accepted", bad)
		}
		s := suite(Variant{ID: "v", Provider: "replay"})
		s.Judge = &v
		if Valid(s) == nil {
			t.Errorf("key_env %q of the judge was accepted", bad)
		}
	}
	for _, bad := range []string{"https://a.example;touch$IFS$()x;echo/v1", "https://a.example&id/", "https://$(id).example/", "https://a'b/", "https://a%3Bid/"} {
		if Valid(suite(Variant{ID: "v", Provider: "http", Endpoint: bad})) == nil {
			t.Errorf("endpoint %q was accepted", bad)
		}
	}
	for _, good := range []string{"https://api.example.com:8443/v1?a=1;b", "http://127.0.0.1:8080/x", "https://[::1]:8443/", "https://my_host.internal/"} {
		if err := Valid(suite(Variant{ID: "v", Provider: "http", Endpoint: good, KeyEnv: "svc_token.v2-A"})); err != nil {
			t.Errorf("endpoint %q: %v", good, err)
		}
	}
}

func TestReasonsStayShort(t *testing.T) {
	g := Grader{ID: "g", Type: "tool_calls", RequiredTools: []string{strings.Repeat("è", 5000)}}
	v := Grade(t.Context(), Runner{}, Suite{}, g, Case{}, Result{}, nil, "")
	if len(v.Reason) > maxReasonBytes+3 || strings.ContainsRune(v.Reason, '\uFFFD') {
		t.Errorf("reason of %d bytes", len(v.Reason))
	}
}

func TestChecksHaveLimits(t *testing.T) {
	s := Suite{Version: 1, Name: "n", Objective: "o", Repeats: 1, Workers: 1, TimeoutSeconds: 1,
		Variants: []Variant{{ID: "v", Provider: "replay"}}, Cases: []Case{{ID: "c", Split: "holdout"}}}
	for i := range maxGradersPerCase {
		s.Graders = append(s.Graders, Grader{ID: fmt.Sprintf("g%d", i), Type: "exact"})
	}
	if err := Valid(s); err != nil {
		t.Fatal(err)
	}
	s.Cases[0].Graders = []Grader{{ID: "one-more", Type: "exact"}}
	if Valid(s) == nil {
		t.Error("too many checks were accepted")
	}
	s.Cases[0].Graders = nil
	s.Graders = []Grader{{ID: "g", Type: "field", Path: "/" + strings.Repeat("a", maxPointerBytes)}}
	if Valid(s) == nil {
		t.Error("a very long path was accepted")
	}
}
