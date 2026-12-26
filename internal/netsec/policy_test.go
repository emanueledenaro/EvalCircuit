package netsec

import (
	"errors"
	"net/netip"
	"net/url"
	"testing"
)

func TestErrorsAndSanitizeURL(t *testing.T) {
	var nilErr *SecurityError
	if nilErr.Error() != "" || nilErr.Unwrap() != nil {
		t.Fatalf("unexpected nil SecurityError behavior")
	}

	e1 := &SecurityError{Cause: ErrRedirectBlocked, Message: "redirect denied"}
	if e1.Error() != "redirect denied" {
		t.Fatalf("got %q", e1.Error())
	}
	if !errors.Is(e1, ErrSecurityBlocked) || !errors.Is(e1, ErrRedirectBlocked) || !IsSecurityBlocked(e1) {
		t.Fatalf("expected multi-unwrap match for SecurityError")
	}

	e2 := &SecurityError{Cause: ErrIPBlocked}
	if e2.Error() != ErrIPBlocked.Error() {
		t.Fatalf("got %q", e2.Error())
	}

	e3 := &SecurityError{}
	if e3.Error() != ErrSecurityBlocked.Error() || !errors.Is(e3, ErrSecurityBlocked) {
		t.Fatalf("unexpected empty SecurityError: %q", e3.Error())
	}

	if IsSecurityBlocked(nil) {
		t.Fatal("nil should not be security blocked")
	}
	if IsSecurityBlocked(ErrCredentialMissing) {
		t.Fatal("ErrCredentialMissing must NOT be classified as security blocked")
	}
	if IsSecurityBlocked(errors.New("plain error")) {
		t.Fatal("plain error should not be security blocked")
	}

	if SanitizeURL(nil) != "" {
		t.Fatal("SanitizeURL(nil) must be empty")
	}
	u, err := url.Parse("https://user:secret@api.example.com:8443/v1/eval?token=supersecret#frag")
	if err != nil {
		t.Fatal(err)
	}
	got := SanitizeURL(u)
	want := "https://api.example.com:8443/v1/eval"
	if got != want {
		t.Fatalf("SanitizeURL = %q, want %q", got, want)
	}
}

func TestParseCIDRsAndValidateAllowHosts(t *testing.T) {
	cidrs, err := ParseCIDRs([]string{"10.0.0.5/8, 192.168.1.99/24", "fc00::1/7"})
	if err != nil {
		t.Fatalf("ParseCIDRs failed: %v", err)
	}
	if len(cidrs) != 3 {
		t.Fatalf("got %d CIDRs, want 3", len(cidrs))
	}
	if cidrs[0].String() != "10.0.0.0/8" || cidrs[1].String() != "192.168.1.0/24" || cidrs[2].String() != "fc00::/7" {
		t.Fatalf("unexpected masked CIDRs: %v", cidrs)
	}

	badCIDRs := [][]string{
		{""},
		{"   "},
		{"10.0.0.0/8,"},
		{",10.0.0.0/8"},
		{"10.0.0.0/8,,192.168.0.0/16"},
		{"not-a-cidr"},
		{"10.0.0.1"},
		{"10.0.0.0/33"},
		{"fe80::1%eth0/64"},
		{"::ffff:127.0.0.0/104"},
		{"10.0.0.0/8\n"},
	}
	for _, tc := range badCIDRs {
		if _, err := ParseCIDRs(tc); err == nil {
			t.Errorf("ParseCIDRs(%v) unexpectedly succeeded", tc)
		}
	}

	hosts, err := ValidateAllowHosts([]string{
		"API.Example.COM., example.org:8443",
		"127.0.0.1:8080",
		"127.0.0.1",
		"[::1]:9443",
		"[::1]",
		"::1",
	})
	if err != nil {
		t.Fatalf("ValidateAllowHosts failed: %v", err)
	}
	wantHosts := []string{"api.example.com", "example.org:8443", "127.0.0.1:8080", "127.0.0.1", "[::1]:9443", "::1", "::1"}
	if len(hosts) != len(wantHosts) {
		t.Fatalf("got %v, want %v", hosts, wantHosts)
	}
	for i := range wantHosts {
		if hosts[i] != wantHosts[i] {
			t.Errorf("hosts[%d] = %q, want %q", i, hosts[i], wantHosts[i])
		}
	}

	badHosts := [][]string{
		{""},
		{"   "},
		{"example.com,"},
		{",example.com"},
		{"*.example.com"},
		{"https://example.com"},
		{"example.com/path"},
		{"user@example.com"},
		{"example.com?q=1"},
		{"example.com#frag"},
		{"example.com\\evil"},
		{"example.com\n"},
		{"ex ample.com"},
		{"example.com:"},
		{"example.com:0"},
		{"example.com:0443"},
		{"example.com:65536"},
		{"example.com:abc"},
		{":8080"},
		{"[127.0.0.1]"},
		{"[::1"},
		{"[::1]x"},
		{"[::1]:"},
		{"[::1]:70000"},
		{"[fe80::1%eth0]"},
		{"fe80::1%eth0"},
		{"[::ffff:127.0.0.1]"},
		{"::ffff:127.0.0.1"},
		{"0177.0.0.1"},
		{"0x7f000001"},
		{"2130706433"},
		{"127.1"},
		{".example.com"},
		{"example..com"},
		{"example.com.."},
		{"-bad.example.com"},
		{"bad-.example.com"},
	}
	for _, tc := range badHosts {
		if _, err := ValidateAllowHosts(tc); err == nil {
			t.Errorf("ValidateAllowHosts(%v) unexpectedly succeeded", tc)
		}
	}
}

