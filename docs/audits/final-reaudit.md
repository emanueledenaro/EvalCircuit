# EvalCircuit — Final Independent Re-Audit (`v0.2.0`, Post-Neon Hardening)

**Branch:** `feat/evalcircuit-framework` (PR #1 against `main` at `507e174`, **not merged**)  
**Date:** 2026-12-26  

## 1. Verified Automated Checks (Exact Results)

| Check | Command | Result |
|---|---|---|
| Go unit & integration tests + race detector | `go test -race -cover -count=1 ./...` | **PASS** |
| Coverage — `cmd/evalcircuit` | `go test -race -cover ./...` | **64.7%** (v0.1.0: 0.0%) |
| Coverage — `internal/eval` | `go test -race -cover ./...` | **72.1%** (v0.1.0: 69.9%) |
| Coverage — `internal/mcpserver` | `go test -race -cover ./...` | **69.5%** (v0.1.0: 0.0%) |
| Coverage — `internal/netsec` | `go test -race -cover ./...` | **91.6%** (new) |
| Coverage — `internal/store` | `go test -race -cover ./...` | **79.1%** (new) |
| Coverage — `internal/telemetry` | `go test -race -cover ./...` | **79.0%** (new) |
| `go vet` & `staticcheck` | `go vet ./... && staticcheck ./...` | **PASS** (0 findings) |
| `govulncheck` | `govulncheck ./...` | **No vulnerabilities found.** (v0.1.0: 40 stdlib CVEs + `x/sys` CVE) |
| Full E2E suite (real compiled binary + harness) | `go test -tags=e2e -race ./e2e/...` | **PASS** (`28` tests: 25 `TestHarness_*` + 3 real `TestE2E_*` suites in `7.081s`) |
| UI TypeScript + Vite build | `cd ui && npm run build` | **PASS** (`evalcircuit-ui@0.2.0`, 1.66s) |
| UI dependency audit | `cd ui && npm audit --audit-level=low` | **found 0 vulnerabilities** |

## 2. Post-Neon Blocker & High-Priority Remediation

### All 5 Neon Pre-Merge Blockers Resolved
1. **Least-privilege Anthropic & uniform `--bind-key`:** Removed unconditional `AllowOfficialAnthropic: true` from `cmd/evalcircuit/main.go` and `NewRunner`; added explicit `--allow-official-anthropic` opt-in; eliminated ambient `ANTHROPIC_API_KEY` auto-reads in `internal/netsec/credentials.go`; added host-scoped `<ref>@<host[:port]>=<ENV>` bindings; unconditionally blocked IMDS/link-local before `AllowCIDRs` and rejected `/0` wildcards.
2. **Baseline integrity & mandatory `PolicyHash`:** Rejected baselines with missing `policy_hash`; extended `VerifyBaselineIntegrity` to check `Trial.Passed` vs `Grades/Error`, `P95MS`, `Cost`/`CostPerCorrect`, `CI95`, and variant set equality; made `--require-real` enforce signed baselines by default (unless explicit `--allow-unsigned-baseline`) and reject `--allow-insecure-http-loopback`.
3. **Budget cap pre-call reservation & honest `budget_guaranteed`:** Implemented atomic `BudgetTracker.Reserve`/`Settle` with worst-case per-trial estimation preventing concurrent overshoot (`TestNeonAudit_ConcurrentBudgetReservationPreventsOvershoot`); scanned `Case.Graders` for `judge`; preserved partial known target spend when a judge omits usage; forced `budget_guaranteed: false` when `max_tokens == 0` or custom HTTP adapters are used.
4. **Split `live` bypass via `Case.Graders` & ID collisions:** Extended `live` golden-answer grader checks to all `Case.Graders` and rejected ID collisions between suite and per-case graders in `Valid()`.
5. **Real E2E binary tests & `drift.go` fixes:** Added `e2e/evalcircuit_e2e_test.go` testing the real compiled binary end-to-end (critical failure blocking, `policy_hash` tamper rejection, credential isolation, SSRF redirect blocking, OpenAI mock, OTLP/JSON, MCP stdio, hardened `serve` with Bearer auth) and updated CI to run the full `./e2e/...` package; fixed `drift.go` critical-failure blind spot (`[1,0,10]`), strict hash/provider/operational filtering, rolling `--window`, and cost-per-correct drift detection.

### High-Value P1 Findings Also Resolved
- **Judge XML boundary escaping (`graders_ext.go`):** Case-insensitive cross-tag regex `untrustedBoundaryTagRe` escapes all boundary tag variants across input/expected/output.
- **Strict fail-closed `json_schema` (`graders_ext.go`, `config.go`):** Rejects unsupported keywords (e.g. `minItems`) in `Valid()`, supports union `type` arrays, and accepts `json.Number("2.0")` as `integer`.
- **`ParseOpenAI` & `response_format=json` (`providers.go`):** Requires `finish_reason == "stop"`, clears `InputTokens` when `prompt_tokens_details.cached_tokens > 0`, and fails with `ErrorKindProvider` on invalid JSON under `response_format: "json"`.
- **Thread-safe extensible registries (`providers.go`, `graders_ext.go`, `config.go`):** Added `sync.RWMutex` and wired `HasProvider`/`HasGrader` into `Valid()`.
- **OTLP/JSON proto3 compliance (`internal/telemetry/otel.go`):** Encodes `intValue` as JSON strings (`"1"`), records real run `DurationMS` on `rootSpan`, and writes atomically.
- **MCP server (`internal/mcpserver/server.go`):** Scans `Case.Graders` for `offline_limitations`, validates integrity & compatibility in `diff_reports`, adds `by_variant` to `diagnose_failures`, caps `ReviewsJSON` size, and emits real `host:port`, `--allow-official-anthropic`, host-scoped `--bind-key`, and `baseline_command` in `production_handoff`.
- **Dashboard & UI (`serve.go`, `ui/src/`):** Strict `strings.CutPrefix("Bearer ")`, disabled directory listing, rejected `Judge` in `/api/run`, wired `baseline` diff and in-memory Bearer token in UI, displayed improvements/signature/budget note in `ReportStep`, bumped `ui/package.json` to `0.2.0`.

## 3. Honest Remaining Limitations (Not Claimed)
- Single-node, single-user architecture (no SSO/OIDC, RBAC, multi-tenancy, central secrets vault, or PostgreSQL/ClickHouse).
- Single-turn evaluation model (no multi-turn/agentic trajectories or RAG metrics).
- No automated frontend unit/Playwright tests yet (`ui/` verified via `tsc --noEmit`, `vite build`, and `npm audit`).
- Live provider APIs (Anthropic/OpenAI) verified via local mock servers only; no paid calls executed.
