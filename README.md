# EvalCircuit · v0.3.0

**A lightweight, fail-closed Go evaluation engine for AI quality gates.**
Define business success criteria once; validate and run reproducible evaluations for single-turn prompts, multi-turn agents, and RAG pipelines via CLI, a guided 6-step local dashboard, or offline MCP tools.

> **Status & honesty:** EvalCircuit is a portable, offline-first evaluation engine and CI release gate with local RBAC and tamper-evident audit logging. It is **not** a multi-tenant enterprise SaaS platform yet (no built-in OIDC/SSO, central secrets vault, or distributed SQL/ClickHouse backend). Use it directly as a Go binary and pair it with your existing secret manager, CI branch protections, and OpenTelemetry collector.

## What's New in v0.3.0

- **Multi-turn, Agentic & RAG evaluation (`internal/eval`):**
  - Multi-turn conversation test cases (`case.messages` with `user` / `assistant` / `system` turns) forwarded cleanly to Anthropic, OpenAI-compatible, and custom HTTP adapters, plus multi-turn-aware leakage detection (`check-dataset`).
  - Automatic tool-call extraction from Anthropic (`tool_use`), OpenAI (`tool_calls`), and custom HTTP responses (`tool_calls`), with redacted trial summaries (`tool_call_count` by default; full `tool_calls` only with `--include-data`).
  - Built-in deterministic **`tool_calls`** grader: enforces `required_tools`, `forbidden_tools`, `max_tool_calls`, optional strict `ordered` trajectory matching, and per-case `expected_tools` argument-subset matching (using canonical JSON numeric equality).
  - Built-in deterministic **`rag_groundedness`** grader: checks sentence-level support, quantity tokens, and selected English/Italian polarity and comparison cues.
  - Built-in deterministic **`rag_context_recall`** grader: measures expected-answer term coverage in `case.context` to separate retrieval misses from generation failures (automatically disallowed on `live` splits).
  - Runnable offline example suite: [`examples/agent_rag.json`](examples/agent_rag.json).
- **Tamper-evident audit trail & RBAC (`internal/audit`, `cmd/evalcircuit`):**
  - SHA-256 hash-chained, `0600`, fsynced JSONL audit log (`--audit-log`) for both `run` and `serve`, refusing to append onto an already tampered file.
  - `evalcircuit audit-verify --audit-log <path>` CLI command (exit `0` intact, `1` tampered) and `GET /api/audit/verify` HTTP endpoint (`200` intact, `409` tampered).
  - Role-based access control (`--rbac-config <path>`) with `viewer`, `runner`, and `admin` roles using env-var token references (`token_env` — plaintext tokens in JSON are rejected) and constant-time Bearer verification, keeping full backward compatibility with `--auth-token-env`.
- **Automated frontend testing & UI updates (`ui/`):**
  - Vitest unit tests (`npm test`) wired into GitHub Actions CI (`ui-verify`) with **0 npm vulnerabilities**.
  - Guided UI support for `tool_calls`, `rag_groundedness`, and `rag_context_recall` graders.

## Interpreting v0.3.0 results

- Native OpenAI and Anthropic requests share a fixed conversation history, not an autonomous agent loop. Leading system turns follow the variant prompt, separated by blank lines. Later system turns are rejected instead of being moved. Messages supersede input. Retrieved passages are serialized with the final user turn, including Anthropic batch. The HTTP adapter sends separate fields, so custom endpoints must implement the same semantics. Only use trusted suites for system instructions.
- Each answer sentence must meet the configured support threshold (default 0.70) against a single evidence sentence. Exact quantities must occur there, except matching order/ticket identifiers from the question. Opposing cues with equal or stronger overlap block a pass. These heuristics can reject paraphrases or combined evidence and miss swapped subjects, complex negation, units, or implicit contradictions. Context recall measures word coverage only.
- For semantic checks, add a judge grader with a rubric requiring every claim to follow from the passages. The judge now receives context and conversation as untrusted data. Review sensitive data before sending it to a hosted model. A judge can also be wrong. Calibrate against human labels and manually review critical or disputed cases.
- Tool checks inspect reported calls and argument subsets, not real execution or side effects. Ordered checks allow intervening calls. Use forbidden tools and call limits separately. Replay and simulated responses do not establish live API compatibility.
- Use one writer per audit log. A hash chain alone cannot detect rollback or wholesale rewriting without an independently retained trusted checkpoint.

## Core Capabilities (v0.2.0 + v0.3.0)

- **Security hardening (`internal/netsec`):**
  - Explicit credential bindings (`--bind-key <ref>[@<host[:port]>]=<ENV>`) decouple untrusted suite JSON from process environment variables — preventing arbitrary env exfiltration.
  - Fail-closed SSRF / DNS-rebinding defense: single DNS resolution, all-IP validation (blocks RFC1918, loopback, link-local, IMDS, reserved), peer-IP re-check on dial, `Proxy: nil`, TLS ≥ 1.2, and blocked HTTP redirects.
  - Explicit `--allow-official-anthropic`, `--allow-host`, `--allow-cidr`, `--allow-loopback`, `--allow-private-net`, and `--allow-insecure-http-loopback` opt-ins.
  - Thread-safe spending cap (`--max-budget-usd`) with condition-variable reservation settlement and explicit cost-guarantee notices when token usage cannot be bounded in advance.
  - Built on `go 1.26.12` (`govulncheck ./...` reports **0 vulnerabilities**).
