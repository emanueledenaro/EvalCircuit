# EvalCircuit — Final Independent Re-Audit (`v0.2.0`)

**Branch:** `feat/evalcircuit-framework` (PR against `main` at `507e174`, **not merged**)  
**Date:** 2026-12-26  
**Scope:** End-to-end verification after Phases 1 (P0), 2 (P1 Engine), 3 (P1 UX & MCP), and 4 (P2 Production Foundations).

## 1. Verified Automated Checks (Exact Results)

| Check | Command | Result |
|---|---|---|
| Go unit & integration tests + race detector | `go test -race -cover -count=1 ./...` | **PASS** |
| Coverage — `cmd/evalcircuit` | `go test -race -cover ./...` | **64.5%** (baseline: 0.0%) |
| Coverage — `internal/eval` | `go test -race -cover ./...` | **70.4%** (baseline: 69.9%) |
| Coverage — `internal/mcpserver` | `go test -race -cover ./...` | **74.4%** (baseline: 0.0%) |
| Coverage — `internal/netsec` | `go test -race -cover ./...` | **93.2%** (new) |
| Coverage — `internal/store` | `go test -race -cover ./...` | **76.3%** (new) |
| Coverage — `internal/telemetry` | `go test -race -cover ./...` | **93.1%** (new) |
| `go vet` | `go vet ./...` | **PASS** (0 findings) |
| `staticcheck` | `staticcheck ./...` | **PASS** (0 findings; baseline had `ST1013`) |
| `govulncheck` | `govulncheck ./...` | **No vulnerabilities found.** (baseline: 40 reachable Go 1.25.0 stdlib CVEs + `x/sys` CVE) |
| E2E opaque-box harness | `go test -tags=e2e -race -run TestHarness ./e2e/...` | **PASS** (`7.607s`) |
| UI TypeScript + Vite build | `cd ui && npm run build` | **PASS** (`tsc --noEmit && vite build`, 1.49s) |
| UI dependency audit | `cd ui && npm audit --audit-level=high` | **found 0 vulnerabilities** |
| Docker end-to-end | `docker build` + `validate` + `check-dataset` + `run` + `serve` | **PASS** (`{"status":"ok"}` on `/healthz`, HTML served from `/` via host port mapping) |

## 2. Audit Item Disposition Summary

### Phase 1 — P0 (Security & Correctness) — **Resolved**
- `1.1` Diagnostic sanitized transport errors (`provider.go`, `TestP0_TransportErrorPreservesDiagnostics`).
- `1.2` Context cancellation returns `ErrorKindCancelled` / exit `1` instead of partial quality report (`run.go`, `TestP0_CancellationReturnsCancelledErrorNotQualityReport`).
- `1.3` Batch-vs-batch baseline comparison fixed (`b.Provider != st.Provider`, `TestP0_BatchVsBatchBaselineComparable`).
- `1.5` Bounded retries (`429/502/503/504`) with backoff/jitter/`Retry-After` and tuned `http.Transport` (`MaxIdleConnsPerHost: 64`, `Proxy: nil`, `TLS >= 1.2`).
- `1.7` Per-subcommand CLI `FlagSet` (`validate`, `check-dataset`, `run`, `batch`, `calibrate`, `history`, `drift`, `mcp`, `serve`).
- `2.1` Stable SHA-256 `BatchCustomID(variantID, caseID, repeat)` replacing positional `v%d-c%d-r%d` (`TestP0_BatchReorderingPreservesCriticalMapping`).
- `4.1` Credential isolation via `netsec.CredentialResolver` and explicit `--bind-key <ref>=<ENV>` (`TestP0_CredentialExfiltrationBlocked`).
- `4.2` SSRF / DNS-rebinding / redirect defense via `netsec.SafeDialer` and `PolicyTransport` (`TestP0_SSRFBlockedByDefault`).
- `4.3` `PolicyDigest` over thresholds + stats-vs-trials integrity check + optional HMAC-SHA256 signing/verification (`TestP0_BaselineTamperingAndThresholdLooseningBlocked`, `TestCLI_SignedReportAndBaselineVerification`).
- `4.4` Thread-safe `BudgetTracker` (`--max-budget-usd`) + honest `budget_guaranteed` notice (`TestP0_BudgetCapAbortsRun`).
- `4.5` Go `1.26.12` + `golang.org/x/sys v0.51.0` (`govulncheck`: 0 vulnerabilities).
- `4.7` Hardened dashboard (`CSP`, `X-Frame-Options: DENY`, `Referrer-Policy`, `Content-Type: application/json`, timeouts, optional Bearer auth, `/healthz`).
- `4.8` Additive metadata fields tolerated in HTTP target response (`TestP0_RetryOn429AndAdditiveHTTPFields`).
- `5.1` Docker/dashboard configurable `--listen`, non-loopback auth guard, `ca-certificates` installed (`DOCKER_FINAL_OK`).
- `5.3` CI hardened with `-race -cover`, `staticcheck`, `govulncheck`, `npm audit`, e2e harness tests, and Docker build/run checks.

