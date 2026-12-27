package netsec

import (
	"context"
	"fmt"
	"maps"
	"net/url"
	"os"
	"strings"
)

const (
	defaultAnthropicEnv = "ANTHROPIC_API_KEY"
	defaultOpenAIEnv    = "OPENAI_API_KEY"
)

// CredentialResolver resolves API credentials strictly after endpoint authorization
// and explicit operator binding, decoupling untrusted suite configs from process env vars.
type CredentialResolver interface {
	Resolve(ctx context.Context, variantID, provider, keyRef string, target *url.URL) (string, error)
}

// EnvCredentialResolver resolves credentials from process environment variables strictly
// according to a NetworkPolicy and explicit operator <ref>=<ENV> or <ref>@<host[:port]>=<ENV> bindings.
// Neither Anthropic nor OpenAI nor HTTP ever reads ambient process env vars without explicit binding.
type EnvCredentialResolver struct {
	policy   NetworkPolicy
	bindings map[string]string
	getenv   func(string) string
}

// NewEnvCredentialResolver constructs an immutable EnvCredentialResolver.
// If getenv is nil, os.Getenv is used.
func NewEnvCredentialResolver(policy NetworkPolicy, bindings map[string]string, getenv func(string) string) *EnvCredentialResolver {
	if getenv == nil {
		getenv = os.Getenv
	}
	var cloned map[string]string
	if len(bindings) > 0 {
		cloned = maps.Clone(bindings)
	}
	return &EnvCredentialResolver{
		policy:   policy,
		bindings: cloned,
		getenv:   getenv,
	}
}

func lookupScopedBinding(bindings map[string]string, ref string, target *url.URL) (string, bool) {
	if len(bindings) == 0 {
		return "", false
	}
	if target != nil {
		if target.Host != "" {
			if v, ok := bindings[ref+"@"+strings.ToLower(target.Host)]; ok {
				return v, true
			}
		}
		if hn := strings.ToLower(target.Hostname()); hn != "" {
			if v, ok := bindings[ref+"@"+hn]; ok {
				return v, true
			}
		}
	}
	v, ok := bindings[ref]
	return v, ok
}

// Resolve checks context cancellation and target URL authorization BEFORE inspecting
// bindings or reading any environment variable, eliminating both exfiltration and env oracles.
func (r *EnvCredentialResolver) Resolve(ctx context.Context, _ string, provider, keyRef string, target *url.URL) (string, error) {
	if ctx != nil && ctx.Err() != nil {
		return "", ctx.Err()
	}
	if r == nil || r.policy == nil {
		return "", &SecurityError{Cause: ErrNetworkDisabled, Message: "network policy is not configured"}
	}
	if target == nil {
		return "", &SecurityError{Cause: ErrURLInvalid, Message: "target URL is nil"}
	}
	if err := r.policy.AuthorizeURL(target); err != nil {
		return "", err
	}

	lookupRef := keyRef
	if lookupRef == "" {
		switch provider {
		case "anthropic":
			lookupRef = defaultAnthropicEnv
		case "openai":
			if strings.EqualFold(target.Hostname(), "api.openai.com") {
				lookupRef = defaultOpenAIEnv
			} else {
				return "", nil
			}
		default:
			return "", nil
		}
	}

	envName, ok := lookupScopedBinding(r.bindings, lookupRef, target)
	if !ok {
		return "", &SecurityError{
			Cause:   ErrCredentialBlocked,
			Message: fmt.Sprintf("credential reference %q is not bound by operator policy for %s", lookupRef, SanitizeURL(target)),
		}
	}
	val := r.getenv(envName)
	if val == "" {
		return "", fmt.Errorf("%w: bound environment variable %s for credential %q is not set", ErrCredentialMissing, envName, lookupRef)
	}
	return val, nil
}

// StaticCredentialResolver resolves credentials from an in-memory map without reading os.Getenv.
type StaticCredentialResolver struct {
	policy  NetworkPolicy
	secrets map[string]string
}