- **Correctness, integrity & statistics:**
  - Stable SHA-256 batch `custom_id` mapping derived from `(variantID, caseID, repeat)` and batch-vs-batch baseline checks.
  - `PolicyDigest` covers gate thresholds (`accuracy_floor`, `max_regression_pp`, `max_p95_ms`, `max_cost_per_correct_usd`) to prevent silent loosening against an approved baseline.
  - Baseline integrity verification catches hand-edited aggregate stats and supports HMAC-SHA256 signing (`--sign-key-env`, `--baseline-key-env`, `--require-signed-baseline`, default-on with `--require-real`).
  - Extensible `Provider` and `Grader` registries (`replay`, `http`, `anthropic`, `openai`; `exact`, `field`, `contains`, `not_contains`, `regex`, `json_schema`, `tool_calls`, `rag_groundedness`, `rag_context_recall`, `human`, `judge`).
  - Wilson 95% confidence intervals, effective sample counting, paired per-case regression diffs, exact two-sided McNemar p-values, and judge calibration confusion matrices (`TP`, `FP`, `TN`, `FN`, precision, recall, FPR, FNR, Cohen's κ).
- **Guided 6-step UI, offline MCP & production foundations:**
  - Modular React/TypeScript wizard (`ui/src/`): Processo → Criteri → Dataset → Metodi → Confronto → Report.
  - 8 read-only offline MCP tools (`eval_blueprint`, `validate_suite`, `check_dataset_quality`, `run_replay`, `diagnose_failures`, `diff_reports`, `calibrate_judge`, `production_handoff`), `ToolAnnotations`, prompt template, and schema resource.
  - Local content-addressed dataset versioning and append-only run ledger (`--store-dir`, `history`, `drift`), redacted OpenTelemetry OTLP/JSON export (`--otel-out`), hardened dashboard server, and Docker image with `ca-certificates`.

## Quickstart

Requires Go 1.26+ and Node 22+ (for building the optional dashboard). No API key or paid calls are needed for synthetic replay examples.

```sh
go test -race -cover ./...
go build -buildvcs=false -trimpath -o evalcircuit ./cmd/evalcircuit

./evalcircuit validate --config examples/orders.json
./evalcircuit check-dataset --config examples/orders.json
./evalcircuit run --config examples/orders.json --split holdout --variant candidate --out candidate.json

# Agentic multi-turn & RAG example with tamper-evident audit log
./evalcircuit validate --config examples/agent_rag.json
./evalcircuit run --config examples/agent_rag.json --split holdout --variant agent_safe \
  --audit-log audit.jsonl --out agent_safe.json
./evalcircuit audit-verify --audit-log audit.jsonl

cd ui && npm ci --no-audit --no-fund && npm test && npm run build && cd ..
./evalcircuit serve --listen 127.0.0.1:8080 --ui ui/dist --audit-log audit.jsonl
```

## Security, RBAC & Release Gate

```sh
# 1) Run real holdout evaluation and sign the approved baseline (in protected CI)
export EC_SIGN_KEY="..."
./evalcircuit run --config suite.json --split holdout --variant candidate \
  --allow-network --allow-host api.example.com --bind-key svc_token@api.example.com=SERVICE_API_KEY \
  --max-budget-usd 5.00 --sign-key-env EC_SIGN_KEY --audit-log audit.jsonl --out approved.json
# For official Anthropic API, also pass --allow-official-anthropic and --bind-key ANTHROPIC_API_KEY@api.anthropic.com=ANTHROPIC_API_KEY

# 2) Gate every release PR against the signed approved baseline (--require-real requires HMAC signature by default)
./evalcircuit run --config suite.json --split holdout --variant candidate \
  --baseline approved.json --baseline-key-env EC_SIGN_KEY \
  --require-real --allow-network --allow-host api.example.com --bind-key svc_token@api.example.com=SERVICE_API_KEY \
  --max-budget-usd 5.00 --store-dir .evalcircuit-store --otel-out otel.json --audit-log audit.jsonl --out report.json

# 3) Inspect history, rolling drift, and audit chain integrity
./evalcircuit history --store-dir .evalcircuit-store --split holdout
./evalcircuit drift --store-dir .evalcircuit-store --split holdout --variant candidate --window 10 --max-drop-pp 5
./evalcircuit audit-verify --audit-log audit.jsonl

# 4) Run hardened dashboard with role-based access control (viewer / runner / admin)
# rbac.json: {"principals":[{"id":"alice","role":"viewer","token_env":"ALICE_TOKEN"},{"id":"ci","role":"runner","token_env":"CI_TOKEN"}]}
./evalcircuit serve --listen 127.0.0.1:8080 --ui ui/dist --rbac-config rbac.json --audit-log audit.jsonl
```

### Exit Codes
- `0` — Gate passed (or command succeeded).
- `1` — Operational, configuration, security policy, integrity, audit tamper, budget cap, cancellation, or provider error.
- `2` — Quality gate blocked (or drift / strict dataset error detected).

## Docker

```sh
docker build -t evalcircuit:local .
docker run --rm evalcircuit:local validate --config examples/orders.json
docker run --rm evalcircuit:local run --config examples/agent_rag.json --split holdout --variant agent_safe --out - > /dev/null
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

## Enterprise Boundaries (Not Claimed in v0.3)

Before shared multi-tenant enterprise deployment, deploy behind your organization's infrastructure or add:
- OIDC/SSO identity provider integration and multi-tenant isolation
- Centralized secrets vault & automated PII redaction pipeline
- Managed distributed database backend (PostgreSQL/ClickHouse) and external WORM audit shipping
- Live traffic sampling daemon / alerting integration

## License

MIT. Copyright 2026 Emanuele Denaro.
