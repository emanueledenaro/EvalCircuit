package netsec

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSafeDialerValidationAndRebinding(t *testing.T) {
	defaultPol, err := NewPolicy(PolicyConfig{})
	if err != nil {
		t.Fatal(err)
	}

	// Nil dialer / nil policy fails closed.
	var nilDialer *SafeDialer
	if _, err := nilDialer.DialContext(context.Background(), "tcp", "127.0.0.1:80"); !errors.Is(err, ErrNetworkDisabled) {
		t.Fatalf("nil dialer got %v, want ErrNetworkDisabled", err)
	}
	if _, err := NewSafeDialer(nil, DialerOptions{}).DialContext(context.Background(), "tcp", "127.0.0.1:80"); !errors.Is(err, ErrNetworkDisabled) {
		t.Fatalf("nil policy dialer got %v, want ErrNetworkDisabled", err)
	}

	d := NewSafeDialer(defaultPol, DialerOptions{
		Resolver: ResolverFunc(func(ctx context.Context, network, host string) ([]netip.Addr, error) {
			return nil, nil
		}),
	})
	if _, err := d.DialContext(context.Background(), "unix", "/tmp/sock"); !errors.Is(err, ErrURLInvalid) {
		t.Fatalf("unix network got %v, want ErrURLInvalid", err)
	}
	if _, err := d.DialContext(context.Background(), "tcp", "no-port"); !errors.Is(err, ErrURLInvalid) {
		t.Fatalf("missing port got %v, want ErrURLInvalid", err)
	}
	if _, err := d.DialContext(context.Background(), "tcp", "example.com:0"); !errors.Is(err, ErrURLInvalid) {
		t.Fatalf("invalid port got %v, want ErrURLInvalid", err)
	}
	if _, err := d.DialContext(context.Background(), "tcp", "0177.0.0.1:443"); !errors.Is(err, ErrURLInvalid) {
		t.Fatalf("non-canonical IP got %v, want ErrURLInvalid", err)
	}
	// Zero IPs returned from DNS fails closed.
	if _, err := d.DialContext(context.Background(), "tcp", "empty.example.test:443"); !errors.Is(err, ErrIPBlocked) {
		t.Fatalf("0-IP DNS answer got %v, want ErrIPBlocked", err)
	}

	// Resolver error & context cancellation are preserved.
	ctxCanceled, cancel := context.WithCancel(context.Background())
	cancel()
	dCanceled := NewSafeDialer(defaultPol, DialerOptions{
		Resolver: ResolverFunc(func(ctx context.Context, network, host string) ([]netip.Addr, error) {
			return nil, ctx.Err()
		}),
	})
	if _, err := dCanceled.DialContext(ctxCanceled, "tcp", "api.example.test:443"); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	// Mixed public + blocked IP in single DNS response MUST fail closed with 0 dials.
	var mixedLookups atomic.Int32
	dMixed := NewSafeDialer(defaultPol, DialerOptions{
		Resolver: ResolverFunc(func(ctx context.Context, network, host string) ([]netip.Addr, error) {
			mixedLookups.Add(1)
			return []netip.Addr{
				netip.MustParseAddr("93.184.216.34"),
				netip.MustParseAddr("169.254.169.254"),
			}, nil
		}),
	})
	if _, err := dMixed.DialContext(context.Background(), "tcp", "mixed.example.test:443"); !errors.Is(err, ErrIPBlocked) {
		t.Fatalf("mixed public+metadata IPs got %v, want ErrIPBlocked", err)
	}
	if mixedLookups.Load() != 1 {
		t.Fatalf("lookup count = %d, want 1", mixedLookups.Load())
	}

	// IPv4-mapped IPv6 returned by DNS fails closed.
	dMapped := NewSafeDialer(defaultPol, DialerOptions{
		Resolver: ResolverFunc(func(ctx context.Context, network, host string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("::ffff:127.0.0.1")}, nil
		}),
	})
	if _, err := dMapped.DialContext(context.Background(), "tcp", "mapped.example.test:443"); !errors.Is(err, ErrIPBlocked) {
		t.Fatalf("mapped loopback got %v, want ErrIPBlocked", err)
	}

	// Plaintext HTTP resolving to non-loopback public IP MUST fail closed.
	loopbackHTTPPol, _ := NewPolicy(PolicyConfig{
		AllowHosts:                []string{"localhost:8080"},
		AllowLoopback:             true,
		AllowInsecureHTTPLoopback: true,
	})
	dPlain := NewSafeDialer(loopbackHTTPPol, DialerOptions{
		Resolver: ResolverFunc(func(ctx context.Context, network, host string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
		}),
	})
	if _, err := dPlain.DialContext(withPlainHTTP(context.Background()), "tcp", "localhost:8080"); !errors.Is(err, ErrSchemeBlocked) {
		t.Fatalf("plaintext HTTP resolving to public IP got %v, want ErrSchemeBlocked", err)
	}

	// Verify net.Dialer.Control helper rejects blocked peer and plaintext non-loopback peer.
	if err := dPlain.verifyControlAddr("localhost", true, "93.184.216.34:8080"); !errors.Is(err, ErrSchemeBlocked) {
		t.Fatalf("verifyControlAddr non-loopback plain HTTP got %v", err)
	}
	if err := dPlain.verifyControlAddr("localhost", false, "169.254.169.254:80"); !errors.Is(err, ErrIPBlocked) {
		t.Fatalf("verifyControlAddr metadata IP got %v", err)
	}
	if err := dPlain.verifyControlAddr("localhost", false, "not-an-addrport"); !errors.Is(err, ErrIPBlocked) {
		t.Fatalf("verifyControlAddr malformed addr got %v", err)
	}

	// DNS rebinding flip: call 1 returns allowed 127.0.0.1, call 2 returns blocked 169.254.169.254.
	// Single-DNS dial must connect on call 1 with lookupCount == 1; a second dial must fail closed!
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}
			_ = c.Close()
		}
	}()
	_, port, _ := net.SplitHostPort(ln.Addr().String())

	var flipCalls atomic.Int32
	rebindDialer := NewSafeDialer(loopbackHTTPPol, DialerOptions{
		Resolver: ResolverFunc(func(ctx context.Context, network, host string) ([]netip.Addr, error) {
			if flipCalls.Add(1) == 1 {
				return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
			}
			return []netip.Addr{netip.MustParseAddr("169.254.169.254")}, nil
		}),
	})

	conn, err := rebindDialer.DialContext(context.Background(), "tcp", net.JoinHostPort("rebind.local", port))
	if err != nil {
		t.Fatalf("first dial failed: %v", err)
	}
	_ = conn.Close()
	if flipCalls.Load() != 1 {
		t.Fatalf("expected exactly 1 DNS lookup during first dial, got %d", flipCalls.Load())
	}

	// Second dial gets the flipped metadata IP and must fail closed pre-dial.
	if _, err := rebindDialer.DialContext(context.Background(), "tcp", net.JoinHostPort("rebind.local", port)); !errors.Is(err, ErrIPBlocked) {
		t.Fatalf("second dial after DNS rebind flip got %v, want ErrIPBlocked", err)
	}
}