func TestNewPolicyValidation(t *testing.T) {
	if _, err := NewPolicy(PolicyConfig{AllowCIDRs: []netip.Prefix{{}}}); err == nil {
		t.Fatal("expected invalid zero netip.Prefix to fail")
	}
	if _, err := NewPolicy(PolicyConfig{AllowCIDRs: []netip.Prefix{netip.MustParsePrefix("::ffff:127.0.0.0/104")}}); err == nil {
		t.Fatal("expected IPv4-mapped IPv6 CIDR to fail")
	}
	if _, err := NewPolicy(PolicyConfig{AllowHosts: []string{"*.example.com"}}); err == nil {
		t.Fatal("expected wildcard AllowHosts to fail")
	}
	if _, err := NewPolicy(PolicyConfig{AllowHosts: []string{"a.example.com,b.example.com"}}); err == nil {
		t.Fatal("expected comma inside single PolicyConfig.AllowHosts element to fail")
	}
}

func TestAuthorizeURLDefaultsFailClosed(t *testing.T) {
	p, err := NewPolicy(PolicyConfig{})
	if err != nil {
		t.Fatal(err)
	}

	var nilPolicy *Policy
	uValid, _ := url.Parse("https://api.anthropic.com/v1/messages")
	if err := nilPolicy.AuthorizeURL(uValid); !errors.Is(err, ErrNetworkDisabled) || !IsSecurityBlocked(err) {
		t.Fatalf("nil policy should fail with ErrNetworkDisabled, got %v", err)
	}
	if err := p.AuthorizeURL(nil); !errors.Is(err, ErrURLInvalid) {
		t.Fatalf("nil URL should fail with ErrURLInvalid, got %v", err)
	}
	if err := p.AuthorizeURL(&url.URL{Scheme: "https", Opaque: "opaque"}); !errors.Is(err, ErrURLInvalid) {
		t.Fatalf("opaque URL should fail with ErrURLInvalid, got %v", err)
	}

	cases := []struct {
		raw  string
		want error
	}{
		{"https://user:pass@api.anthropic.com/v1/messages", ErrURLInvalid},
		{"https://user@api.anthropic.com/v1/messages", ErrURLInvalid},
		{"https://@api.anthropic.com/v1/messages", ErrURLInvalid},
		{"https:///path-only", ErrURLInvalid},
		{"https://api.example.com:/path", ErrURLInvalid},
		{"https://api.example.com:0/path", ErrURLInvalid},
		{"https://api.example.com:0443/path", ErrURLInvalid},
		{"https://api.example.com:65536/path", ErrURLInvalid},
		{"https://[::1]:/", ErrURLInvalid},
		{"https://[fe80::1%25eth0]/", ErrURLInvalid},
		{"https://[::1%25lo]/", ErrURLInvalid},
		{"https://0177.0.0.1/", ErrURLInvalid},
		{"https://0251.0376.0251.0376/", ErrURLInvalid},
		{"https://0x7f000001/", ErrURLInvalid},
		{"https://0x7f.0.0.1/", ErrURLInvalid},
		{"https://2130706433/", ErrURLInvalid},
		{"https://2852039166/", ErrURLInvalid},
		{"https://127.1/", ErrURLInvalid},
		{"https://127.0.1/", ErrURLInvalid},
		{"https://169.254.43518/", ErrURLInvalid},
		{"https://127.0.0.1./", ErrURLInvalid},
		{"https://api.example.com../", ErrURLInvalid},
		{"http://api.example.com/v1", ErrSchemeBlocked},
		{"http://127.0.0.1:8080/v1", ErrSchemeBlocked},
		{"http://localhost:8080/v1", ErrSchemeBlocked},
		{"ftp://api.example.com/v1", ErrSchemeBlocked},
		{"file:///etc/passwd", ErrURLInvalid}, // empty host
		{"ws://api.example.com/v1", ErrSchemeBlocked},
		{"https://127.0.0.1:8443/v1", ErrIPBlocked},
		{"https://[::1]:8443/v1", ErrIPBlocked},
		{"https://localhost/v1", ErrIPBlocked},
		{"https://sub.localhost/v1", ErrIPBlocked},
		{"https://169.254.169.254/latest/meta-data/", ErrIPBlocked},
		{"https://10.0.0.1/admin", ErrIPBlocked},
		{"https://[::ffff:127.0.0.1]/", ErrIPBlocked},
		{"https://[::ffff:7f00:1]/", ErrIPBlocked},
		{"https://[::ffff:169.254.169.254]/", ErrIPBlocked},
		{"https://[::ffff:a9fe:a9fe]/", ErrIPBlocked},
		{"https://[::127.0.0.1]/", ErrIPBlocked},
		{"https://[64:ff9b::127.0.0.1]/", ErrIPBlocked},
		{"https://[64:ff9b:1::169.254.169.254]/", ErrIPBlocked},
		{"https://[::ffff:0:127.0.0.1]/", ErrIPBlocked},
		{"https://api.anthropic.com/v1/messages", ErrHostNotAllowed},
		{"https://example.com/eval", ErrHostNotAllowed},
		{"https://1.1.1.1/eval", ErrHostNotAllowed},
	}

	for _, tc := range cases {
		u, err := url.Parse(tc.raw)
		if err != nil {
			t.Fatalf("url.Parse(%q) failed: %v", tc.raw, err)
		}
		err = p.AuthorizeURL(u)
		if err == nil {
			t.Errorf("AuthorizeURL(%q) unexpectedly allowed", tc.raw)
			continue
		}
		if !IsSecurityBlocked(err) {
			t.Errorf("AuthorizeURL(%q) error %v not IsSecurityBlocked", tc.raw, err)
		}
		if !errors.Is(err, tc.want) {
			t.Errorf("AuthorizeURL(%q) got %v, want %v", tc.raw, err, tc.want)
		}
	}

	// Struct-constructed malformed hosts (bypassing url.Parse).
	for _, badHost := range []string{"[127.0.0.1]", "[::1]x", "bad[host]", "api.example.com\\evil", "api.example.com\r\n"} {
		if err := p.AuthorizeURL(&url.URL{Scheme: "https", Host: badHost}); !errors.Is(err, ErrURLInvalid) {
			t.Fatalf("host %q got %v, want ErrURLInvalid", badHost, err)
		}
	}
}

