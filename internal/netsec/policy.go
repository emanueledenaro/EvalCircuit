package netsec

import (
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

const (
	// OfficialAnthropicHost is the canonical host authorized for Anthropic API calls when enabled.
	OfficialAnthropicHost = "api.anthropic.com"
	// OfficialAnthropicURL is the default Anthropic Messages API endpoint.
	OfficialAnthropicURL = "https://api.anthropic.com/v1/messages"
)

// NetworkPolicy authorizes target URLs and resolved IP addresses before network I/O.
type NetworkPolicy interface {
	AuthorizeURL(u *url.URL) error
	AuthorizeIP(ip netip.Addr, host string) error
}

// PolicyConfig defines explicit opt-ins over a fail-closed default network policy.
type PolicyConfig struct {
	AllowHosts                []string
	AllowOfficialAnthropic    bool
	AllowLoopback             bool
	AllowPrivateNet           bool
	AllowCIDRs                []netip.Prefix
	AllowInsecureHTTPLoopback bool
}

type hostRule struct {
	host string
	port string // empty means default port for scheme (443 for https, 80 for http)
}

// Policy is an immutable, concurrency-safe NetworkPolicy implementation.
type Policy struct {
	allowHosts                []hostRule
	allowOfficialAnthropic    bool
	allowLoopback             bool
	allowPrivateNet           bool
	allowCIDRs                []netip.Prefix
	allowInsecureHTTPLoopback bool
}

var (
	metadataAndLinkLocalPrefixes = []netip.Prefix{
		netip.MustParsePrefix("169.254.0.0/16"),     // IPv4 link-local & AWS/GCP/Azure/Oracle/DO IMDS
		netip.MustParsePrefix("fe80::/10"),          // IPv6 link-local unicast
		netip.MustParsePrefix("fd00:ec2::254/128"),  // AWS EC2 IPv6 IMDS (within ULA)
		netip.MustParsePrefix("100.100.100.200/32"), // Alibaba Cloud IMDS (within CGNAT)
	}

	privateNetPrefixes = []netip.Prefix{
		netip.MustParsePrefix("10.0.0.0/8"),     // RFC 1918
		netip.MustParsePrefix("172.16.0.0/12"),  // RFC 1918
		netip.MustParsePrefix("192.168.0.0/16"), // RFC 1918
		netip.MustParsePrefix("100.64.0.0/10"),  // RFC 6598 CGNAT
		netip.MustParsePrefix("fc00::/7"),       // RFC 4193 IPv6 ULA
	}

	alwaysBlockedPrefixes = []netip.Prefix{
		// IPv4 unspecified, reserved, documentation, benchmarking, multicast, broadcast
		netip.MustParsePrefix("0.0.0.0/8"),
		netip.MustParsePrefix("192.0.0.0/24"),
		netip.MustParsePrefix("192.0.2.0/24"),
		netip.MustParsePrefix("198.18.0.0/15"),
		netip.MustParsePrefix("198.51.100.0/24"),
		netip.MustParsePrefix("203.0.113.0/24"),
		netip.MustParsePrefix("224.0.0.0/4"),
		netip.MustParsePrefix("240.0.0.0/4"),
		netip.MustParsePrefix("255.255.255.255/32"),
		// IPv6 unspecified, deprecated IPv4-compatible/translated, NAT64, discard, doc, benchmark, ORCHID, site-local, multicast
		netip.MustParsePrefix("::/128"),
		netip.MustParsePrefix("::/96"),
		netip.MustParsePrefix("::ffff:0:0/96"),
		netip.MustParsePrefix("::ffff:0:0:0/96"),
		netip.MustParsePrefix("64:ff9b::/96"),
		netip.MustParsePrefix("64:ff9b:1::/48"),
		netip.MustParsePrefix("100::/64"),
		netip.MustParsePrefix("2001:db8::/32"),
		netip.MustParsePrefix("2001:2::/48"),
		netip.MustParsePrefix("2001:10::/28"),
		netip.MustParsePrefix("2001:20::/28"),
		netip.MustParsePrefix("fec0::/10"),
		netip.MustParsePrefix("ff00::/8"),
	}
)

// NewPolicy validates cfg and compiles an immutable fail-closed Policy.
func NewPolicy(cfg PolicyConfig) (*Policy, error) {
	rules := make([]hostRule, 0, len(cfg.AllowHosts))
	for _, raw := range cfg.AllowHosts {
		rule, err := parseAllowHostRule(raw)
		if err != nil {
			return nil, err
		}
		rules = append(rules, rule)
	}

	cidrs := make([]netip.Prefix, 0, len(cfg.AllowCIDRs))
	for _, p := range cfg.AllowCIDRs {
		if !p.IsValid() {
			return nil, fmt.Errorf("invalid allow CIDR prefix")
		}
		if p.Addr().Zone() != "" {
			return nil, fmt.Errorf("allow CIDR %q must not include an IPv6 zone ID", p.String())
		}
		if p.Addr().Is4In6() {
			return nil, fmt.Errorf("IPv4-mapped IPv6 CIDR %q is not allowed; use IPv4 CIDR notation", p.String())
		}
		if p.Bits() == 0 {
			return nil, fmt.Errorf("wildcard allow CIDR %q (/0) is not allowed", p.String())
		}
		cidrs = append(cidrs, p.Masked())
	}

	return &Policy{
		allowHosts:                rules,
		allowOfficialAnthropic:    cfg.AllowOfficialAnthropic,
		allowLoopback:             cfg.AllowLoopback,
		allowPrivateNet:           cfg.AllowPrivateNet,
		allowCIDRs:                cidrs,
		allowInsecureHTTPLoopback: cfg.AllowInsecureHTTPLoopback,
	}, nil
}

// WithOfficialAnthropic returns a shallow immutable copy that also authorizes
// https://api.anthropic.com (port 443) without modifying p.
func (p *Policy) WithOfficialAnthropic() *Policy {
	if p == nil {
		return &Policy{allowOfficialAnthropic: true}
	}
	cp := *p
	cp.allowOfficialAnthropic = true
	return &cp
}

// ParseCIDRs parses repeated and/or comma-separated CIDR strings into masked prefixes.
func ParseCIDRs(entries []string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, entry := range entries {
		if entry == "" {
			return nil, fmt.Errorf("empty CIDR entry")
		}
		for _, seg := range strings.Split(entry, ",") {
			if hasControlChar(seg) {
				return nil, fmt.Errorf("CIDR contains control character")
			}
			trimmed := strings.Trim(seg, " ")
			if trimmed == "" {
				return nil, fmt.Errorf("empty CIDR segment in %q", entry)
			}
			if strings.Contains(trimmed, "%") {
				return nil, fmt.Errorf("CIDR %q must not include an IPv6 zone ID", trimmed)
			}
			p, err := netip.ParsePrefix(trimmed)
			if err != nil {
				return nil, fmt.Errorf("invalid CIDR %q: %w", trimmed, err)
			}
			if !p.IsValid() || p.Addr().Zone() != "" {
				return nil, fmt.Errorf("invalid CIDR %q", trimmed)
			}
			if p.Addr().Is4In6() {
				return nil, fmt.Errorf("IPv4-mapped IPv6 CIDR %q is not allowed; use IPv4 CIDR notation", trimmed)
			}
			out = append(out, p.Masked())
		}
	}
	return out, nil
}

// ValidateAllowHosts parses repeated and/or comma-separated allow-host entries and returns
// canonical host or host:port strings suitable for PolicyConfig.AllowHosts.
func ValidateAllowHosts(entries []string) ([]string, error) {
	var out []string
	for _, entry := range entries {
		if entry == "" {
			return nil, fmt.Errorf("empty allow-host entry")
		}
		for _, seg := range strings.Split(entry, ",") {
			rule, err := parseAllowHostRule(seg)
			if err != nil {
				return nil, err
			}
			if rule.port != "" {
				out = append(out, net.JoinHostPort(rule.host, rule.port))
			} else {
				out = append(out, rule.host)
			}
		}
	}
	return out, nil
}

// IsOfficialAnthropicURL reports whether u targets https://api.anthropic.com on port 443
// without userinfo, opaque parts, or ambiguous host syntax.
func IsOfficialAnthropicURL(u *url.URL) bool {
	if u == nil || !strings.EqualFold(u.Scheme, "https") {
		return false
	}
	normHost, rawPort, parsedIP, err := parseURLHostPort(u)
	if err != nil || parsedIP.IsValid() {
		return false
	}
	return normHost == OfficialAnthropicHost && (rawPort == "" || rawPort == "443")
}

// AuthorizeURL validates URL structure, scheme, pre-dial IP/loopback rules, and host[:port] allowlists.
func (p *Policy) AuthorizeURL(u *url.URL) error {
	if p == nil {
		return &SecurityError{Cause: ErrNetworkDisabled, Message: "network policy is not configured"}
	}
	normHost, rawPort, parsedIP, err := parseURLHostPort(u)
	if err != nil {
		return err
	}

	scheme := strings.ToLower(u.Scheme)
	var defaultPort string
	switch scheme {
	case "https":
		defaultPort = "443"
	case "http":
		if !p.allowInsecureHTTPLoopback || !p.allowLoopback || !isLoopbackHost(normHost, parsedIP) {
			return &SecurityError{
				Cause:   ErrSchemeBlocked,
				Message: "plaintext HTTP is blocked unless --allow-loopback and --allow-insecure-http-loopback are set for a loopback target",
			}
		}
		defaultPort = "80"
	default:
		return &SecurityError{
			Cause:   ErrSchemeBlocked,
			Message: fmt.Sprintf("URL scheme %q is not allowed", u.Scheme),
		}
	}

	effectivePort := rawPort
	if effectivePort == "" {
		effectivePort = defaultPort
	}

	// Enforce literal IP and localhost rules pre-dial so even mocked transports fail closed.
	if parsedIP.IsValid() {
		if err := p.AuthorizeIP(parsedIP, normHost); err != nil {
			return err
		}
	} else if isLocalhostName(normHost) && !p.allowLoopback {
		return &SecurityError{
			Cause:   ErrIPBlocked,
			Message: fmt.Sprintf("loopback host %q is blocked by network policy", normHost),
		}
	}

	if p.allowOfficialAnthropic && scheme == "https" && normHost == OfficialAnthropicHost && effectivePort == "443" {
		return nil
	}

	for _, rule := range p.allowHosts {
		if rule.host != normHost {
			continue
		}
		if rule.port != "" {
			if effectivePort == rule.port {
				return nil
			}
			continue
		}
		if effectivePort == defaultPort {
			return nil
		}
	}

	return &SecurityError{
		Cause:   ErrHostNotAllowed,
		Message: fmt.Sprintf("host %q (port %s) is not allowed by network policy", normHost, effectivePort),
	}
}

// AuthorizeIP validates an IP address against the fail-closed IP blocklist and explicit opt-ins.
func (p *Policy) AuthorizeIP(ip netip.Addr, host string) error {
	if p == nil {
		return &SecurityError{Cause: ErrNetworkDisabled, Message: "network policy is not configured"}
	}
	if !ip.IsValid() {
		return &SecurityError{Cause: ErrIPBlocked, Message: "invalid IP address"}
	}
	if ip.Zone() != "" {
		return &SecurityError{Cause: ErrIPBlocked, Message: "IPv6 zone IDs are blocked by network policy"}
	}

	// Unmap IPv4-mapped IPv6 addresses (for example ::ffff:127.0.0.1) before all range checks.
	ip = ip.Unmap()

	// Cloud metadata & link-local unicast remain unconditionally blocked, even if AllowCIDRs or AllowPrivateNet is set.
	if ip.IsLinkLocalUnicast() || matchesAnyPrefix(ip, metadataAndLinkLocalPrefixes) {
		return &SecurityError{Cause: ErrIPBlocked, Message: fmt.Sprintf("link-local or metadata IP %s is blocked by network policy", ip.String())}
	}

	for _, pfx := range p.allowCIDRs {
		if pfx.Contains(ip) {
			return nil
		}
	}

	// Check loopback before ::/96 so AllowLoopback allows ::1 while keeping ::/96 blocked.
	if ip.IsLoopback() {
		if p.allowLoopback {
			return nil
		}
		return &SecurityError{Cause: ErrIPBlocked, Message: fmt.Sprintf("loopback IP %s is blocked by network policy", ip.String())}
	}

	if matchesAnyPrefix(ip, privateNetPrefixes) {
		if p.allowPrivateNet {
			return nil
		}
		return &SecurityError{Cause: ErrIPBlocked, Message: fmt.Sprintf("private network IP %s is blocked by network policy", ip.String())}
	}

	if ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() || matchesAnyPrefix(ip, alwaysBlockedPrefixes) {
		return &SecurityError{Cause: ErrIPBlocked, Message: fmt.Sprintf("reserved or non-global IP %s is blocked by network policy", ip.String())}
	}

	return nil
}

func matchesAnyPrefix(ip netip.Addr, prefixes []netip.Prefix) bool {
	for _, pfx := range prefixes {
		if pfx.Contains(ip) {
			return true
		}
	}
	return false
}

func isLocalhostName(normHost string) bool {
	return normHost == "localhost" || strings.HasSuffix(normHost, ".localhost")
}

func isLoopbackHost(normHost string, parsedIP netip.Addr) bool {
	if isLocalhostName(normHost) {
		return true
	}
	// Reject IPv4-mapped IPv6 literals (for example http://[::ffff:127.0.0.1]/) for plaintext HTTP.
	return parsedIP.IsValid() && !parsedIP.Is4In6() && parsedIP.IsLoopback()
}

func parseURLHostPort(u *url.URL) (normHost, rawPort string, parsedIP netip.Addr, err error) {
	if u == nil {
		return "", "", netip.Addr{}, &SecurityError{Cause: ErrURLInvalid, Message: "target URL is nil"}
	}
	if u.Opaque != "" {
		return "", "", netip.Addr{}, &SecurityError{Cause: ErrURLInvalid, Message: "opaque URLs are not allowed"}
	}
	if u.User != nil {
		return "", "", netip.Addr{}, &SecurityError{Cause: ErrURLInvalid, Message: "URL userinfo is not allowed"}
	}
	if u.Host == "" {
		return "", "", netip.Addr{}, &SecurityError{Cause: ErrURLInvalid, Message: "target URL host is empty"}
	}
	for i := 0; i < len(u.Host); i++ {
		c := u.Host[i]
		if c < 0x20 || c == 0x7f || c == ' ' || c == '\\' || c == '%' {
			return "", "", netip.Addr{}, &SecurityError{Cause: ErrURLInvalid, Message: "target URL host contains forbidden characters"}
		}
	}

	if strings.HasPrefix(u.Host, "[") {
		end := strings.IndexByte(u.Host, ']')
		if end <= 1 {
			return "", "", netip.Addr{}, &SecurityError{Cause: ErrURLInvalid, Message: "malformed bracketed IPv6 host"}
		}
		inside := u.Host[1:end]
		rest := u.Host[end+1:]
		if rest != "" {
			if !strings.HasPrefix(rest, ":") {
				return "", "", netip.Addr{}, &SecurityError{Cause: ErrURLInvalid, Message: "unexpected characters after bracketed IPv6 host"}
			}
			rawPort = rest[1:]
			if err := validatePort(rawPort); err != nil {
				return "", "", netip.Addr{}, &SecurityError{Cause: ErrURLInvalid, Message: err.Error()}
			}
		}
		addr, parseErr := netip.ParseAddr(inside)
		if parseErr != nil || !addr.Is6() || addr.Zone() != "" {
			return "", "", netip.Addr{}, &SecurityError{Cause: ErrURLInvalid, Message: "invalid bracketed IPv6 literal"}
		}
		return addr.String(), rawPort, addr, nil
	}

	if strings.ContainsAny(u.Host, "[]") {
		return "", "", netip.Addr{}, &SecurityError{Cause: ErrURLInvalid, Message: "malformed brackets in URL host"}
	}

	rawHost := u.Host
	if strings.Contains(u.Host, ":") {
		h, p, splitErr := net.SplitHostPort(u.Host)
		if splitErr != nil {
			return "", "", netip.Addr{}, &SecurityError{Cause: ErrURLInvalid, Message: "invalid host:port in URL"}
		}
		if err := validatePort(p); err != nil {
			return "", "", netip.Addr{}, &SecurityError{Cause: ErrURLInvalid, Message: err.Error()}
		}
		rawHost = h
		rawPort = p
	}

	if rawHost == "" {
		return "", "", netip.Addr{}, &SecurityError{Cause: ErrURLInvalid, Message: "target URL host is empty"}
	}

	if addr, parseErr := netip.ParseAddr(rawHost); parseErr == nil {
		if !addr.Is4() || addr.Zone() != "" {
			return "", "", netip.Addr{}, &SecurityError{Cause: ErrURLInvalid, Message: "invalid IP literal in URL host"}
		}
		return addr.String(), rawPort, addr, nil
	}

	norm, normErr := normalizeHostname(rawHost)
	if normErr != nil {
		return "", "", netip.Addr{}, &SecurityError{Cause: ErrURLInvalid, Message: normErr.Error()}
	}
	return norm, rawPort, netip.Addr{}, nil
}

func parseAllowHostRule(raw string) (hostRule, error) {
	if hasControlChar(raw) {
		return hostRule{}, fmt.Errorf("invalid allow-host entry: contains control character")
	}
	s := strings.Trim(raw, " ")
	if s == "" {
		return hostRule{}, fmt.Errorf("invalid allow-host entry: empty host")
	}
	if strings.Contains(s, "://") || strings.ContainsAny(s, " \t*/\\@?#%") {
		return hostRule{}, fmt.Errorf("invalid allow-host entry %q: must be host or host:port without scheme, path, wildcard, or userinfo", s)
	}

	// Bracketed IPv6: [::1] or [::1]:8443
	if strings.HasPrefix(s, "[") {
		end := strings.IndexByte(s, ']')
		if end <= 1 {
			return hostRule{}, fmt.Errorf("invalid allow-host IPv6 entry %q", s)
		}
		inside := s[1:end]
		rest := s[end+1:]
		var port string
		if rest != "" {
			if !strings.HasPrefix(rest, ":") {
				return hostRule{}, fmt.Errorf("invalid allow-host IPv6 entry %q", s)
			}
			port = rest[1:]
			if err := validatePort(port); err != nil {
				return hostRule{}, fmt.Errorf("invalid allow-host %q: %w", s, err)
			}
		}
		addr, err := netip.ParseAddr(inside)
		if err != nil || !addr.Is6() || addr.Zone() != "" {
			return hostRule{}, fmt.Errorf("invalid allow-host IPv6 literal %q", s)
		}
		if addr.Is4In6() {
			return hostRule{}, fmt.Errorf("IPv4-mapped IPv6 host %q is not allowed; use canonical IPv4", s)
		}
		return hostRule{host: addr.String(), port: port}, nil
	}

	if strings.ContainsAny(s, "[]") {
		return hostRule{}, fmt.Errorf("invalid allow-host entry %q: malformed brackets", s)
	}

	// Bare IPv4 or unbracketed bare IPv6 (for example 127.0.0.1 or ::1)
	if addr, err := netip.ParseAddr(s); err == nil {
		if addr.Zone() != "" {
			return hostRule{}, fmt.Errorf("invalid allow-host %q: zone IDs are not allowed", s)
		}
		if addr.Is4In6() {
			return hostRule{}, fmt.Errorf("IPv4-mapped IPv6 host %q is not allowed; use canonical IPv4", s)
		}
		return hostRule{host: addr.String()}, nil
	}

	// host:port (IPv4 or hostname with port)
	if strings.Contains(s, ":") {
		h, p, err := net.SplitHostPort(s)
		if err != nil {
			return hostRule{}, fmt.Errorf("invalid allow-host %q: %w", s, err)
		}
		if err := validatePort(p); err != nil {
			return hostRule{}, fmt.Errorf("invalid allow-host %q: %w", s, err)
		}
		if h == "" {
			return hostRule{}, fmt.Errorf("invalid allow-host %q: empty host", s)
		}
		if addr, err := netip.ParseAddr(h); err == nil {
			if !addr.Is4() || addr.Zone() != "" {
				return hostRule{}, fmt.Errorf("invalid allow-host %q: IPv6 with port must use brackets", s)
			}
			return hostRule{host: addr.String(), port: p}, nil
		}
		norm, err := normalizeHostname(h)
		if err != nil {
			return hostRule{}, fmt.Errorf("invalid allow-host %q: %w", s, err)
		}
		return hostRule{host: norm, port: p}, nil
	}

	norm, err := normalizeHostname(s)
	if err != nil {
		return hostRule{}, fmt.Errorf("invalid allow-host %q: %w", s, err)
	}
	return hostRule{host: norm}, nil
}

func normalizeHostname(raw string) (string, error) {
	if raw == "" {
		return "", fmt.Errorf("empty hostname")
	}
	h := strings.ToLower(raw)
	// Allow at most one trailing DNS root dot.
	h = strings.TrimSuffix(h, ".")
	if h == "" || strings.HasPrefix(h, ".") || strings.HasSuffix(h, ".") || len(h) > 253 {
		return "", fmt.Errorf("invalid hostname %q", raw)
	}
	labels := strings.Split(h, ".")
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 {
			return "", fmt.Errorf("invalid hostname label in %q", raw)
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return "", fmt.Errorf("invalid hostname label in %q", raw)
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_') {
				return "", fmt.Errorf("invalid character in hostname %q", raw)
			}
		}
	}
	if isNonCanonicalIPLiteral(labels) {
		return "", fmt.Errorf("non-canonical IP literal %q is not allowed", raw)
	}
	return h, nil
}