// NewStaticCredentialResolver creates a StaticCredentialResolver with an immutable copy of secrets.
func NewStaticCredentialResolver(policy NetworkPolicy, secrets map[string]string) *StaticCredentialResolver {
	var cloned map[string]string
	if len(secrets) > 0 {
		cloned = maps.Clone(secrets)
	}
	return &StaticCredentialResolver{
		policy:  policy,
		secrets: cloned,
	}
}

// Resolve enforces URL authorization and explicit ref lookup against the static map.
func (r *StaticCredentialResolver) Resolve(ctx context.Context, _ string, provider, keyRef string, target *url.URL) (string, error) {
	if ctx != nil && ctx.Err() != nil {
		return "", ctx.Err()
	}
	if r == nil || r.policy == nil {
		return "", &SecurityError{Cause: ErrNetworkDisabled, Message: "network policy is not configured"}
	}
	if target == nil {
		return "", &SecurityError{Cause: ErrURLInvalid, Message: "target URL is nil"}
	}
	if err := r.policy.AuthorizeURL(target); err != nil {
		return "", err
	}

	lookupRef := keyRef
	if lookupRef == "" {
		switch provider {
		case "anthropic":
			lookupRef = defaultAnthropicEnv
		case "openai":
			if strings.EqualFold(target.Hostname(), "api.openai.com") {
				lookupRef = defaultOpenAIEnv
			} else {
				return "", nil
			}
		default:
			return "", nil
		}
	}

	val, ok := lookupScopedBinding(r.secrets, lookupRef, target)
	if !ok {
		return "", &SecurityError{
			Cause:   ErrCredentialBlocked,
			Message: fmt.Sprintf("credential reference %q is not bound by operator policy for %s", lookupRef, SanitizeURL(target)),
		}
	}
	if val == "" {
		return "", fmt.Errorf("%w: credential %q is empty", ErrCredentialMissing, lookupRef)
	}
	return val, nil
}

// ParseCredentialBindings parses repeated and/or comma-separated <ref>=<ENV> or
// host-scoped <ref>@<host[:port]>=<ENV> bindings without reading process env vars.
func ParseCredentialBindings(entries []string) (map[string]string, error) {
	out := map[string]string{}
	for _, entry := range entries {
		if entry == "" {
			return nil, fmt.Errorf("empty credential binding entry")
		}
		for _, seg := range strings.Split(entry, ",") {
			if hasControlChar(seg) {
				return nil, fmt.Errorf("credential binding contains control character")
			}
			trimmed := strings.Trim(seg, " ")
			if trimmed == "" {
				return nil, fmt.Errorf("empty credential binding segment in %q", entry)
			}
			ref, envName, ok := strings.Cut(trimmed, "=")
			if !ok {
				return nil, fmt.Errorf("invalid credential binding %q: expected <ref>[@<host[:port]>]=<ENV>", trimmed)
			}
			if ref == "" || strings.ContainsAny(ref, " \t/") || hasControlChar(ref) {
				return nil, fmt.Errorf("invalid credential reference %q", ref)
			}
			if strings.Contains(ref, "@") {
				baseRef, scopeHost, _ := strings.Cut(ref, "@")
				if baseRef == "" || scopeHost == "" || strings.Contains(scopeHost, "@") {
					return nil, fmt.Errorf("invalid host-scoped credential reference %q", ref)
				}
				ref = baseRef + "@" + strings.ToLower(scopeHost)
			}
			if !isValidEnvVarName(envName) {
				return nil, fmt.Errorf("invalid environment variable name %q in credential binding for %q", envName, ref)
			}
			if _, exists := out[ref]; exists {
				return nil, fmt.Errorf("duplicate credential binding for %q", ref)
			}
			out[ref] = envName
		}
	}
	return out, nil
}

func isValidEnvVarName(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		isLetter := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '_'
		isDigit := c >= '0' && c <= '9'
		if i == 0 && !isLetter {
			return false
		}
		if i > 0 && !isLetter && !isDigit {
			return false
		}
	}
	return true
}
