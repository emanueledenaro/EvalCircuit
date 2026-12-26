package netsec

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"syscall"
	"time"
)

// Resolver abstracts DNS resolution so callers and tests can inject deterministic resolvers.
// *net.Resolver (including net.DefaultResolver) implements this interface directly.
type Resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// ResolverFunc adapts a function to the Resolver interface.
type ResolverFunc func(ctx context.Context, network, host string) ([]netip.Addr, error)

// LookupNetIP invokes f(ctx, network, host).
func (f ResolverFunc) LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error) {
	return f(ctx, network, host)
}

// DialerOptions configures SafeDialer.
type DialerOptions struct {
	Resolver    Resolver
	DialTimeout time.Duration
	KeepAlive   time.Duration
}

// ClientOptions configures NewHTTPTransport and NewHTTPClient.
type ClientOptions struct {
	Resolver        Resolver
	DialTimeout     time.Duration
	KeepAlive       time.Duration
	TLSClientConfig *tls.Config
	Timeout         time.Duration
}

type plainHTTPContextKey struct{}

func withPlainHTTP(ctx context.Context) context.Context {
	return context.WithValue(ctx, plainHTTPContextKey{}, true)
}

func isPlainHTTP(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(plainHTTPContextKey{}).(bool)
	return v
}

// SafeDialer enforces single-DNS resolution, all-IP pre-dial authorization, direct IP dialing,
// and net.Dialer.Control peer-IP re-verification to defend against SSRF and DNS rebinding.
type SafeDialer struct {
	policy    NetworkPolicy
	resolver  Resolver
	timeout   time.Duration
	keepAlive time.Duration
}

// NewSafeDialer creates a SafeDialer bound to policy.
func NewSafeDialer(policy NetworkPolicy, opts DialerOptions) *SafeDialer {
	resolver := opts.Resolver
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	timeout := opts.DialTimeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	keepAlive := opts.KeepAlive
	if keepAlive <= 0 {
		keepAlive = 30 * time.Second
	}
	return &SafeDialer{
		policy:    policy,
		resolver:  resolver,
		timeout:   timeout,
		keepAlive: keepAlive,
	}
}

// DialContext resolves host at most once, authorizes every returned IP (failing closed if any
// IP is disallowed or none are returned), dials the validated IP literal directly, and re-checks
// the peer address inside net.Dialer.Control.
func (d *SafeDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	if d == nil || d.policy == nil {
		return nil, &SecurityError{Cause: ErrNetworkDisabled, Message: "network policy is not configured"}
	}

	var ipNetwork string
	switch network {
	case "tcp":
		ipNetwork = "ip"
	case "tcp4":
		ipNetwork = "ip4"
	case "tcp6":
		ipNetwork = "ip6"
	default:
		return nil, &SecurityError{Cause: ErrURLInvalid, Message: fmt.Sprintf("network %q is not allowed", network)}
	}

	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, &SecurityError{Cause: ErrURLInvalid, Message: "invalid dial address"}
	}
	if err := validatePort(port); err != nil {
		return nil, &SecurityError{Cause: ErrURLInvalid, Message: err.Error()}
	}
	if host == "" || hasControlChar(host) || strings.ContainsAny(host, " \t\\%") {
		return nil, &SecurityError{Cause: ErrURLInvalid, Message: "invalid dial host"}
	}

	var (
		normHost string
		addrs    []netip.Addr
	)
	if parsedIP, parseErr := netip.ParseAddr(host); parseErr == nil {
		if parsedIP.Zone() != "" {
			return nil, &SecurityError{Cause: ErrIPBlocked, Message: "IPv6 zone IDs are blocked by network policy"}
		}
		normHost = parsedIP.String()
		addrs = []netip.Addr{parsedIP}
	} else {
		normHost, err = normalizeHostname(host)
		if err != nil {
			return nil, &SecurityError{Cause: ErrURLInvalid, Message: err.Error()}
		}
		addrs, err = d.resolver.LookupNetIP(ctx, ipNetwork, normHost)
		if err != nil {
			return nil, err
		}
		if len(addrs) == 0 {
			return nil, &SecurityError{Cause: ErrIPBlocked, Message: "DNS resolution returned no IP addresses"}
		}
	}

	plainHTTP := isPlainHTTP(ctx)
	validated := make([]netip.Addr, 0, len(addrs))
	for _, ip := range addrs {
		if err := d.policy.AuthorizeIP(ip, normHost); err != nil {
			return nil, err
		}
		unmapped := ip.Unmap()
		if plainHTTP && !unmapped.IsLoopback() {
			return nil, &SecurityError{
				Cause:   ErrSchemeBlocked,
				Message: fmt.Sprintf("plaintext HTTP target %q resolved to non-loopback IP %s", normHost, unmapped.String()),
			}
		}
		validated = append(validated, unmapped)
	}

	netDialer := &net.Dialer{
		Timeout:   d.timeout,
		KeepAlive: d.keepAlive,
		Control: func(_, ctrlAddr string, _ syscall.RawConn) error {
			return d.verifyControlAddr(normHost, plainHTTP, ctrlAddr)
		},
	}

	var lastErr error
	for _, ip := range validated {
		if ctx != nil && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		dialNet := "tcp4"
		if ip.Is6() {
			dialNet = "tcp6"
		}
		// Dial the validated IP literal directly so net.Dialer never performs a second DNS lookup.
		conn, dialErr := netDialer.DialContext(ctx, dialNet, net.JoinHostPort(ip.String(), port))
		if dialErr == nil {
			return conn, nil
		}
		if IsSecurityBlocked(dialErr) || (ctx != nil && ctx.Err() != nil) {
			return nil, dialErr
		}
		lastErr = dialErr
	}
	return nil, lastErr
}