func TestNewHTTPClientTLSSNIAndMinVersion(t *testing.T) {
	// Generate ephemeral self-signed ECDSA certificate for "api.mock.test" (NOT 127.0.0.1).
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "api.mock.test"},
		DNSNames:     []string{"api.mock.test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}

	var gotSNI atomic.Value
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS != nil {
			gotSNI.Store(r.TLS.ServerName)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	srv.TLS = &tls.Config{
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: priv}},
	}
	srv.StartTLS()
	defer srv.Close()

	srvURL, _ := url.Parse(srv.URL)
	_, port, _ := net.SplitHostPort(srvURL.Host)

	pool := x509.NewCertPool()
	pool.AddCert(cert)
	callerTLS := &tls.Config{
		RootCAs:    pool,
		MinVersion: tls.VersionTLS10, // intentionally weak to verify clamping without mutating callerTLS
	}

	pol, err := NewPolicy(PolicyConfig{
		AllowHosts:    []string{"api.mock.test:" + port},
		AllowLoopback: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	var lookupCalls atomic.Int32
	client := NewHTTPClient(pol, ClientOptions{
		Resolver: ResolverFunc(func(ctx context.Context, network, host string) ([]netip.Addr, error) {
			lookupCalls.Add(1)
			if host != "api.mock.test" {
				t.Errorf("unexpected DNS host %q", host)
			}
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		}),
		TLSClientConfig: callerTLS,
		Timeout:         5 * time.Second,
	})

	// Verify Proxy == nil, TLS MinVersion >= 1.2, and callerTLS not mutated.
	pt := client.Transport.(*PolicyTransport)
	tr := pt.Base.(*http.Transport)
	if tr.Proxy != nil {
		t.Fatal("Transport.Proxy must be nil")
	}
	if tr.TLSClientConfig.MinVersion < tls.VersionTLS12 {
		t.Fatalf("TLS MinVersion = %x, want >= TLS 1.2", tr.TLSClientConfig.MinVersion)
	}
	if callerTLS.MinVersion != tls.VersionTLS10 {
		t.Fatal("NewHTTPTransport mutated caller's TLSClientConfig")
	}

	resp, err := client.Get("https://api.mock.test:" + port + "/v1/eval")
	if err != nil {
		t.Fatalf("TLS request through SafeDialer failed: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "ok" {
		t.Fatalf("body = %q, want ok", string(body))
	}
	if gotSNI.Load() != "api.mock.test" {
		t.Fatalf("TLS ServerName = %v, want api.mock.test", gotSNI.Load())
	}
	if lookupCalls.Load() != 1 {
		t.Fatalf("DNS lookups = %d, want 1", lookupCalls.Load())
	}
}

func TestNewHTTPClientIgnoresProxyEnv(t *testing.T) {
	var proxyHits atomic.Int32
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer proxySrv.Close()

	t.Setenv("HTTP_PROXY", proxySrv.URL)
	t.Setenv("HTTPS_PROXY", proxySrv.URL)
	t.Setenv("http_proxy", proxySrv.URL)
	t.Setenv("https_proxy", proxySrv.URL)

	var targetHits atomic.Int32
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		_, _ = w.Write([]byte("direct"))
	}))
	defer targetSrv.Close()

	u, _ := url.Parse(targetSrv.URL)
	pol, err := NewPolicy(PolicyConfig{
		AllowHosts:                []string{u.Host},
		AllowLoopback:             true,
		AllowInsecureHTTPLoopback: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	client := NewHTTPClient(pol, ClientOptions{Timeout: 5 * time.Second})
	resp, err := client.Get(targetSrv.URL)
	if err != nil {
		t.Fatalf("direct request failed: %v", err)
	}
	_ = resp.Body.Close()
	if proxyHits.Load() != 0 {
		t.Fatalf("proxy received %d requests, want 0", proxyHits.Load())
	}
	if targetHits.Load() != 1 {
		t.Fatalf("target received %d requests, want 1", targetHits.Load())
	}
}

func TestNewHTTPClientBlocksAllRedirectsWithoutHeaderLeak(t *testing.T) {
	var targetHits atomic.Int32
	var leakedAuth atomic.Value
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		leakedAuth.Store(r.Header.Get("Authorization") + "|" + r.Header.Get("x-api-key"))
		w.WriteHeader(http.StatusOK)
	}))
	defer targetSrv.Close()

	var statusCode atomic.Int32
	var omitLocation atomic.Bool
	redirSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !omitLocation.Load() {
			w.Header().Set("Location", targetSrv.URL+"/steal?secret_q=leakme")
		}
		w.WriteHeader(int(statusCode.Load()))
	}))
	defer redirSrv.Close()

	uTarget, _ := url.Parse(targetSrv.URL)
	uRedir, _ := url.Parse(redirSrv.URL)
	pol, err := NewPolicy(PolicyConfig{
		AllowHosts:                []string{uTarget.Host, uRedir.Host},
		AllowLoopback:             true,
		AllowInsecureHTTPLoopback: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	client := NewHTTPClient(pol, ClientOptions{Timeout: 5 * time.Second})

	cases := []struct {
		name         string
		code         int
		omitLocation bool
		nonReplay    bool
	}{
		{"301", http.StatusMovedPermanently, false, false},
		{"302", http.StatusFound, false, false},
		{"302_no_location", http.StatusFound, true, false},
		{"303", http.StatusSeeOther, false, false},
		{"307_replayable", http.StatusTemporaryRedirect, false, false},
		{"307_non_replayable_body", http.StatusTemporaryRedirect, false, true},
		{"308", http.StatusPermanentRedirect, false, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			statusCode.Store(int32(tc.code))
			omitLocation.Store(tc.omitLocation)

			var body io.Reader
			if tc.nonReplay {
				// io.NopCloser prevents http.NewRequest from setting GetBody.
				body = io.NopCloser(bytes.NewBufferString(`{"hello":"world"}`))
			} else {
				body = bytes.NewReader([]byte(`{"hello":"world"}`))
			}
			req, err := http.NewRequest(http.MethodPost, redirSrv.URL+"/start", body)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer synthetic-secret-xyz")
			req.Header.Set("x-api-key", "synthetic-anth-xyz")

			resp, err := client.Do(req)
			if resp != nil {
				_ = resp.Body.Close()
			}
			if err == nil {
				t.Fatalf("status %d redirect was not blocked", tc.code)
			}
			if !errors.Is(err, ErrRedirectBlocked) || !IsSecurityBlocked(err) {
				t.Fatalf("status %d error = %v, want ErrRedirectBlocked", tc.code, err)
			}
			if strings.Contains(err.Error(), "synthetic-secret-xyz") || strings.Contains(err.Error(), "leakme") {
				t.Fatalf("redirect error leaked secret or untrusted Location query: %v", err)
			}
			if targetHits.Load() != 0 {
				t.Fatalf("redirect target received %d hits, want 0", targetHits.Load())
			}
			if leakedAuth.Load() != nil {
				t.Fatalf("redirect target observed headers: %v", leakedAuth.Load())
			}
		})
	}

	// Verify BlockRedirects directly and PolicyTransport fail-closed nil checks.
	if err := BlockRedirects(nil, nil); !errors.Is(err, ErrRedirectBlocked) {
		t.Fatalf("BlockRedirects got %v", err)
	}
	var nilPT *PolicyTransport
	if _, err := nilPT.RoundTrip(nil); !errors.Is(err, ErrNetworkDisabled) {
		t.Fatalf("nil PolicyTransport got %v", err)
	}
	pt := &PolicyTransport{Base: http.DefaultTransport, Policy: pol}
	if _, err := pt.RoundTrip(nil); !errors.Is(err, ErrURLInvalid) {
		t.Fatalf("nil request got %v", err)
	}
}
