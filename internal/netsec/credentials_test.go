package netsec

import (
	"context"
	"errors"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestParseCredentialBindings(t *testing.T) {
	got, err := ParseCredentialBindings([]string{"api=API_TOKEN, judge=JUDGE_KEY", "alt=ALT_2"})
	if err != nil {
		t.Fatalf("ParseCredentialBindings failed: %v", err)
	}
	want := map[string]string{"api": "API_TOKEN", "judge": "JUDGE_KEY", "alt": "ALT_2"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("got[%q] = %q, want %q", k, got[k], v)
		}
	}

	bad := [][]string{
		{""},
		{"  "},
		{"a=B,"},
		{",a=B"},
		{"noequals"},
		{"=ENV"},
		{"ref="},
		{"a/b=ENV"},
		{"a b=ENV"},
		{"ref=1BAD_ENV"},
		{"ref=BAD-ENV"},
		{"ref=SECRET=VALUE"},
		{"ref=ENV\n"},
		{"dup=ENV1", "dup=ENV2"},
		{"dup=ENV1,dup=ENV1"},
	}
	for _, tc := range bad {
		if _, err := ParseCredentialBindings(tc); err == nil {
			t.Errorf("ParseCredentialBindings(%v) unexpectedly succeeded", tc)
		}
	}
}