// isNonCanonicalIPLiteral detects dotted/single integer IPv4 notations such as
// octal (0177.0.0.1), hex (0x7f000001, 0x7f.0.0.1), decimal (2130706433),
// and shorthand (127.1, 127.0.1) that bypass naive string checks.
func isNonCanonicalIPLiteral(labels []string) bool {
	if len(labels) == 0 || len(labels) > 4 {
		return false
	}
	for _, label := range labels {
		if !isIntegerLabel(label) {
			return false
		}
	}
	return true
}

func isIntegerLabel(label string) bool {
	if label == "" {
		return false
	}
	if strings.HasPrefix(label, "0x") {
		if len(label) < 3 {
			return false
		}
		for i := 2; i < len(label); i++ {
			c := label[i]
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
				return false
			}
		}
		return true
	}
	for i := 0; i < len(label); i++ {
		if label[i] < '0' || label[i] > '9' {
			return false
		}
	}
	return true
}

func validatePort(port string) error {
	if port == "" {
		return fmt.Errorf("empty port")
	}
	if port[0] == '0' {
		return fmt.Errorf("invalid port %q: leading zeros not allowed", port)
	}
	for i := 0; i < len(port); i++ {
		if port[i] < '0' || port[i] > '9' {
			return fmt.Errorf("invalid port %q", port)
		}
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return fmt.Errorf("port %q out of range (1-65535)", port)
	}
	return nil
}

func hasControlChar(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}