func TestAuthorizeURLHostPortOfficialAndLoopbackHTTPMatrix(t *testing.T) {
	base, err := NewPolicy(PolicyConfig{
		AllowHosts: []string{"API.Example.COM.", "custom.example.com:8443", "explicit443.example.com:443", "[::1]:9443"},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Base policy does NOT allow official Anthropic host.
	anthURL, _ := url.Parse(OfficialAnthropicURL)
	if err := base.AuthorizeURL(anthURL); !errors.Is(err, ErrHostNotAllowed) {
		t.Fatalf("base policy must block api.anthropic.com, got %v", err)
	}

	// WithOfficialAnthropic creates an immutable copy allowing https://api.anthropic.com:443 only.
	anth := base.WithOfficialAnthropic()
	if err := anth.AuthorizeURL(anthURL); err != nil {
		t.Fatalf("anthropic policy should allow official URL: %v", err)
	}
	if err := base.AuthorizeURL(anthURL); !errors.Is(err, ErrHostNotAllowed) {
		t.Fatalf("WithOfficialAnthropic mutated base policy!")
	}
	uAnthDot, _ := url.Parse("https://API.ANTHROPIC.COM.:443/v1/messages")
	if !IsOfficialAnthropicURL(uAnthDot) || anth.AuthorizeURL(uAnthDot) != nil {
		t.Fatal("expected normalized official Anthropic URL with port 443 to pass")
	}
	uAnth8443, _ := url.Parse("https://api.anthropic.com:8443/v1/messages")
	if IsOfficialAnthropicURL(uAnth8443) {
		t.Fatal("non-443 Anthropic URL must not be official")
	}
	if err := anth.AuthorizeURL(uAnth8443); !errors.Is(err, ErrHostNotAllowed) {
		t.Fatalf("non-443 Anthropic URL must be blocked, got %v", err)
	}
	if IsOfficialAnthropicURL(nil) {
		t.Fatal("nil URL must not be official")
	}

	// Bare host matches default port 443 only; rejects non-default port.
	mustAllow := []string{
		"https://api.example.com/v1",
		"https://API.EXAMPLE.COM./v1",
		"https://api.example.com:443/v1",
		"https://custom.example.com:8443/v1",
		"https://explicit443.example.com/v1",
		"https://explicit443.example.com:443/v1",
	}
	for _, raw := range mustAllow {
		u, _ := url.Parse(raw)
		if err := base.AuthorizeURL(u); err != nil {
			t.Errorf("expected %q allowed, got %v", raw, err)
		}
	}

	mustBlock := []string{
		"https://api.example.com:8443/v1",
		"https://custom.example.com/v1",
		"https://custom.example.com:443/v1",
		"https://user:pass@api.example.com/v1",
	}
	for _, raw := range mustBlock {
		u, _ := url.Parse(raw)
		if err := base.AuthorizeURL(u); err == nil {
			t.Errorf("expected %q blocked", raw)
		}
	}

	// Plaintext HTTP loopback matrix.
	httpNoLoopback, _ := NewPolicy(PolicyConfig{
		AllowHosts:                []string{"127.0.0.1:8080", "localhost:8080", "example.com"},
		AllowLoopback:             false,
		AllowInsecureHTTPLoopback: true,
	})
	for _, raw := range []string{"http://127.0.0.1:8080/", "http://localhost:8080/", "http://example.com/"} {
		u, _ := url.Parse(raw)
		if err := httpNoLoopback.AuthorizeURL(u); !errors.Is(err, ErrSchemeBlocked) {
			t.Errorf("httpNoLoopback(%q) got %v, want ErrSchemeBlocked", raw, err)
		}
	}

	loopbackNoHTTP, _ := NewPolicy(PolicyConfig{
		AllowHosts:                []string{"127.0.0.1:8080", "localhost:8080"},
		AllowLoopback:             true,
		AllowInsecureHTTPLoopback: false,
	})
	for _, raw := range []string{"http://127.0.0.1:8080/", "http://localhost:8080/"} {
		u, _ := url.Parse(raw)
		if err := loopbackNoHTTP.AuthorizeURL(u); !errors.Is(err, ErrSchemeBlocked) {
			t.Errorf("loopbackNoHTTP(%q) got %v, want ErrSchemeBlocked", raw, err)
		}
	}

	loopbackHTTP, _ := NewPolicy(PolicyConfig{
		AllowHosts:                []string{"127.0.0.1:8080", "localhost:8080", "sub.localhost", "[::1]:8080", "example.com", "10.0.0.1"},
		AllowLoopback:             true,
		AllowPrivateNet:           true,
		AllowInsecureHTTPLoopback: true,
	})
	for _, raw := range []string{
		"http://127.0.0.1:8080/eval",
		"http://localhost:8080/eval",
		"http://sub.localhost/eval",
		"http://[::1]:8080/eval",
	} {
		u, _ := url.Parse(raw)
		if err := loopbackHTTP.AuthorizeURL(u); err != nil {
			t.Errorf("loopbackHTTP(%q) expected allowed, got %v", raw, err)
		}
	}
	// Non-loopback or IPv4-mapped IPv6 plaintext HTTP must remain blocked even with both flags + AllowPrivateNet!
	for _, raw := range []string{
		"http://example.com/eval",
		"http://10.0.0.1/eval",
		"http://[::ffff:127.0.0.1]:8080/eval",
	} {
		u, _ := url.Parse(raw)
		if err := loopbackHTTP.AuthorizeURL(u); !errors.Is(err, ErrSchemeBlocked) {
			t.Errorf("loopbackHTTP(%q) got %v, want ErrSchemeBlocked", raw, err)
		}
	}
	// IPv4-mapped IPv6 HTTPS must NOT match IPv4 allow-host rule even when AllowLoopback is true!
	uMapped, _ := url.Parse("https://[::ffff:127.0.0.1]:8080/eval")
	if err := loopbackHTTP.AuthorizeURL(uMapped); !errors.Is(err, ErrHostNotAllowed) {
		t.Errorf("mapped IPv6 against IPv4 rule got %v, want ErrHostNotAllowed", err)
	}
}

func TestAuthorizeIPBlocklistAndOptIns(t *testing.T) {
	defaultPol, _ := NewPolicy(PolicyConfig{})
	loopbackPol, _ := NewPolicy(PolicyConfig{AllowLoopback: true})
	privatePol, _ := NewPolicy(PolicyConfig{AllowPrivateNet: true})
	cidrPol, _ := NewPolicy(PolicyConfig{AllowCIDRs: []netip.Prefix{netip.MustParsePrefix("10.0.0.1/32")}})
	if _, err := NewPolicy(PolicyConfig{AllowCIDRs: []netip.Prefix{netip.MustParsePrefix("0.0.0.0/0")}}); err == nil {
		t.Fatalf("expected /0 wildcard CIDR to be rejected")
	}
	imdsPol, _ := NewPolicy(PolicyConfig{AllowCIDRs: []netip.Prefix{netip.MustParsePrefix("169.254.169.254/32")}})
	if err := imdsPol.AuthorizeIP(netip.MustParseAddr("169.254.169.254"), ""); !errors.Is(err, ErrIPBlocked) {
		t.Fatalf("IMDS must remain unconditionally blocked even with AllowCIDRs, got %v", err)
	}

	var nilPol *Policy
	if err := nilPol.AuthorizeIP(netip.MustParseAddr("93.184.216.34"), ""); !errors.Is(err, ErrNetworkDisabled) {
		t.Fatalf("nil policy AuthorizeIP got %v", err)
	}
	if err := defaultPol.AuthorizeIP(netip.Addr{}, ""); !errors.Is(err, ErrIPBlocked) {
		t.Fatalf("invalid IP got %v", err)
	}
	// Zone IDs are never overridable even with AllowLoopback / AllowCIDRs.
	if err := loopbackPol.AuthorizeIP(netip.MustParseAddr("::1%lo"), ""); !errors.Is(err, ErrIPBlocked) {
		t.Fatalf("zone ID on ::1 must be blocked, got %v", err)
	}
	if err := cidrPol.AuthorizeIP(netip.MustParseAddr("fe80::1%eth0"), ""); !errors.Is(err, ErrIPBlocked) {
		t.Fatalf("zone ID on fe80::1 must be blocked, got %v", err)
	}

	type ipCase struct {
		ip            string
		allowDefault  bool
		allowLoopback bool
		allowPrivate  bool
		allowMetaCIDR bool
	}
	matrix := []ipCase{
		// Public unicast
		{"93.184.216.34", true, true, true, true},
		{"1.1.1.1", true, true, true, true},
		{"2606:2800:220:1:248:1893:25c8:1946", true, true, true, true},
		{"::ffff:93.184.216.34", true, true, true, true},

		// Loopback (including IPv4-mapped IPv6)
		{"127.0.0.1", false, true, false, false},
		{"127.255.255.254", false, true, false, false},
		{"::1", false, true, false, false},
		{"::ffff:127.0.0.1", false, true, false, false},

		// Cloud metadata & link-local (unconditionally blocked even when AllowPrivateNet or AllowCIDRs is set!)
		{"169.254.169.254", false, false, false, false},
		{"169.254.169.253", false, false, false, false},
		{"169.254.0.1", false, false, false, false},
		{"::ffff:169.254.169.254", false, false, false, false},
		{"fe80::1", false, false, false, false},
		{"fd00:ec2::254", false, false, false, false},
		{"100.100.100.200", false, false, false, false},

		// Private networks (RFC 1918, CGNAT, ULA)
		{"10.0.0.1", false, false, true, true},
		{"172.16.0.1", false, false, true, false},
		{"192.168.1.1", false, false, true, false},
		{"100.64.0.1", false, false, true, false},
		{"fc00::1", false, false, true, false},
		{"fd12:3456::1", false, false, true, false},
		{"::ffff:10.0.0.1", false, false, true, true},

		// Unspecified, broadcast, multicast, reserved, doc, benchmark, NAT64, deprecated IPv6
		{"0.0.0.0", false, false, false, false},
		{"0.1.2.3", false, false, false, false},
		{"192.0.0.1", false, false, false, false},
		{"192.0.2.1", false, false, false, false},
		{"198.18.0.1", false, false, false, false},
		{"198.51.100.1", false, false, false, false},
		{"203.0.113.1", false, false, false, false},
		{"224.0.0.1", false, false, false, false},
		{"240.0.0.1", false, false, false, false},
		{"255.255.255.255", false, false, false, false},
		{"::", false, false, false, false},
		{"::127.0.0.1", false, false, false, false},
		{"::ffff:0:127.0.0.1", false, false, false, false},
		{"64:ff9b::127.0.0.1", false, false, false, false},
		{"64:ff9b:1::10.0.0.1", false, false, false, false},
		{"100::1", false, false, false, false},
		{"2001:db8::1", false, false, false, false},
		{"2001:2::1", false, false, false, false},
		{"2001:10::1", false, false, false, false},
		{"2001:20::1", false, false, false, false},
		{"fec0::1", false, false, false, false},
		{"ff02::1", false, false, false, false},
	}

	for _, tc := range matrix {
		ip := netip.MustParseAddr(tc.ip)
		checks := []struct {
			name string
			pol  *Policy
			want bool
		}{
			{"default", defaultPol, tc.allowDefault},
			{"loopback", loopbackPol, tc.allowLoopback},
			{"private", privatePol, tc.allowPrivate},
			{"metaCIDR", cidrPol, tc.allowMetaCIDR},
		}
		for _, ch := range checks {
			err := ch.pol.AuthorizeIP(ip, "")
			got := err == nil
			if got != ch.want {
				t.Errorf("%s AuthorizeIP(%s) allowed=%v (err=%v), want %v", ch.name, tc.ip, got, err, ch.want)
			}
			if !got && !errors.Is(err, ErrIPBlocked) {
				t.Errorf("%s AuthorizeIP(%s) err=%v, want ErrIPBlocked", ch.name, tc.ip, err)
			}
		}
	}
}
