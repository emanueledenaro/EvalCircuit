# EvalCircuit — Phase 1 (P0) Re-Audit

**Branch:** `feat/evalcircuit-framework`  
**Base commit:** `507e174` (`main`)

## Verified P0 Fixes

| Audit ID | Blocker | Resolution | Verification |
|---|---|---|---|
| **1.1** | Swallowed transport errors (`"request non riuscita"`) | `internal/eval/provider.go`: `sanitizeTransportError` preserves diagnostic cause (DNS, TLS, conn refused, timeout) while stripping URL query/userinfo secrets via `netsec.SanitizeURL`. | `TestP0_TransportErrorPreservesDiagnostics` (PASS) |
| **1.2** | Cancellation returned quality gate report (exit `2`) | `internal/eval/run.go`: `select` on `runCtx.Done()` in dispatcher and worker loop; returns typed `ErrorKindCancelled` error so CLI exits `1`. | `TestP0_CancellationReturnsCancelledErrorNotQualityReport` (PASS) |
| **1.3** | Batch-vs-batch baseline comparison broken (`b.Provider != v.Provider`) | `internal/eval/run.go`: compares `b.Provider != st.Provider`, keeping batch-vs-batch comparable and blocking batch-vs-realtime mismatches. | `TestP0_BatchVsBatchBaselineComparable` (PASS) |
| **1.5** | No retry/backoff or tuned HTTP transport | `internal/eval/provider.go`: bounded retries on HTTP `429/502/503/504` with exponential backoff, jitter, and `Retry-After` parsing; `netsec.NewHTTPTransport` sets `MaxIdleConnsPerHost: 64`, `Proxy: nil`, `TLS >= 1.2`. | `TestP0_RetryOn429AndAdditiveHTTPFields` (PASS) |
| **1.7** | Monolithic global CLI `FlagSet` | `cmd/evalcircuit/main.go`: dedicated per-command `FlagSet` for `validate`, `run`, `batch`, `calibrate`, `mcp`, `serve`; `SIGTERM` handled. | `TestCLI_ValidateAndRunExitCodes` (PASS) |
| **2.1** | Positional batch mapping (`v%d-c%d-r%d`) silently swapped critical results on reorder | `internal/eval/batch.go`: stable SHA-256 `BatchCustomID(variantID, caseID, repeat)`; legacy positional IDs rejected with `ErrorKindIntegrity`. | `TestP0_BatchReorderingPreservesCriticalMapping` (PASS) |
| **4.1** | Arbitrary env var exfiltration via `key_env` | `internal/netsec/credentials.go` + `internal/eval/provider.go`: credential resolution strictly decoupled via `CredentialResolver` and explicit `--bind-key <ref>=<ENV>` bindings after URL authorization. | `TestP0_CredentialExfiltrationBlocked` + `internal/netsec` tests (93.2% cov, PASS) |
| **4.2** | Incomplete SSRF / DNS rebinding protection | `internal/netsec/dialer.go` + `policy.go`: fail-closed allowlist, single-DNS resolution, all-IP validation (blocks RFC1918, loopback, link-local, IMDS, reserved), peer-IP re-check, redirects blocked. | `TestP0_SSRFBlockedByDefault` + `internal/netsec` tests (PASS) |
| **4.3** | Unsigned baseline & thresholds excluded from hash | `internal/eval/integrity.go` + `run.go`: `PolicyDigest` covers `accuracy_floor`, `max_regression_pp`, `max_p95_ms`, `max_cost_per_correct_usd`; stats-vs-trials integrity check catches hand-edited JSON; optional HMAC-SHA256 signing/verification (`--sign-key-env`, `--baseline-key-env`, `--require-signed-baseline`). | `TestP0_BaselineTamperingAndThresholdLooseningBlocked`, `TestCLI_SignedReportAndBaselineVerification` (PASS) |
| **4.4** | No hard spending cap | `internal/eval/budget.go` + `run.go`: thread-safe `BudgetTracker` with `--max-budget-usd` cancels active context on breach; `CanGuaranteeBudget` flags when custom HTTP adapters or missing pricing prevent a strict guarantee. | `TestP0_BudgetCapAbortsRun` (PASS) |
| **4.5** | Go `1.25.0` stdlib CVEs (40 reachable) + `x/sys` CVE | `go.mod`/`go.sum` upgraded to `go 1.26.12` and `golang.org/x/sys v0.51.0`. | `govulncheck ./...` → **No vulnerabilities found.** |
| **4.7** | Dashboard missing CSP, `X-Frame-Options`, `Content-Type` check, timeouts | `cmd/evalcircuit/serve.go`: adds full security headers, `Content-Type: application/json` enforcement, server timeouts, optional Bearer token auth, and `/healthz`. | `TestServeConfigAndHardenedDashboard` (PASS) |
| **4.8** | HTTP target response broke on extra fields (`id`, `trace_id`) | `internal/eval/provider.go`: `decodeHTTPTargetResult` tolerates additive metadata while strictly validating `output`, token counts, and `latency_ms`. | `TestP0_RetryOn429AndAdditiveHTTPFields` (PASS) |
| **5.1** | Docker/dashboard hardcoded to `127.0.0.1:8080`, missing `ca-certificates` | `cmd/evalcircuit/serve.go` adds `--listen`, `--allowed-hosts`, `--allowed-origins`, refuses unauthenticated non-loopback bind without `--allow-unauthenticated-bind`; `Dockerfile` upgrades builder to `golang:1.26-alpine` and installs `ca-certificates`. | Docker build + `validate`/`run`/`serve` smoke checks |
| **5.3** | Minimal CI without lint/vuln/docker checks | `.github/workflows/ci.yml`: adds `-race -cover`, `staticcheck`, `govulncheck`, `npm audit`, e2e harness tests, and Docker build/run checks. | `staticcheck ./...` → exit 0, `go vet ./...` → exit 0 |

## Remaining Items Tracked for P1/P2
- **Phase 2 (P1 Engine):** extensible `Provider`/`Grader` interfaces, OpenAI-compatible provider, JSON numeric normalization (`2 == 2.0`), `regex`/`not_contains`/`json_schema` graders, per-case graders, structured/fenced LLM judge + prompt-injection boundary isolation, Wilson 95% CI + per-case regression diff + McNemar p-value + replay repeats inflation detection, confusion matrix in `calibrate`, dev/holdout leakage checks, full provenance metadata.
- **Phase 3 (P1 UX & MCP):** guided 6-step business UI with structured forms (replacing raw JSON textareas where practical), expanded MCP tools (`diff_reports`, `diagnose_failures`, `check_dataset_quality`, `calibrate_judge`, dynamic `production_handoff`, `ToolAnnotations`, optional `Split`, MCP tests).
- **Phase 4 (P2 Production):** local run history / dataset versioning store (`--store-dir`), OpenTelemetry trace/metric export, drift monitoring summary, and documented enterprise readiness boundaries.

## Residual Operational Risks (explicitly not claimed as solved)
- Single-user architecture: no multi-tenant RBAC, OIDC/SSO, or central secrets vault.
- Custom HTTP target adapters cannot guarantee cost caps prior to response because server-side token usage is self-reported.
- Automated LLM judge calls and live traffic ingestion require operator-configured credentials, data redaction, and explicit `--allow-network` authorization.
