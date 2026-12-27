# EvalCircuit · v0.2.0

**A lightweight, fail-closed Go evaluation engine for AI quality gates.**
Define business success criteria once; validate and run reproducible evaluations via CLI, a guided 6-step local dashboard, or offline MCP tools.

> **Status & honesty:** EvalCircuit is a single-user, offline-first evaluation engine and CI release gate. It is **not** a multi-tenant enterprise SaaS platform yet (no built-in SSO/OIDC, RBAC, central secrets vault, or distributed trace collector). Use it directly as a portable Go binary and pair it with your existing secret manager, CI branch protections, and OpenTelemetry collector.

## What's New in v0.2.0 (Audit Remediation)

- **Security hardening (`internal/netsec`):**
  - Explicit credential bindings (`--bind-key <ref>=<ENV>`) decouple untrusted suite JSON from process environment variables — preventing arbitrary env exfiltration.
  - Fail-closed SSRF / DNS-rebinding defense: single DNS resolution, all-IP validation (blocks RFC1918, loopback, link-local, IMDS, reserved), peer-IP re-check on dial, `Proxy: nil`, TLS ≥ 1.2, and blocked HTTP redirects.
  - Explicit `--allow-host`, `--allow-cidr`, `--allow-loopback`, `--allow-private-net`, and `--allow-insecure-http-loopback` opt-ins.
  - Thread-safe spending cap (`--max-budget-usd`) with explicit cost-guarantee notices when token usage cannot be known in advance (e.g. custom HTTP adapters or missing pricing).
  - Upgraded to `go 1.26.12` and `golang.org/x/sys v0.51.0` (`govulncheck ./...` reports **0 vulnerabilities**).
- **Correctness & integrity:**
  - Stable SHA-256 batch `custom_id` mapping derived from `(variantID, caseID, repeat)` — reordering cases can no longer swap results.
  - Fixed batch-vs-batch baseline comparison (`b.Provider != st.Provider`).
  - `PolicyDigest` covers gate thresholds (`accuracy_floor`, `max_regression_pp`, `max_p95_ms`, `max_cost_per_correct_usd`) to prevent silent loosening against an approved baseline.
  - Baseline integrity verification catches hand-edited aggregate stats and supports optional HMAC-SHA256 signing (`--sign-key-env`, `--baseline-key-env`, `--require-signed-baseline`).
  - Distinct exit codes: `0` pass, `1` operational/config/security/integrity/budget/cancelled/provider error, `2` quality gate failure.
  - Diagnostic sanitized transport errors and bounded retries (`429/502/503/504`) with exponential backoff, jitter, and `Retry-After`.
