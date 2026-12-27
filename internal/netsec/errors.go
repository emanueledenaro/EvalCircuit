package netsec

import (
	"errors"
	"net/url"
)

var (
	// ErrSecurityBlocked is the umbrella sentinel matched by all security policy denials.
	ErrSecurityBlocked = errors.New("security policy blocked")
	// ErrNetworkDisabled indicates network access was not enabled or no policy was configured.
	ErrNetworkDisabled = errors.New("network access disabled")
	// ErrURLInvalid indicates a malformed, ambiguous, or structurally unsafe URL.
	ErrURLInvalid = errors.New("invalid target URL")
	// ErrSchemeBlocked indicates a disallowed URL scheme (for example plaintext HTTP without loopback opt-in).
	ErrSchemeBlocked = errors.New("URL scheme blocked")
	// ErrHostNotAllowed indicates the target host or port is not authorized by policy.
	ErrHostNotAllowed = errors.New("target host not allowed")
	// ErrIPBlocked indicates the target IP address belongs to a blocked range or invalid scope.
	ErrIPBlocked = errors.New("target IP address blocked")
	// ErrRedirectBlocked indicates an HTTP 3xx redirect was intercepted and refused.
	ErrRedirectBlocked = errors.New("HTTP redirect blocked")
	// ErrCredentialBlocked indicates an unauthorized or unbound credential reference.
	ErrCredentialBlocked = errors.New("credential access blocked")
	// ErrCredentialMissing indicates an operator-authorized credential environment variable is unset or empty.
	// It is intentionally distinct from ErrSecurityBlocked so callers classify it as a configuration error.
	ErrCredentialMissing = errors.New("authorized credential is empty or unset")
)

// SecurityError represents a fail-closed security policy denial.
type SecurityError struct {
	Cause   error
	Message string
}

// Error returns a sanitized security denial description.
func (e *SecurityError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return e.Message
	}
	if e.Cause != nil {
		return e.Cause.Error()
	}
	return ErrSecurityBlocked.Error()
}

// Unwrap exposes both ErrSecurityBlocked and the specific cause sentinel so errors.Is
// matches through standard library wrappers such as *url.Error and *net.OpError.
func (e *SecurityError) Unwrap() []error {
	if e == nil {
		return nil
	}
	if e.Cause == nil || errors.Is(e.Cause, ErrSecurityBlocked) {
		return []error{ErrSecurityBlocked}
	}
	return []error{ErrSecurityBlocked, e.Cause}
}

// IsSecurityBlocked reports whether err (or any wrapped cause) represents a security policy denial.
func IsSecurityBlocked(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, ErrSecurityBlocked) ||
		errors.Is(err, ErrNetworkDisabled) ||
		errors.Is(err, ErrURLInvalid) ||
		errors.Is(err, ErrSchemeBlocked) ||
		errors.Is(err, ErrHostNotAllowed) ||
		errors.Is(err, ErrIPBlocked) ||
		errors.Is(err, ErrRedirectBlocked) ||
		errors.Is(err, ErrCredentialBlocked)
}

// SanitizeURL formats u without userinfo, query parameters, or fragments.
func SanitizeURL(u *url.URL) string {
	if u == nil {
		return ""
	}
	clean := url.URL{
		Scheme: u.Scheme,
		Host:   u.Host,
		Path:   u.Path,
	}
	return clean.String()
}