func (d *SafeDialer) verifyControlAddr(normHost string, plainHTTP bool, ctrlAddr string) error {
	ap, err := netip.ParseAddrPort(ctrlAddr)
	if err != nil {
		return &SecurityError{Cause: ErrIPBlocked, Message: "failed to verify peer IP address"}
	}
	if err := d.policy.AuthorizeIP(ap.Addr(), normHost); err != nil {
		return err
	}
	if plainHTTP && !ap.Addr().Unmap().IsLoopback() {
		return &SecurityError{
			Cause:   ErrSchemeBlocked,
			Message: "plaintext HTTP peer address is not loopback",
		}
	}
	return nil
}

// BlockRedirects is an http.Client.CheckRedirect callback that refuses all HTTP redirects
// with a typed security error.
func BlockRedirects(_ *http.Request, _ []*http.Request) error {
	return &SecurityError{
		Cause:   ErrRedirectBlocked,
		Message: "HTTP redirect blocked by network policy",
	}
}

// PolicyTransport wraps an http.RoundTripper to enforce NetworkPolicy.AuthorizeURL on every
// request and block all HTTP 3xx responses before headers or cookies can be forwarded.
type PolicyTransport struct {
	Base   http.RoundTripper
	Policy NetworkPolicy
}

// RoundTrip enforces URL authorization, marks plaintext HTTP requests in context for the
// dialer's loopback re-check, and rejects all 3xx responses with ErrRedirectBlocked.
func (pt *PolicyTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if pt == nil || pt.Policy == nil || pt.Base == nil {
		return nil, &SecurityError{Cause: ErrNetworkDisabled, Message: "network policy transport is not configured"}
	}
	if req == nil || req.URL == nil {
		return nil, &SecurityError{Cause: ErrURLInvalid, Message: "request URL is nil"}
	}
	if err := pt.Policy.AuthorizeURL(req.URL); err != nil {
		return nil, err
	}

	outReq := req
	if strings.EqualFold(req.URL.Scheme, "http") {
		outReq = req.Clone(withPlainHTTP(req.Context()))
	}

	resp, err := pt.Base.RoundTrip(outReq)
	if err != nil {
		return nil, err
	}
	if resp != nil && resp.StatusCode >= 300 && resp.StatusCode < 400 {
		if resp.Body != nil {
			_ = resp.Body.Close()
		}
		return nil, &SecurityError{
			Cause:   ErrRedirectBlocked,
			Message: fmt.Sprintf("HTTP %d redirect blocked by network policy", resp.StatusCode),
		}
	}
	return resp, nil
}

// NewHTTPTransport builds a hardened *http.Transport with Proxy disabled, TLS >= 1.2,
// single-DNS SafeDialer, preserved TLS SNI (DialTLSContext == nil), and pooled connections.
func NewHTTPTransport(policy NetworkPolicy, opts ClientOptions) *http.Transport {
	var tlsCfg *tls.Config
	if opts.TLSClientConfig != nil {
		tlsCfg = opts.TLSClientConfig.Clone()
	} else {
		tlsCfg = &tls.Config{}
	}
	if tlsCfg.MinVersion < tls.VersionTLS12 {
		tlsCfg.MinVersion = tls.VersionTLS12
	}

	dialer := NewSafeDialer(policy, DialerOptions{
		Resolver:    opts.Resolver,
		DialTimeout: opts.DialTimeout,
		KeepAlive:   opts.KeepAlive,
	})

	return &http.Transport{
		Proxy:                 nil, // Never honor HTTP_PROXY/HTTPS_PROXY environment overrides.
		DialContext:           dialer.DialContext,
		DialTLSContext:        nil, // Preserve net/http TLS SNI & x509 verification against original hostname.
		TLSClientConfig:       tlsCfg,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          128,
		MaxIdleConnsPerHost:   64,
		MaxConnsPerHost:       64,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
}

// NewHTTPClient creates a fail-closed *http.Client combining PolicyTransport,
// NewHTTPTransport, and BlockRedirects.
func NewHTTPClient(policy NetworkPolicy, opts ClientOptions) *http.Client {
	tr := NewHTTPTransport(policy, opts)
	return &http.Client{
		Timeout:       opts.Timeout,
		Transport:     &PolicyTransport{Base: tr, Policy: policy},
		CheckRedirect: BlockRedirects,
	}
}
