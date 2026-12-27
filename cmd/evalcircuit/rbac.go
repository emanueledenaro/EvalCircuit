package main

import (
	"crypto/subtle"
	"evalcircuit/internal/eval"
	"fmt"
	"os"
	"strings"
)

// Role defines a dashboard/API access role.
type Role string

const (
	RoleViewer Role = "viewer"
	RoleRunner Role = "runner"
	RoleAdmin  Role = "admin"
)

// RBACConfig is the JSON file loaded by --rbac-config.
// Plaintext tokens are never stored in JSON; each principal references an env var.
type RBACConfig struct {
	Principals []RBACPrincipalConfig `json:"principals"`
}

// RBACPrincipalConfig declares one principal, its role, and the env var holding its Bearer token.
type RBACPrincipalConfig struct {
	ID       string `json:"id"`
	Role     Role   `json:"role"`
	TokenEnv string `json:"token_env"`
}

// Principal represents an authenticated caller.
type Principal struct {
	ID    string
	Role  Role
	token string
}

// Authorizer authenticates Bearer tokens in constant time and enforces role permissions.
type Authorizer struct {
	principals []Principal
}

func validRole(r Role) bool {
	return r == RoleViewer || r == RoleRunner || r == RoleAdmin
}

// CanRun reports whether r is permitted to execute evaluations via POST /api/run.
func (r Role) CanRun() bool {
	return r == RoleRunner || r == RoleAdmin
}

// CanVerifyAudit reports whether r is permitted to verify audit log integrity via GET /api/audit/verify.
func (r Role) CanVerifyAudit() bool {
	return r == RoleViewer || r == RoleRunner || r == RoleAdmin
}

// LoadRBACConfig reads and resolves an RBAC configuration file fail-closed.
func LoadRBACConfig(path string, getenv func(string) string) (*Authorizer, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open rbac config: %w", err)
	}
	defer f.Close()

	var cfg RBACConfig
	if err := eval.Decode(f, &cfg); err != nil {
		return nil, fmt.Errorf("decode rbac config: %w", err)
	}
	return BuildAuthorizer(cfg, getenv)
}

// BuildAuthorizer validates RBACConfig and resolves every principal's token_env fail-closed.
func BuildAuthorizer(cfg RBACConfig, getenv func(string) string) (*Authorizer, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	if len(cfg.Principals) == 0 {
		return nil, fmt.Errorf("rbac config must define at least one principal")
	}
	seenIDs := map[string]bool{}
	seenTokens := map[string]string{}
	out := make([]Principal, 0, len(cfg.Principals))
	for _, p := range cfg.Principals {
		id := strings.TrimSpace(p.ID)
		if id == "" {
			return nil, fmt.Errorf("rbac principal id must not be empty")
		}
		if seenIDs[id] {
			return nil, fmt.Errorf("duplicate rbac principal id %q", id)
		}
		seenIDs[id] = true

		if !validRole(p.Role) {
			return nil, fmt.Errorf("rbac principal %q has invalid role %q (expected viewer, runner, or admin)", id, p.Role)
		}
		envName := strings.TrimSpace(p.TokenEnv)
		if envName == "" {
			return nil, fmt.Errorf("rbac principal %q must set token_env", id)
		}
		tok := getenv(envName)
		if tok == "" {
			return nil, fmt.Errorf("rbac principal %q token env var %s is empty or unset", id, envName)
		}
		if err := checkTokenLength(envName, tok); err != nil {
			return nil, err
		}
		if prev, dup := seenTokens[tok]; dup {
			return nil, fmt.Errorf("rbac principals %q and %q must not share the same bearer token", prev, id)
		}
		seenTokens[tok] = id
		out = append(out, Principal{ID: id, Role: p.Role, token: tok})
	}
	return &Authorizer{principals: out}, nil
}

// checkTokenLength refuses tokens short enough to be guessed. The value never appears in the message.
func checkTokenLength(envName, token string) error {
	if len(token) < minBearerTokenLength {
		return fmt.Errorf("the token in %s is too short: use at least %d characters, for example from \"openssl rand -hex 32\"", envName, minBearerTokenLength)
	}
	return nil
}

// NewSingleTokenAuthorizer wraps a legacy --auth-token-env value as a runner principal.
func NewSingleTokenAuthorizer(token string) *Authorizer {
	if token == "" {
		return nil
	}
	return &Authorizer{
		principals: []Principal{
			{ID: "bearer-token", Role: RoleRunner, token: token},
		},
	}
}

// Enabled reports whether authentication is enforced.
func (a *Authorizer) Enabled() bool {
	return a != nil && len(a.principals) > 0
}

// Authenticate validates an Authorization header ("Bearer <token>") across all principals
// in constant time without early exit on first match.
func (a *Authorizer) Authenticate(authHeader string) (Principal, bool) {
	if !a.Enabled() {
		return Principal{ID: "local-unauthenticated", Role: RoleAdmin}, true
	}
	got, ok := strings.CutPrefix(authHeader, "Bearer ")
	if !ok || got == "" {
		return Principal{}, false
	}
	var matched Principal
	found := false
	gotBytes := []byte(got)
	for _, p := range a.principals {
		if subtle.ConstantTimeCompare(gotBytes, []byte(p.token)) == 1 {
			matched = p
			found = true
		}
	}
	return matched, found
}
