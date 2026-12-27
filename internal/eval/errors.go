package eval

import (
	"context"
	"errors"
	"evalcircuit/internal/netsec"
	"fmt"
)

// ErrorKind classifies operational, security, configuration, and quality outcomes.
type ErrorKind string

const (
	ErrorKindNone            ErrorKind = ""
	ErrorKindConfig          ErrorKind = "config"
	ErrorKindSecurityBlocked ErrorKind = "security_blocked"
	ErrorKindIntegrity       ErrorKind = "integrity"
	ErrorKindCancelled       ErrorKind = "cancelled"
	ErrorKindBudgetExceeded  ErrorKind = "budget_exceeded"
	ErrorKindProvider        ErrorKind = "provider"
	ErrorKindExecution       ErrorKind = "execution"
	ErrorKindQuality         ErrorKind = "quality"
)

// EvalError is a typed evaluation error carrying a canonical ErrorKind and optional cause.
type EvalError struct {
	Kind    ErrorKind
	Message string
	Err     error
}

// Error returns the sanitized message when set, falling back to the wrapped cause or kind.
func (e *EvalError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return e.Message
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	if e.Kind != ErrorKindNone {
		return string(e.Kind)
	}
	return "evaluation error"
}

// Unwrap returns the underlying error for errors.Is / errors.As traversal.
func (e *EvalError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// NewError creates a typed evaluation error with a static message.
func NewError(kind ErrorKind, msg string) *EvalError {
	return &EvalError{Kind: kind, Message: msg}
}

// NewErrorf creates a typed evaluation error with a formatted message.
func NewErrorf(kind ErrorKind, format string, args ...any) *EvalError {
	return &EvalError{Kind: kind, Message: fmt.Sprintf(format, args...)}
}

// WrapError wraps err with kind and an optional sanitized message.
// It returns an untyped nil error when err is nil.
func WrapError(kind ErrorKind, msg string, err error) error {
	if err == nil {
		return nil
	}
	return &EvalError{Kind: kind, Message: msg, Err: err}
}

// ErrorKindOf resolves err to its canonical ErrorKind.
func ErrorKindOf(err error) ErrorKind {
	if err == nil {
		return ErrorKindNone
	}
	var ee *EvalError
	if errors.As(err, &ee) && ee.Kind != ErrorKindNone {
		return ee.Kind
	}
	if netsec.IsSecurityBlocked(err) {
		return ErrorKindSecurityBlocked
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return ErrorKindCancelled
	}
	return ErrorKindExecution
}

// IsErrorKind reports whether ErrorKindOf(err) equals kind.
func IsErrorKind(err error, kind ErrorKind) bool {
	return ErrorKindOf(err) == kind
}

// HasNonQualityError reports whether any trial or grader verdict in rep recorded a
// non-quality operational/security/configuration error.
func HasNonQualityError(rep Report) bool {
	for _, t := range rep.Trials {
		if t.ErrorKind != ErrorKindNone && t.ErrorKind != ErrorKindQuality {
			return true
		}
		for _, g := range t.Grades {
			if g.ErrorKind != ErrorKindNone && g.ErrorKind != ErrorKindQuality {
				return true
			}
		}
	}
	return false
}