- **Evaluation engine quality:**
  - Extensible `Provider` and `Grader` registries (`replay`, `http`, `anthropic`, and **`openai`** Chat Completions compatible adapter).
  - Canonical JSON numeric equality (`2 == 2.0`), `regex`, `not_contains`, `json_schema` subset validator, and per-case `graders`.
  - Hardened LLM judge: rubric & custom prompt preamble isolated in system prompt, XML-escaped untrusted data boundaries, markdown code-fence JSON extraction.
  - Statistical rigor: Wilson 95% confidence intervals, effective sample counting (flags static replay `repeats > 1` inflation), paired per-case regression diffs (*pass→fail* / *fail→pass*), exact two-sided McNemar p-values, and judge calibration confusion matrices (`TP`, `FP`, `TN`, `FN`, precision, recall, FPR, FNR, Cohen's κ).
  - Dataset quality & anti-leakage auditing (`check-dataset`): flags `dev`/`holdout` overlap, critical-only-in-dev placement, duplicates, and small sample sizes.
  - Reproducibility provenance (`evalcircuit_version`, `vcs_revision`, `go_version`, `execution_mode`, `models_resolved`).
- **Guided 6-step UI & expanded MCP:**
  - Modular React/TypeScript wizard (`ui/src/`): Processo → Criteri → Dataset → Metodi → Confronto → Report, with structured forms, cursor-safe developer JSON toggle, leakage warnings, Wilson CIs, baseline diff view, and parametric CI commands.
  - 8 read-only offline MCP tools (`eval_blueprint`, `validate_suite`, `check_dataset_quality`, `run_replay` with optional `split` and `reviews_json`, `diagnose_failures`, `diff_reports`, `calibrate_judge`, dynamic `production_handoff`), `ToolAnnotations`, prompt template, and schema resource.
- **Production foundations (P2):**
  - Local content-addressed dataset versioning and append-only run ledger (`--store-dir`, `history`, `drift`).
  - Zero-dependency redacted OpenTelemetry OTLP/JSON export (`--otel-out`).
  - Hardened dashboard server (`serve --listen`, `--auth-token-env`, dynamic Host/Origin allowlists, CSP/security headers, `Content-Type: application/json`, `/healthz`) and Docker image with `ca-certificates`.

## Quickstart

Requires Go 1.26+ and Node 22+ (for building the optional dashboard). No API key or paid calls are needed for synthetic replay examples.

```sh
go test -race -cover ./...
go build -buildvcs=false -trimpath -o evalcircuit ./cmd/evalcircuit

./evalcircuit validate --config examples/orders.json
./evalcircuit check-dataset --config examples/orders.json
./evalcircuit run --config examples/orders.json --split holdout --out report.json
# Exit 2 expected: synthetic baseline fails accuracy floor and critical cases.
./evalcircuit run --config examples/orders.json --split holdout --variant candidate --out candidate.json

cd ui && npm ci --no-audit --no-fund && npm run build && cd ..
./evalcircuit serve --listen 127.0.0.1:8080 --ui ui/dist
```

## Security & Release Gate

```sh
# 1) Run real holdout evaluation and sign the approved baseline (in protected CI)
export EC_SIGN_KEY="..."
./evalcircuit run --config suite.json --split holdout --variant candidate \
  --allow-network --allow-host api.example.com --bind-key svc_token@api.example.com=SERVICE_API_KEY \
  --max-budget-usd 5.00 --sign-key-env EC_SIGN_KEY --out approved.json
# For official Anthropic API, also pass --allow-official-anthropic and --bind-key ANTHROPIC_API_KEY@api.anthropic.com=ANTHROPIC_API_KEY

# 2) Gate every release PR against the signed approved baseline (--require-real requires HMAC signature by default)
./evalcircuit run --config suite.json --split holdout --variant candidate \
  --baseline approved.json --baseline-key-env EC_SIGN_KEY \
  --require-real --allow-network --allow-host api.example.com --bind-key svc_token@api.example.com=SERVICE_API_KEY \
  --max-budget-usd 5.00 --store-dir .evalcircuit-store --otel-out otel.json --out report.json

# 3) Inspect history and rolling drift
./evalcircuit history --store-dir .evalcircuit-store --split holdout
./evalcircuit drift --store-dir .evalcircuit-store --split holdout --variant candidate --window 10 --max-drop-pp 5
```

### Exit Codes
- `0` — Gate passed (or command succeeded).
- `1` — Operational, configuration, security policy, integrity, budget cap, cancellation, or provider error.
- `2` — Quality gate blocked (or drift / strict dataset error detected).

## Docker

```sh
docker build -t evalcircuit:local .
docker run --rm evalcircuit:local validate --config examples/orders.json
# To expose the local dashboard container on localhost (explicit opt-in required):
docker run --rm -p 127.0.0.1:8080:8080 evalcircuit:local \
  serve --listen 0.0.0.0:8080 --allow-unauthenticated-bind \
  --allowed-hosts 127.0.0.1:8080,localhost:8080 --ui /app/ui/dist
```

## MCP Configuration (Local Offline Only)

```json
{
  "mcpServers": {
    "evalcircuit": {
      "command": "/absolute/path/to/evalcircuit",
      "args": ["mcp"]
    }
  }
}
```

MCP tools cannot access the network, read host credentials, spend money, write files, or self-approve releases.

## Enterprise Boundaries (Not Claimed in v0.2)

Before shared multi-team deployment, deploy behind your organization's infrastructure or add:
- OIDC/SSO authentication, RBAC, and tenant isolation
- Centralized secrets vault & automated PII redaction pipeline
- Managed database backend (PostgreSQL/ClickHouse) and immutable audit logging
- Live traffic sampling daemon / alerting integration

## License

MIT. Copyright 2026 Emanuele Denaro.