func TestEnvCredentialResolver(t *testing.T) {
	basePol, err := NewPolicy(PolicyConfig{
		AllowHosts: []string{"api.allowed.test"},
	})
	if err != nil {
		t.Fatal(err)
	}
	anthPol := basePol.WithOfficialAnthropic()

	var getenvCalls atomic.Int32
	fakeEnv := map[string]string{
		"ANTHROPIC_API_KEY": "synth-anth-secret-1",
		"BOUND_API_ENV":     "synth-bound-secret-2",
		"CI_DEPLOY_TOKEN":   "synth-deploy-secret-3",
	}
	getenv := func(k string) string {
		getenvCalls.Add(1)
		return fakeEnv[k]
	}

	allowedURL, _ := url.Parse("https://api.allowed.test/v1/eval")
	blockedURL, _ := url.Parse("https://evil.unlisted.test/v1/eval")
	officialAnthURL, _ := url.Parse(OfficialAnthropicURL)

	// 1. Official Anthropic requires explicit operator binding (no ambient env auto-read).
	rUnboundAnth := NewEnvCredentialResolver(anthPol, map[string]string{"custom_ref": "BOUND_API_ENV"}, getenv)
	for _, ref := range []string{"", "ANTHROPIC_API_KEY"} {
		getenvCalls.Store(0)
		_, err := rUnboundAnth.Resolve(context.Background(), "v1", "anthropic", ref, officialAnthURL)
		if !errors.Is(err, ErrCredentialBlocked) {
			t.Fatalf("unbound official anthropic ref=%q got %v, want ErrCredentialBlocked", ref, err)
		}
		if getenvCalls.Load() != 0 {
			t.Fatalf("getenv called %d times on unbound anthropic ref=%q, want 0", getenvCalls.Load(), ref)
		}
	}

	// 1b. Host-scoped binding authorizes official Anthropic without exposing it to other hosts.
	rAnth := NewEnvCredentialResolver(anthPol, map[string]string{
		"ANTHROPIC_API_KEY@api.anthropic.com": "ANTHROPIC_API_KEY",
		"custom_ref":                          "BOUND_API_ENV",
	}, getenv)
	for _, ref := range []string{"", "ANTHROPIC_API_KEY"} {
		val, err := rAnth.Resolve(context.Background(), "v1", "anthropic", ref, officialAnthURL)
		if err != nil || val != "synth-anth-secret-1" {
			t.Fatalf("host-scoped official anthropic ref=%q got (%q, %v)", ref, val, err)
		}
	}

	// 2. Arbitrary keyRef on official Anthropic MUST fail closed BEFORE calling getenv.
	getenvCalls.Store(0)
	_, err = rAnth.Resolve(context.Background(), "v1", "anthropic", "CI_DEPLOY_TOKEN", officialAnthURL)
	if !errors.Is(err, ErrCredentialBlocked) || !IsSecurityBlocked(err) {
		t.Fatalf("arbitrary anthropic keyRef got %v, want ErrCredentialBlocked", err)
	}
	if getenvCalls.Load() != 0 {
		t.Fatalf("getenv called %d times on blocked ref, want 0 (env oracle check)", getenvCalls.Load())
	}
	if strings.Contains(err.Error(), "synth-deploy-secret-3") {
		t.Fatalf("error leaked secret value: %v", err)
	}

	// 3. Bound custom keyRef on official Anthropic succeeds.
	val, err := rAnth.Resolve(context.Background(), "v1", "anthropic", "custom_ref", officialAnthURL)
	if err != nil || val != "synth-bound-secret-2" {
		t.Fatalf("bound custom ref on anthropic got (%q, %v)", val, err)
	}

	// 4. Anthropic targeting non-official allowed host MUST NOT receive host-scoped official key!
	getenvCalls.Store(0)
	for _, ref := range []string{"", "ANTHROPIC_API_KEY"} {
		_, err := rAnth.Resolve(context.Background(), "v1", "anthropic", ref, allowedURL)
		if !errors.Is(err, ErrCredentialBlocked) {
			t.Fatalf("non-official anthropic ref=%q got %v, want ErrCredentialBlocked", ref, err)
		}
	}
	if getenvCalls.Load() != 0 {
		t.Fatalf("getenv called %d times on non-official anthropic host, want 0", getenvCalls.Load())
	}

	// 5. Unset authorized env returns ErrCredentialMissing (NOT IsSecurityBlocked).
	rMissing := NewEnvCredentialResolver(anthPol, map[string]string{
		"ANTHROPIC_API_KEY": "ANTHROPIC_API_KEY",
		"missing_ref":       "UNSET_VAR",
	}, func(string) string { return "" })
	_, err = rMissing.Resolve(context.Background(), "v1", "anthropic", "", officialAnthURL)
	if !errors.Is(err, ErrCredentialMissing) || IsSecurityBlocked(err) {
		t.Fatalf("unset bound ANTHROPIC_API_KEY got %v, want ErrCredentialMissing (non-security)", err)
	}
	_, err = rMissing.Resolve(context.Background(), "v1", "http", "missing_ref", allowedURL)
	if !errors.Is(err, ErrCredentialMissing) || IsSecurityBlocked(err) {
		t.Fatalf("unset bound HTTP ref got %v, want ErrCredentialMissing (non-security)", err)
	}

	// 6. HTTP provider: empty keyRef returns ("", nil); bound ref on allowed host succeeds;
	//    bound ref on unauthorized host fails with ErrHostNotAllowed BEFORE getenv;
	//    unbound ref fails with ErrCredentialBlocked BEFORE getenv.
	rHTTP := NewEnvCredentialResolver(basePol, map[string]string{"api_tok": "BOUND_API_ENV"}, getenv)
	val, err = rHTTP.Resolve(context.Background(), "", "http", "", allowedURL)
	if err != nil || val != "" {
		t.Fatalf("empty http keyRef got (%q, %v)", val, err)
	}
	val, err = rHTTP.Resolve(context.Background(), "v1", "http", "api_tok", allowedURL)
	if err != nil || val != "synth-bound-secret-2" {
		t.Fatalf("bound http keyRef got (%q, %v)", val, err)
	}

	getenvCalls.Store(0)
	_, err = rHTTP.Resolve(context.Background(), "v1", "http", "api_tok", blockedURL)
	if !errors.Is(err, ErrHostNotAllowed) || !IsSecurityBlocked(err) {
		t.Fatalf("bound ref on blocked URL got %v, want ErrHostNotAllowed", err)
	}
	_, err = rHTTP.Resolve(context.Background(), "v1", "http", "CI_DEPLOY_TOKEN", allowedURL)
	if !errors.Is(err, ErrCredentialBlocked) || !IsSecurityBlocked(err) {
		t.Fatalf("unbound http ref got %v, want ErrCredentialBlocked", err)
	}
	_, err = rHTTP.Resolve(context.Background(), "v1", "http", "ANTHROPIC_API_KEY", allowedURL)
	if !errors.Is(err, ErrCredentialBlocked) {
		t.Fatalf("http stealing ANTHROPIC_API_KEY got %v, want ErrCredentialBlocked", err)
	}
	if getenvCalls.Load() != 0 {
		t.Fatalf("getenv called %d times across blocked checks, want 0", getenvCalls.Load())
	}

	// 7. Edge checks: canceled ctx, nil resolver, nil policy, nil target, caller map mutation immunity.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := rHTTP.Resolve(canceledCtx, "v1", "http", "api_tok", allowedURL); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled ctx got %v", err)
	}
	var nilRes *EnvCredentialResolver
	if _, err := nilRes.Resolve(context.Background(), "v1", "http", "", allowedURL); !errors.Is(err, ErrNetworkDisabled) {
		t.Fatalf("nil resolver got %v", err)
	}
	if _, err := rHTTP.Resolve(context.Background(), "v1", "http", "", nil); !errors.Is(err, ErrURLInvalid) {
		t.Fatalf("nil target got %v", err)
	}

	srcMap := map[string]string{"k": "BOUND_API_ENV"}
	rCloned := NewEnvCredentialResolver(basePol, srcMap, getenv)
	srcMap["injected"] = "CI_DEPLOY_TOKEN"
	if _, err := rCloned.Resolve(context.Background(), "v1", "http", "injected", allowedURL); !errors.Is(err, ErrCredentialBlocked) {
		t.Fatalf("mutating caller map leaked into resolver: %v", err)
	}
}

