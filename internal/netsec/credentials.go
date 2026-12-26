package netsec

import (
	"context"
	"fmt"
	"maps"
	"net/url"
	"os"
	"strings"
)

const defaultAnthropicEnv = "ANTHROPIC_API_KEY"

// CredentialResolver resolves API credentials strictly after endpoint authorization
// and explicit operator binding, decoupling untrusted suite configs from process env vars.
type CredentialResolver interface {
	Resolve(ctx context.Context, variantID, provider, keyRef string, target *url.URL) (string, error)
}

// EnvCredentialResolver resolves credentials from process environment variables strictly
// according to a NetworkPolicy and explicit operator <ref>=<ENV> bindings.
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

// Resolve checks context cancellation and target URL authorization BEFORE inspecting
// bindings or reading any environment variable, eliminating both exfiltration and env oracles.
func (r *EnvCredentialResolver) Resolve(ctx context.Context, variantID, provider, keyRef string, target *url.URL) (string, error) {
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

	if provider == "anthropic" {
		if IsOfficialAnthropicURL(target) && (keyRef == "" || keyRef == defaultAnthropicEnv) {
			envName := defaultAnthropicEnv
			if bound, ok := r.bindings[defaultAnthropicEnv]; ok {
				envName = bound
			}
			val := r.getenv(envName)
			if val == "" {
				return "", fmt.Errorf("%w: environment variable %s is not set", ErrCredentialMissing, envName)
			}
			return val, nil
		}

		lookupRef := keyRef
		if lookupRef == "" {
			lookupRef = defaultAnthropicEnv
		}
		envName, ok := r.bindings[lookupRef]
		if !ok {
			return "", &SecurityError{
				Cause:   ErrCredentialBlocked,
				Message: fmt.Sprintf("credential reference %q is not authorized for this endpoint", lookupRef),
			}
		}
		val := r.getenv(envName)
		if val == "" {
			return "", fmt.Errorf("%w: bound environment variable %s for credential %q is not set", ErrCredentialMissing, envName, lookupRef)
		}
		return val, nil
	}

	if keyRef == "" {
		return "", nil
	}
	envName, ok := r.bindings[keyRef]
	if !ok {
		return "", &SecurityError{
			Cause:   ErrCredentialBlocked,
			Message: fmt.Sprintf("credential reference %q is not bound by operator policy", keyRef),
		}
	}
	val := r.getenv(envName)
	if val == "" {
		return "", fmt.Errorf("%w: bound environment variable %s for credential %q is not set", ErrCredentialMissing, envName, keyRef)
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
func (r *StaticCredentialResolver) Resolve(ctx context.Context, variantID, provider, keyRef string, target *url.URL) (string, error) {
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

	if provider == "anthropic" {
		if IsOfficialAnthropicURL(target) && (keyRef == "" || keyRef == defaultAnthropicEnv) {
			val := r.secrets[defaultAnthropicEnv]
			if val == "" {
				return "", fmt.Errorf("%w: %s is not configured", ErrCredentialMissing, defaultAnthropicEnv)
			}
			return val, nil
		}
		lookupRef := keyRef
		if lookupRef == "" {
			lookupRef = defaultAnthropicEnv
		}
		val, ok := r.secrets[lookupRef]
		if !ok {
			return "", &SecurityError{
				Cause:   ErrCredentialBlocked,
				Message: fmt.Sprintf("credential reference %q is not authorized for this endpoint", lookupRef),
			}
		}
		if val == "" {
			return "", fmt.Errorf("%w: credential %q is empty", ErrCredentialMissing, lookupRef)
		}
		return val, nil
	}

	if keyRef == "" {
		return "", nil
	}
	val, ok := r.secrets[keyRef]
	if !ok {
		return "", &SecurityError{
			Cause:   ErrCredentialBlocked,
			Message: fmt.Sprintf("credential reference %q is not bound by operator policy", keyRef),
		}
	}
	if val == "" {
		return "", fmt.Errorf("%w: credential %q is empty", ErrCredentialMissing, keyRef)
	}
	return val, nil
}

// ParseCredentialBindings parses repeated and/or comma-separated <ref>=<ENV> bindings.
// It validates syntax without reading process environment variables.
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
				return nil, fmt.Errorf("invalid credential binding %q: expected <ref>=<ENV>", trimmed)
			}
			if ref == "" || strings.ContainsAny(ref, " \t/") || hasControlChar(ref) {
				return nil, fmt.Errorf("invalid credential reference %q", ref)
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