### Phase 2 — P1 (Engine Quality) — **Resolved**
- `1.4` Extensible `Provider` & `GraderImpl` registries (`providers.go`, `graders_ext.go`).
- `6.2` Added OpenAI-compatible Chat Completions adapter (`openai`) with `temperature`, `top_p`, `response_format`, `model_resolved`, and `stop_reason` provenance.
- `2.4` Canonical JSON numeric equality (`2 == 2.0`), `regex`, `not_contains`, `json_schema` subset validator, and per-case `Case.Graders`.
- `2.3` / `4.6` LLM judge: custom prompt preamble preserved, rubric/criteria in system prompt, XML-escaped untrusted data boundaries, markdown code-fence JSON extraction.
- `2.2` Wilson 95% confidence intervals, `EffectiveSampleCount` (replay inflation flagged), per-case paired regression diffs (`pass->fail`/`fail->pass`), exact two-sided McNemar p-values.
- `2.6` Calibration confusion matrix (`TP`, `FP`, `TN`, `FN`, `UnknownJudge`, precision, recall, FPR, FNR, binary κ alongside unknowns, transparent sample-size note).
- `2.7` Dataset quality / anti-leakage analyzer (`CheckDatasetQuality` + `check-dataset` CLI command).
- `2.8` Eliminated silent scalar JSON coercion (`"123"` stays string unless `response_format: "json"`).
- `5.4` Report `Provenance` (`evalcircuit_version`, `vcs_revision`, `go_version`, `execution_mode`, `models_resolved`).

### Phase 3 — P1 (UX & MCP) — **Resolved**
- `1.6` / `6.1` Replaced manually minified 37-line `main.tsx` with clean, modular 6-step React/TypeScript wizard (`ui/src/types.ts`, `JSONDraftEditor.tsx`, `DatasetStep.tsx`, `MethodsStep.tsx`, `ReportStep.tsx`, `main.tsx`, `style.css`) with structured forms, cursor-safe developer JSON toggle, leakage warnings, Wilson CIs, baseline diff view, `output_hash` display, and parametric CI commands.
- `3.1`–`3.5` Expanded MCP server to 8 read-only offline tools (`eval_blueprint`, `validate_suite`, `check_dataset_quality`, `run_replay` with optional `split` & `reviews_json`, `diagnose_failures`, `diff_reports`, `calibrate_judge`, dynamic `production_handoff`), `ToolAnnotations`, prompt template (`design_business_eval`), and schema resource (`evalcircuit://schema/suite-v1`).

### Phase 4 — P2 (Production Foundations) — **Implemented (Single-Node Scope)**
- Local content-addressed dataset versioning and append-only run history ledger (`internal/store/store.go`, `--store-dir`, `history`).
- Rolling drift detection (`internal/store/drift.go`, `drift`).
- Zero-dependency redacted OpenTelemetry OTLP/JSON export (`internal/telemetry/otel.go`, `--otel-out`).

## 3. Honest Remaining Gaps & Limitations (Do Not Overclaim)
1. **Not multi-tenant enterprise SaaS:** No SSO/OIDC, RBAC, tenant isolation, central secrets vault, or distributed DB (PostgreSQL/ClickHouse).
2. **Single-turn evaluation model:** Multi-turn conversations, agent tool-call trajectories, and RAG retrieval metrics are not implemented.
3. **Budget cap on custom HTTP adapters:** Server-side token usage is self-reported after the response; EvalCircuit honestly sets `budget_guaranteed: false` when a strict pre-call guarantee is impossible.
4. **Offline MCP judge limitation:** `run_replay` cannot call external judge APIs offline; it explicitly returns `offline_limitations` so agents do not misread `unknown` judge verdicts as model failures.
5. **Coverage targets for full audit rigor:** `internal/eval` is `70.4%`, `cmd/evalcircuit` is `64.5%`, `internal/mcpserver` is `74.4%` — strong improvement over baseline, though pushing `internal/eval` and `cmd` above 80–85% (plus adding Playwright/Vitest UI tests and executing the full `e2e/` mock suite beyond `TestHarness`) remains valuable follow-up work.
6. **Live provider calls not executed:** Per audit rules, Anthropic/OpenAI calls were verified strictly against local mock servers — no paid API calls were made.