func TestStaticCredentialResolver(t *testing.T) {
	basePol, _ := NewPolicy(PolicyConfig{AllowHosts: []string{"api.allowed.test"}})
	anthPol := basePol.WithOfficialAnthropic()
	allowedURL, _ := url.Parse("https://api.allowed.test/v1")
	blockedURL, _ := url.Parse("https://evil.test/v1")
	officialAnthURL, _ := url.Parse(OfficialAnthropicURL)

	res := NewStaticCredentialResolver(anthPol, map[string]string{
		"ANTHROPIC_API_KEY": "static-anth",
		"http_ref":          "static-http",
		"empty_ref":         "",
	})

	if val, err := res.Resolve(context.Background(), "v1", "anthropic", "", officialAnthURL); err != nil || val != "static-anth" {
		t.Fatalf("static official anthropic got (%q, %v)", val, err)
	}
	if val, err := res.Resolve(context.Background(), "v1", "http", "", allowedURL); err != nil || val != "" {
		t.Fatalf("static empty http ref got (%q, %v)", val, err)
	}
	if val, err := res.Resolve(context.Background(), "v1", "http", "http_ref", allowedURL); err != nil || val != "static-http" {
		t.Fatalf("static http ref got (%q, %v)", val, err)
	}
	if _, err := res.Resolve(context.Background(), "v1", "http", "empty_ref", allowedURL); !errors.Is(err, ErrCredentialMissing) {
		t.Fatalf("static empty value got %v, want ErrCredentialMissing", err)
	}
	if _, err := res.Resolve(context.Background(), "v1", "http", "unbound", allowedURL); !errors.Is(err, ErrCredentialBlocked) {
		t.Fatalf("static unbound ref got %v, want ErrCredentialBlocked", err)
	}
	if _, err := res.Resolve(context.Background(), "v1", "http", "http_ref", blockedURL); !errors.Is(err, ErrHostNotAllowed) {
		t.Fatalf("static blocked host got %v, want ErrHostNotAllowed", err)
	}
	if _, err := res.Resolve(context.Background(), "v1", "anthropic", "unbound", officialAnthURL); !errors.Is(err, ErrCredentialBlocked) {
		t.Fatalf("static anthropic unbound got %v, want ErrCredentialBlocked", err)
	}
	if _, err := res.Resolve(context.Background(), "v1", "anthropic", "", allowedURL); err != nil {
		// Note: "ANTHROPIC_API_KEY" IS explicitly in the static secrets map here, so it's explicitly provided.
		t.Fatalf("explicitly mapped static key on allowed host unexpectedly failed: %v", err)
	}

	resEmpty := NewStaticCredentialResolver(anthPol, nil)
	if _, err := resEmpty.Resolve(context.Background(), "v1", "anthropic", "", officialAnthURL); !errors.Is(err, ErrCredentialBlocked) {
		t.Fatalf("empty static official anthropic got %v, want ErrCredentialBlocked", err)
	}
	if _, err := resEmpty.Resolve(context.Background(), "v1", "anthropic", "", allowedURL); !errors.Is(err, ErrCredentialBlocked) {
		t.Fatalf("empty static non-official anthropic got %v, want ErrCredentialBlocked", err)
	}

	var nilStatic *StaticCredentialResolver
	if _, err := nilStatic.Resolve(context.Background(), "v1", "http", "", allowedURL); !errors.Is(err, ErrNetworkDisabled) {
		t.Fatalf("nil static resolver got %v", err)
	}
	if _, err := res.Resolve(context.Background(), "v1", "http", "", nil); !errors.Is(err, ErrURLInvalid) {
		t.Fatalf("nil target got %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := res.Resolve(ctx, "v1", "http", "http_ref", allowedURL); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled ctx got %v", err)
	}
}

func TestNetsecConcurrentRace(t *testing.T) {
	pol, err := NewPolicy(PolicyConfig{
		AllowHosts: []string{"api.allowed.test"},
		AllowCIDRs: []netip.Prefix{netip.MustParsePrefix("198.51.100.0/24")},
	})
	if err != nil {
		t.Fatal(err)
	}
	anthPol := pol.WithOfficialAnthropic()
	res := NewEnvCredentialResolver(anthPol, map[string]string{"tok": "TOK_ENV"}, func(k string) string {
		if k == "TOK_ENV" {
			return "synth-tok"
		}
		return "synth-anth"
	})

	uAllowed, _ := url.Parse("https://api.allowed.test/v1")
	uAnth, _ := url.Parse(OfficialAnthropicURL)
	ipPub := netip.MustParseAddr("93.184.216.34")
	ipMeta := netip.MustParseAddr("169.254.169.254")

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				if err := pol.AuthorizeURL(uAllowed); err != nil {
					t.Errorf("AuthorizeURL failed: %v", err)
				}
				if err := anthPol.AuthorizeURL(uAnth); err != nil {
					t.Errorf("anthPol.AuthorizeURL failed: %v", err)
				}
				if err := pol.AuthorizeIP(ipPub, "api.allowed.test"); err != nil {
					t.Errorf("AuthorizeIP(pub) failed: %v", err)
				}
				if err := pol.AuthorizeIP(ipMeta, ""); !errors.Is(err, ErrIPBlocked) {
					t.Errorf("AuthorizeIP(meta) = %v", err)
				}
				if val, err := res.Resolve(context.Background(), "v1", "http", "tok", uAllowed); err != nil || val != "synth-tok" {
					t.Errorf("Resolve = (%q, %v)", val, err)
				}
			}
		}()
	}
	wg.Wait()
}
