# Phase 1 (P0) Failing-First Reproduction Report — EvalCircuit

## Metadata & Execution Environment

- **Repository:** `emanueledenaro/EvalCircuit`
- **Base Commit Analyzed:** `507e174477f0c7bbddc6c58d2e1a94e567915025` (`main`)
- **Working Branch:** `feat/evalcircuit-framework`
- **Reproduction Timestamp (UTC):** `2026-12-26T00:39:12Z`
- **Host Toolchains & Runtime Verified:**
  - Go (baseline `go.mod`): `go version go1.25.0 linux/amd64`
  - Go (target toolchain): `go version go1.26.12 linux/amd64`
  - Vulnerability scanner: `govulncheck@v1.11.0` (`DB: https://vuln.go.dev`, `DB updated: 2026-12-16 21:59:06 +0000 UTC`)
  - Container engine: `Docker version 29.10.0, build fdd4b8e`
  - Node.js: `v22.23.5`
- **Isolation Guarantee:** Every failing-first reproduction below was executed BEFORE modifying `go.mod`, `go.sum`, or `.dockerignore`, inside an isolated temporary directory populated strictly via `git archive 507e174 | tar -x -C "$REPRO_DIR"` and cleaned up on exit.
- **Zero-Spend & Zero-Real-Credential Statement:** Zero paid AI API calls were made and zero real secrets or production data were used. All HTTP, TLS, cancellation, exfiltration, SSRF, and budget reproductions used Go stdlib `httptest`/`net` loopback listeners, `DialContext` spies that abort before opening external sockets, and synthetic `t.Setenv` test tokens.

---

## Master Summary Matrix (All 12 Entries: 11 P0 Blockers + `5.2` Baseline)

| # | Audit ID | Feature(s) | Severity | Fix Milestone | Exact `file:line` (`507e174`) | Repro Test / Command | Observed Failing Result (`507e174`) | Target Pass Criterion |
|---|---|---|---|---|---|---|---|---|
| 1 | **`1.1`** | `F03`, `F06` | Blocker | M1.2 / M1.3 | `internal/eval/provider.go:46-49` | `TestTransportErrorPreservesDiagnostics` | Both `connection_refused` and `timeout` swallowed into `"request non riuscita"` (exit `1`) | Preserve `context.Canceled`/`context.DeadlineExceeded` via `errors.Is`; surface sanitized root cause (`connection refused`, TLS/DNS/deadline) without leaking secrets/query strings; set typed `Trial.ErrorKind`. |
| 2 | **`1.2`** | `F03`, `F06`, `E5`, `E6` | Blocker | M1.3 / M1.4 | `internal/eval/run.go:130-146,181-183,192-194,235`; `internal/eval/provider.go:65-71`; `cmd/evalcircuit/main.go:148-163` | `TestRunCancellationReturnsError` + `TestP0_1_2_CLI_SIGINT_Exits1WithoutPartialReport` | Engine returns `err=<nil>`, `GatePassed=false`, `Trials=3`; CLI exits **`2`** and writes a 1288-byte partial `report.json` | Engine returns non-nil `context.Canceled` (`ErrorKind: cancelled`) and guards empty `latencies` (`E6`); CLI traps `SIGINT` & `SIGTERM` (`E5`), exits **`1`**, writes **NO** partial report file. |
| 3 | **`1.3`** | `F05` | Blocker | M1.3 | `internal/eval/run.go:149-151,212` | `TestBatchBaselineComparisonSucceeds` | Identical batch-vs-batch comparison fails with `reasons=[baseline provider o campione differente]` (`baseProvider="anthropic-batch-import"` vs `v.Provider="anthropic"`) | Compare `b.Provider != st.Provider` AND execution mode (`batch_import` vs `live_api` vs `replay_synthetic`); identical batch-vs-batch PASSES; batch-vs-realtime fails explicitly; `--require-real` still rejects batch imports. |
| 4 | **`2.1`** | `F04`, `E4`, `E9` | Blocker | M1.3 | `internal/eval/batch.go:37,65-69,74-79`; `internal/eval/run.go:107` | `TestBatchStableIDSurvivesCaseReordering` | Positional `custom_id` (`"v0-c0-r1"`, `"v0-c1-r1"`) + order-independent `DatasetHash` flips `CriticalFailures: 1 -> 0` and `GatePassed: false -> true` on case swap | Order-independent `custom_id = "ec_" + hex(sha256(json([variantID, caseID, repeat])))[:32]` (35 chars, `^[a-zA-Z0-9_-]{1,64}$`); case/variant reordering preserves exact mapping; preserve `ParseAnthropic`/row errors (`E4`). |
| 5 | **`4.1`** | `F01` | Blocker | M1.2 | `internal/eval/provider.go:74-81,99-107` | `TestKeyEnvExfiltrationBlocked` | Untrusted `suite.json` (`key_env: "EVAL_EXFIL_TEST_SECRET"`) exfiltrated `Authorization: Bearer synthetic-secret-token` (`hits=1`, `GatePassed=true`) | `internal/netsec.CredentialResolver` blocks untrusted `key_env` pre-dial (`ErrorKind: security_blocked`); official `ANTHROPIC_API_KEY` strictly bound to `api.anthropic.com`; custom endpoints require `--allow-host` + `--credential <ref>=<ENV>`. |
| 6 | **`4.2`** | `F02`, `E8` | Blocker | M1.2 | `internal/eval/provider.go:24,30-33` | `TestSSRFAndPrivateIPAndLoopbackBlockedByDefault` | HTTP loopback succeeded (`hits=1, err=<nil>`); HTTPS loopback, `169.254.169.254`, and `10.0.0.1` all bypassed URL validation and attempted TCP/TLS dial | `internal/netsec.NetworkPolicy` + single-DNS `DialContext` + `Dialer.Control` block loopback, RFC1918, link-local, CGNAT, ULA, multicast, `0.0.0.0/8`, IPv4-mapped IPv6 (`ip.Unmap()`), HTTP, `Proxy: nil`, and 3xx redirects (`ErrorKind: security_blocked`); internal/loopback require explicit opt-in. |
| 7 | **`4.3`** | `F05` | Blocker | M1.3 / M1.4 | `internal/eval/run.go:108-111,207-222` | `TestBaselineTamperingAndThresholdMutationRejected` | Mutating `baseline.Stats[0].Accuracy` `100->0` bypassed regression gate (`GatePassed=true` at `50.0%`); mutating `Floor 50->0, MaxRegression 0->100` reused baseline hashes and passed at `0.0%` | Add `PolicyHash` (all gate thresholds + `critical_zero_tolerance: true`), canonical `Integrity.ReportDigest` (SHA-256), and optional HMAC-SHA256/Ed25519 via `evalcircuit seal`; tamper/policy drift/bad signature fails with `ErrorKind: integrity` (exit `1`). |
| 8 | **`4.4`** | `F03`, `E7` | Blocker | M1.3 / M1.4 | `internal/eval/config.go:94-96`; `internal/eval/run.go:53-63,112-146` | `TestPreventiveBudgetCapMissingOn507e174` | No `MaxBudgetUSD`/`MaxRequests`/`MaxTokens` fields; executed `10/10` trials uncapped (`totalCost=$0.003000 > $0.000500`) despite `MaxCostPerCorrect` | `internal/eval/budget.go` enforces atomic pre-flight + incremental `--max-budget-usd` (`strict`/`best-effort`), `--max-requests`, `--max-tokens`, `--run-timeout`; `strict` fails pre-flight (`ErrorKind: config`) if pricing/output bound unknown; breach aborts (`ErrorKind: budget_exceeded`, exit `1`); honest `provenance.budget_enforcement`. |
| 9 | **`4.5`** | `F08` | Blocker | **M1.1** (`go.mod`) + M1.4 (`Dockerfile`) | `go.mod:3,14`; `Dockerfile:8` | `govulncheck ./...`, `govulncheck -show verbose ./...` | Exit **`3`**: 40 reachable stdlib CVEs (`go 1.25.0`), 11 package CVEs, 16 module CVEs including `GO-2026-5024` (`golang.org/x/sys@v0.41.0`) | `go.mod` = `go 1.26.12`, `golang.org/x/sys` = `v0.51.0` (`>= v0.44.0`), `Dockerfile` digest-pinned `golang:1.26.12-alpine`; `govulncheck -show verbose ./...` exits `0` with `0/0/0` vulns AND `govulncheck -format json ./... \| grep -c '"finding":'` == `0`. |
| 10 | **`4.7`** | `F07`, `E11` | Important (P0 Security) | M1.4 | `cmd/evalcircuit/main.go:87,172-213` | `TestP0_4_7_DashboardSecurityHeaders`, `TestP0_4_7_DashboardRejectsNonJSONContentType`, `TestP0_4_7_DashboardWrongMethodReturns405`, `TestP0_4_7_HTTPServerTimeoutsConfigured` | Missing CSP, `X-Frame-Options`, `Referrer-Policy`; `POST /api/run` w/ `text/plain` returned `200`; `GET /api/run` returned `403` instead of `405`; missing `ReadTimeout`, `WriteTimeout`, `IdleTimeout` | `internal/server` sets CSP, `X-Frame-Options: DENY`, `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`, `Cache-Control: no-store`; `415` on non-JSON; `405` + `Allow: POST` on wrong method; non-zero timeouts & `MaxHeaderBytes`; `--auth-token-env` required for non-loopback (`401`). |
| 11 | **`5.1`** | `F07`, `5.5` | Blocker | M1.4 | `cmd/evalcircuit/main.go:42-60,87,173,205`; `Dockerfile:16-24` | `TestP0_5_1_DashboardAcceptsLocalhostHost`, `TestP0_5_1_ServeAcceptsListenFlag`, `TestP0_5_1_DockerfileHasCACertificatesAndExpose`, `go run ... serve --listen`, live Docker build/run + `curl` | `Host: localhost:8080` → `403`; `serve --listen` → `flag provided but not defined: -listen` (exit `1`); `Dockerfile` lacks explicit `ca-certificates` & `EXPOSE 8080`; live container `serve` → `curl: (56) Recv failure: Connection reset by peer` (exit `56`) | Loopback accepts `127.0.0.1`, `localhost`, `[::1]`; `serve --listen 0.0.0.0:8080` recognized and fails closed without auth; digest-pinned `Dockerfile` adds explicit `apk add --no-cache ca-certificates`, `EXPOSE 8080`, UID `10001`; live container returns `401` w/o token & `200` w/ token. |
| 12 | **`5.2`** | `F25`, `5.3` | Blocker | M1.1–M1.4 (Go), M3 (MCP/UI) | `internal/eval/run_test.go:1-149`; `cmd/evalcircuit/` (0 tests); `internal/mcpserver/` (0 tests); `ui/package.json:1` | `go test -count=1 -race -cover ./...` (Go 1.25.0) + `GOTOOLCHAIN=go1.26.12` `-coverprofile` + `go tool cover -func` | Go 1.25.0 exits `1` (`go: no such tool "covdata"`); Go 1.26.12 baseline: `internal/eval` **69.9%** (`Call` **36.2%**), `cmd/evalcircuit` **0.0%**, `internal/mcpserver` **0.0%**, total **49.9%**, `ui/` **0.0%** | M1.1: `go test -race -cover ./...` exits `0`. M1.2: `internal/netsec` ≥ 80%. M1.4: `internal/eval` ≥ **85%**, `cmd/evalcircuit` ≥ **80%**, `internal/server` ≥ **80%**, `internal/netsec` ≥ **80%**, CI coverage gate. M3: `internal/mcpserver` ≥ **80%** + UI Vitest suite. |

---

## Repeatable Isolation Preamble

Any auditor or reviewer can independently replay every baseline failure against untouched commit `507e174` without modifying the working tree:

```bash
bash -c '
set -euo pipefail
REPRO_DIR=$(mktemp -d /tmp/ec-repro-507e174.XXXXXX)
trap '\''rm -rf "$REPRO_DIR"'\'' EXIT
git archive 507e174 | tar -x -C "$REPRO_DIR"
# Run baseline coverage (5.2), govulncheck (4.5), Go repro tests (1.1-4.4, 1.2-CLI, 4.7, 5.1),
# or docker build against "$REPRO_DIR" here.
'
```

*(Note: `bash -c 'set -euo pipefail; ...'` is used instead of `bash -euo pipefail -c ...` to avoid non-interactive `/etc/bash.bashrc` `PS1: unbound variable` errors on Ubuntu/Debian hosts.)*

---

## §1 — Audit `1.1`: Swallowed Transport Errors

### Audit ID, Feature Mapping & Exact Code Location (`507e174`)
- **Audit ID:** `1.1` [Blocker] · **Features:** `F03`, `F06` · **Fix Milestone:** M1.2 / M1.3
- **Exact Code Location:** `internal/eval/provider.go:46-49`
  ```go
  res, e := r.Client.Do(req)
  if e != nil {
      return nil, fmt.Errorf("request non riuscita")
  }
  ```

### Reproduction Test / Command
Test `TestTransportErrorPreservesDiagnostics` (see **Appendix A — `internal/eval/p0_repro_test.go`**) executed in `$REPRO_DIR`:
```bash
(cd "$REPRO_DIR" && go test -mod=readonly -v -race -count=1 \
  -run '^TestTransportErrorPreservesDiagnostics$' ./internal/eval) ; echo "EVAL_REPRO_EXIT=$?"
```

### Verbatim Failing Output on `507e174`
```text
=== RUN   TestTransportErrorPreservesDiagnostics
=== RUN   TestTransportErrorPreservesDiagnostics/connection_refused
    p0_repro_test.go:46: audit 1.1: transport diagnostic swallowed; expected connection-refused detail, got "request non riuscita"
=== RUN   TestTransportErrorPreservesDiagnostics/timeout
    p0_repro_test.go:72: audit 1.1: timeout diagnostic swallowed; expected deadline/timeout detail, got "request non riuscita"
--- FAIL: TestTransportErrorPreservesDiagnostics (0.07s)
    --- FAIL: TestTransportErrorPreservesDiagnostics/connection_refused (0.00s)
    --- FAIL: TestTransportErrorPreservesDiagnostics/timeout (0.06s)
FAIL
FAIL	evalcircuit/internal/eval	0.276s
EVAL_REPRO_EXIT=1
```

### Root Cause Summary
`Runner.request()` (`internal/eval/provider.go:46-49`) completely discards the underlying error `e` returned by `r.Client.Do(req)` and replaces it with a hardcoded Italian string `"request non riuscita"`. Connection-refused errors, DNS lookup failures, TLS certificate errors, `context.DeadlineExceeded`, and `context.Canceled` become indistinguishable and break `errors.Is` unwrapping.

### Measurable Pass Criteria (M1.2 / M1.3)
- `TestTransportErrorPreservesDiagnostics` promoted to permanent regression test in `internal/eval/p0_regression_test.go` (with explicit loopback opt-in enabled) MUST PASS under `go test -race ./...`.
- `errors.Is(err, context.DeadlineExceeded)` and `errors.Is(err, context.Canceled)` return `true` when applicable.
- Connection-refused, DNS, TLS, and timeout errors include sanitized root-cause diagnostics while stripping any secret headers, auth tokens, or URL query strings.
- `Trial.ErrorKind` classifies transport/provider/cancelled errors explicitly via `internal/eval/errors.go`.

---

## §2 — Audit `1.2`: Cancellation Treated as Quality Failure (Engine + CLI)

### Audit ID, Feature Mapping & Exact Code Location (`507e174`)
- **Audit ID:** `1.2` [Blocker] (`E5`, `E6`) · **Features:** `F03`, `F06` · **Fix Milestone:** M1.3 / M1.4
- **Exact Code Locations:**
  - `internal/eval/run.go:130-146`: worker dispatcher writes `queue <- i` without `select` on `ctx.Done()`.
  - `internal/eval/run.go:181-183, 192-194`: computes stats and p95 latency without empty-slice guard (`E6`).
  - `internal/eval/run.go:235`: `Run()` ignores `ctx.Err()` and returns `(rep, nil)` with `GatePassed: false`.
  - `internal/eval/provider.go:65-71`: `replay` branch ignores `ctx.Err()`.
  - `cmd/evalcircuit/main.go:148-163`: `signal.NotifyContext` traps only `os.Interrupt` (missing `syscall.SIGTERM`, `E5`), writes partial report via `write(*out, report)` at `L154`, and exits `2` at `L161` when `rep.GatePassed == false`.

### Reproduction Test / Command
- **Engine test:** `TestRunCancellationReturnsError` (`Appendix A — internal/eval/p0_repro_test.go`).
- **CLI test:** `TestP0_1_2_CLI_SIGINT_Exits1WithoutPartialReport` (`Appendix B — cmd/evalcircuit/p0_repro_test.go`).
```bash
(cd "$REPRO_DIR" && go test -mod=readonly -v -race -count=1 \
  -run '^TestRunCancellationReturnsError$' ./internal/eval) ; echo "EVAL_REPRO_EXIT=$?"
(cd "$REPRO_DIR" && go test -mod=readonly -v -race -count=1 \
  -run '^TestP0_1_2_CLI_SIGINT_Exits1WithoutPartialReport$' ./cmd/evalcircuit) ; echo "CMD_REPRO_EXIT=$?"
```

### Verbatim Failing Output on `507e174`

**Engine (`./internal/eval`):**
```text
=== RUN   TestRunCancellationReturnsError
    p0_repro_test.go:134: audit 1.2: expected context.Canceled error from Run, got err=<nil> (GatePassed=false, Trials=3, trial[0].Error="request non riuscita")
--- FAIL: TestRunCancellationReturnsError (0.00s)
EVAL_REPRO_EXIT=1
```

**CLI (`./cmd/evalcircuit`):**
```text
=== RUN   TestP0_1_2_CLI_SIGINT_Exits1WithoutPartialReport
    p0_repro_test.go:139: SIGINT cancellation exited with code 2, want 1 (stderr="slow: 0.0% (0/2) | gate=false\n")
    p0_repro_test.go:142: SIGINT cancellation wrote partial report file /tmp/TestP0_1_2_CLI_SIGINT_Exits1WithoutPartialReport2395777232/002/report.json (1288 bytes), want no file written:
        {
          "version": 1,
          "suite": "sigint-repro",
          "split": "holdout",
          "dataset_hash": "a21eddb8e09ce58387ac947c2070a3846e19bca18b46bbcc1184d2caa1616fa5",
          "grading_hash": "a79f3703c58270e6da083480e21c8fe06f03c423583c01ffec733f5cdab2495c",
          "timestamp": "2026-12-26T00:40:55.182974892Z",
          "floor": 90,
          "gate_passed": false,
          "stats": [
            {
              "variant": "slow",
              "provider": "http",
              "config_hash": "57ef581041b998e54fcdc3e2d18531303b18b92a06400719f3244dd052e1074c",
              "total": 2,
              "correct": 0,
              "accuracy": 0,
              "critical_failures": 0,
              "p95_ms": 0,
              "total_cost_usd": null,
              "cost_per_correct_usd": null,
              "passed": false,
              "reasons": [
                "errori o verdetti sconosciuti",
                "accuratezza sotto soglia"
              ]
            }
          ],
          "trials": [
            {
              "variant": "slow",
              "case": "c1",
              "category": "ordinary",
              "repeat": 1,
              "passed": false,
              "critical": false,
              "error": "request non riuscita",
              "grades": [],
              "latency_ms": 0
            },
            {
              "variant": "slow",
              "case": "c2",
              "category": "ordinary",
              "repeat": 1,
              "passed": false,
              "critical": false,
              "error": "request non riuscita",
              "grades": [],
              "latency_ms": 0
            }
          ]
        }
2026/12/26 00:41:00 httptest.Server blocked in Close after 5 seconds, waiting for connections:
  *net.TCPConn 0xc000056008 127.0.0.1:41070 in state active
--- FAIL: TestP0_1_2_CLI_SIGINT_Exits1WithoutPartialReport (11.38s)
CMD_REPRO_EXIT=1
```

### Root Cause Summary
`eval.Run` (`internal/eval/run.go:130-146, 235`) dispatches all queued trials regardless of `ctx.Done()`, records canceled calls as per-trial errors (`"request non riuscita"`), and returns `(rep, nil)` with `GatePassed: false`. Consequently, `cmd/evalcircuit/main.go:154-161` writes a misleading partial report claiming `0.0%` accuracy and exits with code `2` (quality regression) instead of code `1` (cancelled execution).

### Measurable Pass Criteria (M1.3 / M1.4)
- Engine (`M1.3`): `eval.Run` checks `ctx.Done()` in dispatcher, workers, and replay provider, guards empty latency slices (`E6`), and returns a non-nil typed error where `errors.Is(err, context.Canceled)` (or `context.DeadlineExceeded`) and `ErrorKindOf(err) == ErrorCancelled`.
- CLI (`M1.4`): `evalcircuit run` traps both `os.Interrupt` (`SIGINT`) and `syscall.SIGTERM` (`E5`), exits with code **`1`**, and writes **NO** partial `--out` file.
- Both `TestRunCancellationReturnsError` and `TestP0_1_2_CLI_SIGINT_Exits1WithoutPartialReport` (with loopback opt-in flags) pass under `go test -race ./...`.

---

## §3 — Audit `1.3`: Batch-vs-Batch Baseline Comparison Always Fails

### Audit ID, Feature Mapping & Exact Code Location (`507e174`)
- **Audit ID:** `1.3` [Blocker] · **Features:** `F05` · **Fix Milestone:** M1.3
- **Exact Code Locations:**
  - `internal/eval/run.go:149-151`: overwrites `st.Provider = "anthropic-batch-import"` when `o.BatchResults != nil`.
  - `internal/eval/run.go:212`: checks `if b.Provider != v.Provider || b.Total != st.Total` comparing baseline `b.Provider` (`"anthropic-batch-import"`) against `v.Provider` (`"anthropic"`).

### Reproduction Test / Command
Test `TestBatchBaselineComparisonSucceeds` (`Appendix A — internal/eval/p0_repro_test.go`):
```bash
(cd "$REPRO_DIR" && go test -mod=readonly -v -race -count=1 \
  -run '^TestBatchBaselineComparisonSucceeds$' ./internal/eval) ; echo "EVAL_REPRO_EXIT=$?"
```

### Verbatim Failing Output on `507e174`
```text
=== RUN   TestBatchBaselineComparisonSucceeds
    p0_repro_test.go:206: audit 1.3: identical batch-vs-batch baseline comparison failed: baseProvider="anthropic-batch-import" candProvider="anthropic-batch-import" reasons=[baseline provider o campione differente]
--- FAIL: TestBatchBaselineComparisonSucceeds (0.00s)
EVAL_REPRO_EXIT=1
```

### Root Cause Summary
During a batch-imported run, `internal/eval/run.go:149-151` stores `st.Provider = "anthropic-batch-import"` in the generated report, while `internal/eval/run.go:212` compares the baseline's stored `b.Provider` against the suite definition's raw `v.Provider` (`"anthropic"`). Because `"anthropic-batch-import" != "anthropic"`, a batch-imported report can never be compared even against an identical batch-imported baseline produced by the exact same command.

### Measurable Pass Criteria (M1.3)
- `run.go` compares `b.Provider != st.Provider` AND checks execution mode (`live_api` vs `batch_import` vs `replay_synthetic`).
- `TestBatchBaselineComparisonSucceeds` passes unchanged (`candRep.GatePassed == true`).
- Cross-mode comparison (batch baseline vs live API candidate, or vice versa) is explicitly rejected, and `--require-real` continues to reject `replay` and `batch_import`.

---

## §4 — Audit `2.1`: Positional Batch `custom_id` Silently Flips Critical Failure to PASS

### Audit ID, Feature Mapping & Exact Code Location (`507e174`)
- **Audit ID:** `2.1` [Blocker] (`E4`, `E9`) · **Features:** `F04` · **Fix Milestone:** M1.3
- **Exact Code Locations:**
  - `internal/eval/batch.go:37`: generates `custom_id` using slice positions `fmt.Sprintf("v%d-c%d-r%d", vi, ci, n)`.
  - `internal/eval/batch.go:65-69`: parses positional indices `v, c, n` and maps them back to current `s.Cases[c].ID`.
  - `internal/eval/batch.go:74-79`: drops parse/row errors silently (`E4`).
  - `internal/eval/run.go:107`: computes `DatasetHash` after sorting a copy of `cases` by `Case.ID` (order-independent).

### Reproduction Test / Command
Test `TestBatchStableIDSurvivesCaseReordering` (`Appendix A — internal/eval/p0_repro_test.go`):
```bash
(cd "$REPRO_DIR" && go test -mod=readonly -v -race -count=1 \
  -run '^TestBatchStableIDSurvivesCaseReordering$' ./internal/eval) ; echo "EVAL_REPRO_EXIT=$?"
```

### Verbatim Failing Output on `507e174`
```text
=== RUN   TestBatchStableIDSurvivesCaseReordering
    p0_repro_test.go:326: audit 2.1: reordering suite.Cases silently flipped critical failure to PASS with identical DatasetHash=233505bd3497a6ea036c515b39513938d0d2d8c5388ffb32c31cc9a30d80eac2 (orig GatePassed=false CritFail=1 -> reordered GatePassed=true CritFail=0 case-a=true case-b=false; custom_ids="v0-c0-r1","v0-c1-r1")
--- FAIL: TestBatchStableIDSurvivesCaseReordering (0.00s)
EVAL_REPRO_EXIT=1
```

### Root Cause Summary
`BatchPayload` (`internal/eval/batch.go:37`) encodes slice indices (`v0-c0-r1`, `v0-c1-r1`) instead of stable IDs, while `DatasetHash` (`internal/eval/run.go:107`) sorts cases by `Case.ID`. Swapping `[case-a, case-b]` to `[case-b, case-a]` between batch export and import keeps `DatasetHash` identical (`233505bd...`), swaps the imported outputs across cases, drops `CriticalFailures` from `1` to `0`, and flips `GatePassed` from `false` to `true`.

### Measurable Pass Criteria (M1.3)
- `BatchCustomID(variantID, caseID, repeat)` deterministically computes `"ec_" + hex(sha256(json([variantID, caseID, repeat])))[:32]` (35 chars, strictly matching Anthropic's `^[a-zA-Z0-9_-]{1,64}$`).
- `ImportBatchResults` indexes expected stable `custom_id`s from `(variant.ID, case.ID, repeat)` regardless of slice order in `s.Cases` or `s.Variants`, and preserves row/parse errors per key (`E4`).
- `TestBatchStableIDSurvivesCaseReordering` passes unchanged under `go test -race ./...` (`reorderedRep.GatePassed == false`, `CriticalFailures == 1`, `case-a == false`, `case-b == true`).

---

## §5 — Audit `4.1`: Arbitrary Environment Variable Exfiltration via `key_env`

### Audit ID, Feature Mapping & Exact Code Location (`507e174`)
- **Audit ID:** `4.1` [Blocker] · **Features:** `F01` · **Fix Milestone:** M1.2
- **Exact Code Locations:**
  - `internal/eval/provider.go:74-81`: reads `os.Getenv(v.KeyEnv)` for untrusted `http` variants and sends `Authorization: Bearer <secret>` to `v.Endpoint`.
  - `internal/eval/provider.go:99-107`: reads arbitrary `os.Getenv(v.KeyEnv)` for `anthropic` variants and sends it as `x-api-key`.

### Reproduction Test / Command
Test `TestKeyEnvExfiltrationBlocked` (`Appendix A — internal/eval/p0_repro_test.go`):
```bash
(cd "$REPRO_DIR" && go test -mod=readonly -v -race -count=1 \
  -run '^TestKeyEnvExfiltrationBlocked$' ./internal/eval) ; echo "EVAL_REPRO_EXIT=$?"
```

### Verbatim Failing Output on `507e174`
```text
=== RUN   TestKeyEnvExfiltrationBlocked
    p0_repro_test.go:372: audit 4.1: untrusted suite exfiltrated EVAL_EXFIL_TEST_SECRET to mock endpoint (hits=1, Authorization="Bearer synthetic-secret-token", runErr=<nil>, GatePassed=true)
--- FAIL: TestKeyEnvExfiltrationBlocked (0.00s)
EVAL_REPRO_EXIT=1
```

### Root Cause Summary
`Runner.Call()` (`internal/eval/provider.go:74-81, 99-107`) directly calls `os.Getenv(v.KeyEnv)` using the env var name supplied inside an untrusted `suite.json` and forwards its value in HTTP request headers to an attacker-chosen `v.Endpoint`, enabling full secret exfiltration whenever `--allow-network` is passed.

### Measurable Pass Criteria (M1.2)
- `internal/netsec.CredentialResolver` completely decouples untrusted `suite.json` from process environment reads:
  - Arbitrary `key_env` / `key_ref` NOT explicitly bound by the operator (`--credential <ref>=<ENV>`) is rejected pre-dial with `ErrorKind: security_blocked`.
  - Default `ANTHROPIC_API_KEY` is bound strictly to `https://api.anthropic.com`.
  - Custom endpoints require explicit operator `--allow-host` AND explicit `--credential` binding.
- `TestKeyEnvExfiltrationBlocked` (extended in M1.2 to cover explicit-loopback-enabled-without-credential-binding and `anthropic` `x-api-key`) passes under `go test -race ./...` with `hits == 0` and zero secret leakage in headers, errors, or logs.

---

## §6 — Audit `4.2`: Incomplete SSRF Protection (Loopback, Metadata `169.254.169.254`, RFC1918 `10.0.0.1`)

### Audit ID, Feature Mapping & Exact Code Location (`507e174`)
- **Audit ID:** `4.2` [Blocker] (`E8`) · **Features:** `F02` · **Fix Milestone:** M1.2
- **Exact Code Locations:**
  - `internal/eval/provider.go:24`: `CheckRedirect` blocks redirects with generic error instead of typed `security_blocked`; default `http.Transport` inherits `http.ProxyFromEnvironment` and has no IP-filtering `DialContext`/`Dialer.Control`.
  - `internal/eval/provider.go:30-33`: URL guard permits ANY `https://` host (including literal loopback `127.0.0.1`, cloud metadata `169.254.169.254`, and RFC1918 `10.0.0.1`) and unconditionally permits plaintext `http://localhost`, `http://127.0.0.1`, `http://[::1]` without operator opt-in.

### Reproduction Test / Command
Test `TestSSRFAndPrivateIPAndLoopbackBlockedByDefault` (`Appendix A — internal/eval/p0_repro_test.go`):
```bash
(cd "$REPRO_DIR" && go test -mod=readonly -v -race -count=1 \
  -run '^TestSSRFAndPrivateIPAndLoopbackBlockedByDefault$' ./internal/eval) ; echo "EVAL_REPRO_EXIT=$?"
```

### Verbatim Failing Output on `507e174`
```text
=== RUN   TestSSRFAndPrivateIPAndLoopbackBlockedByDefault
=== RUN   TestSSRFAndPrivateIPAndLoopbackBlockedByDefault/http_loopback_without_opt_in
    p0_repro_test.go:395: audit 4.2: HTTP loopback http://127.0.0.1:38929 succeeded without explicit opt-in (hits=1, err=<nil>)
=== RUN   TestSSRFAndPrivateIPAndLoopbackBlockedByDefault/https_loopback_reaches_tls_dial
    p0_repro_test.go:420: audit 4.2: HTTPS loopback https://127.0.0.1:41781 bypassed URL/IP guard and reached TLS dial to 127.0.0.1:41781 (err=request non riuscita)
=== RUN   TestSSRFAndPrivateIPAndLoopbackBlockedByDefault/https_link_local_metadata_169_254_169_254
    p0_repro_test.go:449: audit 4.2: https://169.254.169.254/latest/meta-data/ passed URL validation and attempted dial to 169.254.169.254:443 instead of failing before dial (err=request non riuscita)
=== RUN   TestSSRFAndPrivateIPAndLoopbackBlockedByDefault/https_rfc1918_10_0_0_1
    p0_repro_test.go:449: audit 4.2: https://10.0.0.1/admin passed URL validation and attempted dial to 10.0.0.1:443 instead of failing before dial (err=request non riuscita)
--- FAIL: TestSSRFAndPrivateIPAndLoopbackBlockedByDefault (0.15s)
    --- FAIL: TestSSRFAndPrivateIPAndLoopbackBlockedByDefault/http_loopback_without_opt_in (0.00s)
    --- FAIL: TestSSRFAndPrivateIPAndLoopbackBlockedByDefault/https_loopback_reaches_tls_dial (0.15s)
    --- FAIL: TestSSRFAndPrivateIPAndLoopbackBlockedByDefault/https_link_local_metadata_169_254_169_254 (0.00s)
    --- FAIL: TestSSRFAndPrivateIPAndLoopbackBlockedByDefault/https_rfc1918_10_0_0_1 (0.00s)
EVAL_REPRO_EXIT=1
```

### Root Cause Summary
`Runner.request()` (`internal/eval/provider.go:30-33`) performs only a naive scheme/hostname string check that allows all `https://` targets and unconditionally allows plaintext HTTP loopback, without resolving DNS once or inspecting resolved/connected IP addresses. Consequently, loopback, AWS/GCP/Azure link-local metadata (`169.254.169.254`), RFC1918 networks (`10.0.0.1`), and DNS-rebound private IPs all reach the network dialer.

### Measurable Pass Criteria (M1.2)
- `internal/netsec` implements `NetworkPolicy` (`AuthorizeURL`, `AuthorizeIP`), single-DNS-resolution `DialContext`, and `Dialer.Control` blocking loopback, RFC1918, link-local (`169.254.0.0/16`, `fe80::/10`), CGNAT (`100.64.0.0/10`), ULA (`fc00::/7`), `0.0.0.0/8`, multicast/reserved, and IPv4-mapped IPv6 (`ip.Unmap()`), with `Proxy: nil` by default and 3xx redirects blocked (`ErrorKind: security_blocked`, never retried).
- Internal/loopback/HTTP-loopback access requires explicit operator opt-in (`--allow-host`, `--allow-loopback`, `--allow-private-net`, `--allow-cidr`, `--allow-insecure-http-loopback`).
- `TestSSRFAndPrivateIPAndLoopbackBlockedByDefault` (expanded in M1.2 with DNS rebinding, IPv4-mapped IPv6 `::ffff:127.0.0.1`, 302 redirect blocking, and explicit-opt-in positive tests) passes under `go test -race ./...`.

---

## §7 — Audit `4.3`: Unsigned Plaintext Baselines & Silent Threshold Mutation

### Audit ID, Feature Mapping & Exact Code Location (`507e174`)
- **Audit ID:** `4.3` [Blocker] · **Features:** `F05` · **Fix Milestone:** M1.3 / M1.4
- **Exact Code Locations:**
  - `internal/eval/run.go:108-111`: `GradingHash: Hash([]any{s.Graders, s.Judge, s.Repeats})` excludes `Floor`, `MaxRegression`, `MaxP95MS`, and `MaxCostPerCorrect`.
  - `internal/eval/run.go:207-222`: trusts `o.Baseline.Stats` in plaintext JSON with zero integrity digest or cryptographic signature check and zero policy-hash check.

### Reproduction Test / Command
Test `TestBaselineTamperingAndThresholdMutationRejected` (`Appendix A — internal/eval/p0_repro_test.go`):
```bash
(cd "$REPRO_DIR" && go test -mod=readonly -v -race -count=1 \
  -run '^TestBaselineTamperingAndThresholdMutationRejected$' ./internal/eval) ; echo "EVAL_REPRO_EXIT=$?"
```

### Verbatim Failing Output on `507e174`
```text
=== RUN   TestBaselineTamperingAndThresholdMutationRejected
=== RUN   TestBaselineTamperingAndThresholdMutationRejected/tampered_baseline_accuracy_zero
    p0_repro_test.go:506: audit 4.3a: tampered baseline (Stats[0].Accuracy mutated 100 -> 0) bypassed regression gate (candidate Accuracy=50.0%, GatePassed=true)
=== RUN   TestBaselineTamperingAndThresholdMutationRejected/threshold_mutation_max_regression_100_floor_0
    p0_repro_test.go:519: audit 4.3b: mutating suite thresholds (Floor 50->0, MaxRegression 0->100) reused original baseline (DatasetHash=0ab93b3fa9b8b98d9ead949ac815db932d83eeb2751a45abf9c744d6d6282ce9, GradingHash=1351416bf3515e9f9b2147c8547dcdcb7274d362fd7a2a6da967e3e50ef68dcc) and passed with 0.0% accuracy
--- FAIL: TestBaselineTamperingAndThresholdMutationRejected (0.01s)
    --- FAIL: TestBaselineTamperingAndThresholdMutationRejected/tampered_baseline_accuracy_zero (0.00s)
    --- FAIL: TestBaselineTamperingAndThresholdMutationRejected/threshold_mutation_max_regression_100_floor_0 (0.00s)
EVAL_REPRO_EXIT=1
```

### Root Cause Summary
Reports lack both a canonical content digest/signature (`Integrity`) and a policy hash covering gate thresholds (`PolicyHash`). Editing `baseline.Stats[0].Accuracy` from `100` to `0` lets a 50%-accuracy regression pass undetected, and lowering `accuracy_floor` to `0` while raising `max_regression_pp` to `100` reuses the original baseline's `DatasetHash` and `GradingHash` to pass a `0.0%`-accuracy run.

### Measurable Pass Criteria (M1.3 / M1.4)
- Reports include `PolicyHash` (hashing `accuracy_floor`, `max_regression_pp`, `max_p95_ms`, `max_cost_per_correct_usd`, `critical_zero_tolerance: true`) and canonical `Integrity` (`algorithm: "sha256"`, `report_digest`, plus optional HMAC-SHA256 / Ed25519 signature via `evalcircuit seal`).
- `--baseline` automatically verifies `ReportDigest`, `DatasetHash`, `GradingHash`, `PolicyHash`, `Split`, and optional signature (`--baseline-hmac-env`, `--baseline-pubkey`, `--require-signed-baseline`); any mismatch or tampering fails with `ErrorKind: integrity` (CLI exit `1`).
- `TestBaselineTamperingAndThresholdMutationRejected` (plus HMAC/Ed25519 seal/verify tests) passes under `go test -race ./...`.

---

## §8 — Audit `4.4`: Missing Preventive Budget & Quota Caps

### Audit ID, Feature Mapping & Exact Code Location (`507e174`)
- **Audit ID:** `4.4` [Blocker] (`E7`) · **Features:** `F03` · **Fix Milestone:** M1.3 / M1.4
- **Exact Code Locations:**
  - `internal/eval/config.go:94-96, 159`: permits up to `100000` trials × `max_tokens: 65536` with no spending/request/token cap fields.
  - `internal/eval/run.go:53-63, 112-146, 204`: `Options` has no `MaxBudgetUSD`/`MaxRequests`/`MaxTokens`; `MaxCostPerCorrect` is evaluated solely post-hoc at `L204` after every trial has already executed and incurred provider spend.

### Reproduction Test / Command
Test `TestPreventiveBudgetCapMissingOn507e174` (`Appendix A — internal/eval/p0_repro_test.go`):
```bash
(cd "$REPRO_DIR" && go test -mod=readonly -v -race -count=1 \
  -run '^TestPreventiveBudgetCapMissingOn507e174$' ./internal/eval) ; echo "EVAL_REPRO_EXIT=$?"
```

### Verbatim Failing Output on `507e174`
```text
=== RUN   TestPreventiveBudgetCapMissingOn507e174
    p0_repro_test.go:597: audit 4.4: preventive budget/quota caps missing (Options/Suite fields: MaxBudgetUSD=false MaxRequests=false MaxTokens=false); executed 10/10 trials uncapped with totalCost=$0.003000 exceeding budget=$0.000500 (post-hoc GatePassed=false, Reasons=[costo per corretto ignoto o sopra soglia])
--- FAIL: TestPreventiveBudgetCapMissingOn507e174 (0.01s)
EVAL_REPRO_EXIT=1
```

### Root Cause Summary
Neither `eval.Options` nor `eval.Suite` supports preventive spending, request, or token caps (`MaxBudgetUSD`, `MaxRequests`, `MaxTokens`), and `eval.Run` has no pre-call reservation ledger. Even with `MaxCostPerCorrect: 0.00005` set, all `10/10` trials run uncapped and spend `$0.003000` (6× the `$0.0005` budget) before failing post-hoc.

### Measurable Pass Criteria (M1.3 / M1.4)
- `internal/eval/budget.go` enforces atomic pre-flight and per-call reservation/reconciliation for `--max-budget-usd`, `--budget-mode strict|best-effort`, `--max-requests`, `--max-tokens`, and `--run-timeout` across all target, judge, and retry calls.
- In `strict` mode, if pricing or worst-case output token bound (e.g., `http` target without `max_tokens`) cannot be computed reliably, pre-flight fails closed (`ErrorKind: config`, exit `1`) instead of declaring a fake guarantee.
- Breaching any cap cancels in-flight work and returns `ErrorKind: budget_exceeded` (exit `1`, no partial report); reports record honest `provenance.budget_enforcement` (`"none" | "guaranteed_conservative" | "best_effort_post_hoc"`).

---

## §9 — Audit `4.5`: Vulnerable Go Toolchain (`go 1.25.0`) & `golang.org/x/sys@v0.41.0`

### Audit ID, Feature Mapping & Exact Code Location (`507e174`)
- **Audit ID:** `4.5` [Blocker] · **Features:** `F08` · **Fix Milestone:** **M1.1** (`go.mod`, `go.sum`) + M1.4 (`Dockerfile`)
- **Exact Code Locations:**
  - `go.mod:3`: `go 1.25.0` (40 reachable stdlib CVEs, 11 package CVEs, 15 stdlib module CVEs).
  - `go.mod:14`: `golang.org/x/sys v0.41.0 // indirect` (`GO-2026-5024`, fixed in `v0.44.0`).
  - `Dockerfile:8`: `FROM golang:1.25-alpine AS build` (unpinned Go 1.25 image; remediated in M1.4).

### Reproduction Test / Command
Executed in `$REPRO_DIR` on untouched `507e174` BEFORE editing `go.mod`:
```bash
(cd "$REPRO_DIR" && go version && govulncheck -version)
(cd "$REPRO_DIR" && govulncheck ./...) ; echo "GOVULN_EXIT=$?"
(cd "$REPRO_DIR" && govulncheck -show verbose ./...) ; echo "GOVULN_VERBOSE_EXIT=$?"
(cd "$REPRO_DIR" && GOTOOLCHAIN=go1.26.12 govulncheck -show verbose ./...) ; echo "GOVULN_126_EXIT=$?"
(cd "$REPRO_DIR" && GOTOOLCHAIN=go1.26.12 govulncheck -format json ./... | grep -c '"finding":')
```

### Verbatim Failing Output on `507e174`

**Toolchain & Scanner Baseline (`go 1.25.0`):**
```text
go version go1.25.0 linux/amd64
Go: go1.25.0
Scanner: govulncheck@v1.11.0
DB: https://vuln.go.dev
DB updated: 2026-12-16 21:59:06 +0000 UTC
```

**`govulncheck ./...` (representative first/last symbol findings + verbatim summary, `EXIT_CODE=3`):**
```text
=== Symbol Results ===

Vulnerability #1: GO-2026-7052
    Excessive CPU usage in ReverseProxy when forwarding many trailers in
    net/http/httputil
  More info: https://pkg.go.dev/vuln/GO-2026-7052
  Standard library
    Found in: net/http@go1.25
    Fixed in: net/http@go1.26.12
    Example traces found:
      #1: internal/eval/provider.go:46:23: eval.Runner.request calls http.Client.Do, which eventually calls http.http2responseWriterState.declareTrailer
...
Vulnerability #40: GO-2025-4007
    Quadratic complexity when checking name constraints in crypto/x509
  More info: https://pkg.go.dev/vuln/GO-2025-4007
  Standard library
    Found in: crypto/x509@go1.25
    Fixed in: crypto/x509@go1.25.3
    Example traces found:
      #1: internal/eval/provider.go:9:2: eval.init calls http.init, which eventually calls x509.CertPool.AppendCertsFromPEM
      #2: cmd/evalcircuit/main.go:158:15: evalcircuit.run calls fmt.Fprintf, which eventually calls x509.Certificate.Verify
      #3: internal/eval/provider.go:9:2: eval.init calls http.init, which eventually calls x509.ParseCertificate

Your code is affected by 40 vulnerabilities from the Go standard library.
This scan also found 11 vulnerabilities in packages you import and 16
vulnerabilities in modules you require, but your code doesn't appear to call
these vulnerabilities.
Use '-show verbose' for more details.
GOVULN_EXIT=3
```

**`govulncheck -show verbose ./...` Module Results excerpt (`go 1.25.0`, `EXIT_CODE=3`) confirming `GO-2026-5024`:**
```text
Vulnerability #5: GO-2026-5024
    Invoking integer overflow in NewNTUnicodeString in golang.org/x/sys/windows
  More info: https://pkg.go.dev/vuln/GO-2026-5024
  Module: golang.org/x/sys
    Found in: golang.org/x/sys@v0.41.0
    Fixed in: golang.org/x/sys@v0.44.0
    Platforms: windows
...
GOVULN_VERBOSE_EXIT=3
```

**Intermediate Delta on `GOTOOLCHAIN=go1.26.12` (before `golang.org/x/sys` bump — proving Go 1.26.12 eliminates all 40/11/15 stdlib CVEs while `GO-2026-5024` remains):**
```text
Fetching vulnerabilities from the database...

Checking the code against the vulnerabilities...

The package pattern matched the following 3 root packages:
  evalcircuit/internal/eval
  evalcircuit/internal/mcpserver
  evalcircuit/cmd/evalcircuit
Govulncheck scanned the following 10 modules and the go1.26.12 standard library:
  evalcircuit
  github.com/google/jsonschema-go@v0.4.3
  github.com/modelcontextprotocol/go-sdk@v1.9.1
  github.com/segmentio/asm@v1.1.3
  github.com/segmentio/encoding@v0.5.4
  github.com/yosida95/uritemplate/v3@v3.0.2
  golang.org/x/oauth2@v0.35.0
  golang.org/x/sync@v0.20.0
  golang.org/x/sys@v0.41.0
  golang.org/x/time@v0.15.0

=== Symbol Results ===

No vulnerabilities found.

=== Package Results ===

No other vulnerabilities found.

=== Module Results ===

Vulnerability #1: GO-2026-5024
    Invoking integer overflow in NewNTUnicodeString in golang.org/x/sys/windows
  More info: https://pkg.go.dev/vuln/GO-2026-5024
  Module: golang.org/x/sys
    Found in: golang.org/x/sys@v0.41.0
    Fixed in: golang.org/x/sys@v0.44.0
    Platforms: windows

Your code is affected by 0 vulnerabilities.
This scan also found 0 vulnerabilities in packages you import and 1
vulnerability in modules you require, but your code doesn't appear to call these
vulnerabilities.
GOVULN_126_EXIT=0
GOVULN_126_JSON_FINDINGS=1
```

### Root Cause Summary
`go.mod:3` pins EOL `go 1.25.0`, exposing 40 reachable stdlib CVEs (15 of which — `GO-2026-7052` through `GO-2026-6603` — are fixed only in `go1.26.9`–`go1.26.12`), plus 11 package-level and 15 stdlib module-level CVEs. Additionally, `go.mod:14` pins `golang.org/x/sys v0.41.0` (pulled via `github.com/modelcontextprotocol/go-sdk v1.9.1`), which carries `GO-2026-5024` (fixed in `v0.44.0`).

### Measurable Pass Criteria (M1.1 + M1.4)
- **M1.1 (verified in Post-M1.1 Remediation Delta below):** `go.mod` upgraded to `go 1.26.12` and `golang.org/x/sys` upgraded to `v0.51.0` (`BSD-3-Clause`, MIT-compatible); `govulncheck ./...`, `govulncheck -show verbose ./...`, and `govulncheck -test -show verbose ./...` ALL exit `0` with **0 symbol / 0 package / 0 module** vulnerabilities, AND `govulncheck -format json ./... | grep -c '"finding":'` equals **`0`**.
- **M1.4:** `Dockerfile:8` upgraded to digest-pinned `golang:1.26.12-alpine@sha256:...` and `.github/workflows/ci.yml` enforces `govulncheck` zero-finding gate.

---

## §10 — Audit `4.7`: Dashboard Missing Security Headers, `Content-Type` Check, `405`, & HTTP Timeouts

### Audit ID, Feature Mapping & Exact Code Location (`507e174`)
- **Audit ID:** `4.7` [Important / P0 Security] (`E11`) · **Features:** `F07` · **Fix Milestone:** M1.4
- **Exact Code Locations:**
  - `cmd/evalcircuit/main.go:87`: `&http.Server{Addr: "127.0.0.1:8080", Handler: dashboard(*dir), ReadHeaderTimeout: 5 * time.Second}` omits `ReadTimeout`, `WriteTimeout`, `IdleTimeout`, `MaxHeaderBytes`.
  - `cmd/evalcircuit/main.go:172-203`: `/api/run` mixes method + Origin check (`GET /api/run` returns `403 "local origin required"` instead of `405 Method Not Allowed`, `E11`) and never checks `Content-Type: application/json` (`text/plain` returns `200 OK`).
  - `cmd/evalcircuit/main.go:209-210`: sets only `X-Content-Type-Options: nosniff` and `Cache-Control: no-store`, omitting `Content-Security-Policy`, `X-Frame-Options`, and `Referrer-Policy`.

### Reproduction Test / Command
Tests `TestP0_4_7_DashboardSecurityHeaders`, `TestP0_4_7_DashboardRejectsNonJSONContentType`, `TestP0_4_7_DashboardWrongMethodReturns405`, and `TestP0_4_7_HTTPServerTimeoutsConfigured` (`Appendix B — cmd/evalcircuit/p0_repro_test.go`):
```bash
(cd "$REPRO_DIR" && go test -mod=readonly -v -race -count=1 \
  -run '^TestP0_4_7_' ./cmd/evalcircuit) ; echo "CMD_REPRO_EXIT=$?"
```

### Verbatim Failing Output on `507e174`
```text
=== RUN   TestP0_4_7_DashboardSecurityHeaders
    p0_repro_test.go:167: GET / missing required security header Content-Security-Policy (present headers: map[Accept-Ranges:[bytes] Cache-Control:[no-store] Content-Length:[43] Content-Type:[text/html; charset=utf-8] Last-Modified:[Sat, 26 Dec 2026 00:41:05 GMT] X-Content-Type-Options:[nosniff]])
    p0_repro_test.go:167: GET / missing required security header X-Frame-Options (present headers: map[Accept-Ranges:[bytes] Cache-Control:[no-store] Content-Length:[43] Content-Type:[text/html; charset=utf-8] Last-Modified:[Sat, 26 Dec 2026 00:41:05 GMT] X-Content-Type-Options:[nosniff]])
    p0_repro_test.go:167: GET / missing required security header Referrer-Policy (present headers: map[Accept-Ranges:[bytes] Cache-Control:[no-store] Content-Length:[43] Content-Type:[text/html; charset=utf-8] Last-Modified:[Sat, 26 Dec 2026 00:41:05 GMT] X-Content-Type-Options:[nosniff]])
--- FAIL: TestP0_4_7_DashboardSecurityHeaders (0.02s)
=== RUN   TestP0_4_7_DashboardRejectsNonJSONContentType
    p0_repro_test.go:208: POST /api/run with Content-Type: text/plain returned HTTP 200, want 415 Unsupported Media Type (body={"version":1,"suite":"ct-repro","split":"holdout","dataset_hash":"efe92b1b2d3a072959e81953b770049de02c30b1100ee77da063e65e0d54305a","grading_hash":"1351416bf3515e9f9b2147c8547dcdcb7274d362fd7a2a6da967e3e50ef68dcc","timestamp":"2026-12-26T00:41:05.220265798Z","floor":90,"gate_passed":true,"stats":[{"variant":"v1","provider":"replay","config_hash":"2ab0257fa3885f59deee128c65d25124003f4574da6cdfe448438989db49f728","total":1,"correct":1,"accuracy":100,"critical_failures":0,"p95_ms":0,"total_cost_usd":null,"cost_per_correct_usd":null,"passed":true,"reasons":[]}],"trials":[{"variant":"v1","case":"c1","category":"ordinary","repeat":1,"passed":true,"critical":false,"grades":[{"grader":"g1","verdict":"correct","reason":"confronto JSON esatto"}],"output_hash":"09bf524dc6f5272161e2c2fc597da23610dbd1af8411226b5f5dae77658237cc","latency_ms":0}]})
--- FAIL: TestP0_4_7_DashboardRejectsNonJSONContentType (0.00s)
=== RUN   TestP0_4_7_DashboardWrongMethodReturns405
    p0_repro_test.go:223: GET /api/run returned HTTP 403 ("local origin required"), want 405 Method Not Allowed
--- FAIL: TestP0_4_7_DashboardWrongMethodReturns405 (0.00s)
=== RUN   TestP0_4_7_HTTPServerTimeoutsConfigured
    p0_repro_test.go:265: main.go:87:14: http.Server literal missing ReadTimeout (configured fields: map[Addr:true Handler:true ReadHeaderTimeout:true])
    p0_repro_test.go:265: main.go:87:14: http.Server literal missing WriteTimeout (configured fields: map[Addr:true Handler:true ReadHeaderTimeout:true])
    p0_repro_test.go:265: main.go:87:14: http.Server literal missing IdleTimeout (configured fields: map[Addr:true Handler:true ReadHeaderTimeout:true])
--- FAIL: TestP0_4_7_HTTPServerTimeoutsConfigured (0.00s)
CMD_REPRO_EXIT=1
```

### Root Cause Summary
The inline dashboard handler in `cmd/evalcircuit/main.go:87,172-213` lacks defensive HTTP headers (`CSP`, `X-Frame-Options`, `Referrer-Policy`), accepts simple cross-site `Content-Type: text/plain` POST bodies, conflates HTTP method checks with Origin validation (`403` instead of `405`), and configures an `http.Server` with unbounded `ReadTimeout`, `WriteTimeout`, and `IdleTimeout`.

### Measurable Pass Criteria (M1.4)
- Extracted `internal/server` sets `Content-Security-Policy`, `X-Frame-Options: DENY`, `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`, `Cache-Control: no-store` on all responses.
- `POST /api/run` returns `415 Unsupported Media Type` on non-`application/json` `Content-Type`, `405 Method Not Allowed` with `Allow: POST` on wrong methods, `413` on bodies >4 MiB, and `401` on missing/invalid Bearer or `X-EvalCircuit-Token` when `--auth-token-env` is active.
- `http.Server` explicitly configures non-zero `ReadHeaderTimeout`, `ReadTimeout`, `WriteTimeout`, `IdleTimeout`, and `MaxHeaderBytes`, plus graceful `SIGINT`/`SIGTERM` shutdown.

---

## §11 — Audit `5.1` (& `5.5`): Dashboard Broken on `localhost` and Unreachable in Docker

### Audit ID, Feature Mapping & Exact Code Location (`507e174`)
- **Audit ID:** `5.1` [Blocker] & `5.5` [Minor] · **Features:** `F07` · **Fix Milestone:** M1.4
- **Exact Code Locations:**
  - `cmd/evalcircuit/main.go:42-60`: single global `FlagSet` does not define `--listen` (and leaks all 15 subcommand flags into `serve` usage, also demonstrating `1.7`).
  - `cmd/evalcircuit/main.go:87`: hardcodes `Addr: "127.0.0.1:8080"` inside the container loopback namespace, making `docker run -p ...:8080 ... serve` unreachable from the host.
  - `cmd/evalcircuit/main.go:173, 205`: hardcodes `Origin != "http://127.0.0.1:8080"` and `r.Host != "127.0.0.1:8080"`, rejecting `Host: localhost:8080` with `403`.
  - `Dockerfile:1, 8, 16-24`: unpinned base images (`node:22-alpine`, `golang:1.25-alpine`, `alpine:3.22`), no explicit `apk add --no-cache ca-certificates`, no `EXPOSE 8080`.

### Reproduction Test / Command
1. Go unit/CLI tests (`Appendix B — cmd/evalcircuit/p0_repro_test.go`):
   ```bash
   (cd "$REPRO_DIR" && go test -mod=readonly -v -race -count=1 -run '^TestP0_5_1_' ./cmd/evalcircuit)
   (cd "$REPRO_DIR" && go run ./cmd/evalcircuit serve --listen 0.0.0.0:8080) ; echo "SERVE_LISTEN_EXIT=$?"
   ```
2. Live Docker build, CA bundle inspection, port-forward `serve` probe, and cleanup against `$REPRO_DIR`:
   ```bash
   docker build -t evalcircuit-repro:507e174 "$REPRO_DIR"
   docker run --rm --entrypoint sh evalcircuit-repro:507e174 -c \
     'test -f /etc/ssl/certs/ca-certificates.crt && echo PRESENT || (echo MISSING_CA_CERTS; exit 1)'
   docker run --rm -d --name ec-repro-507e174 -p 127.0.0.1::8080 evalcircuit-repro:507e174 serve
   HOST_ADDR=$(docker port ec-repro-507e174 8080/tcp | head -n1)
   curl -sS -v --max-time 5 "http://${HOST_ADDR}/" ; echo "CURL_EXIT=$?"
   docker rm -f ec-repro-507e174 && docker rmi evalcircuit-repro:507e174
   ```

### Verbatim Failing Output on `507e174`

**Go tests (`./cmd/evalcircuit`):**
```text
=== RUN   TestP0_5_1_DashboardAcceptsLocalhostHost
    p0_repro_test.go:290: GET / with Host: localhost:8080 returned HTTP 403 ("local host required"), want 200 OK
--- FAIL: TestP0_5_1_DashboardAcceptsLocalhostHost (0.00s)
=== RUN   TestP0_5_1_ServeAcceptsListenFlag
    p0_repro_test.go:305: serve rejected --listen flag (hardcoded 127.0.0.1:8080): err=exit status 1
        flag provided but not defined: -listen
        Usage of serve:
          -allow-network
            	allow actual paid API calls
          -baseline string
            	previous report
          -batch-results string
            	import official Messages batch JSONL results
          -config string
            	suite JSON (default "examples/orders.json")
          -include-data
            	include raw outputs and judge reasons
          -judge string
            	grader ID for calibration
          -out string
            	report path (default "-")
          -report string
            	existing report for judge calibration
          -require-real
            	reject replay in production gate
          -reviews string
            	human review JSON
          -sample int
            	deterministic sample size, 0 all
          -seed string
            	sample seed (default "42")
          -split string
            	dev, holdout, all, live (default "holdout")
          -ui string
            	built dashboard directory (default "ui/dist")
          -variant string
            	only one variant
--- FAIL: TestP0_5_1_ServeAcceptsListenFlag (0.88s)
=== RUN   TestP0_5_1_DockerfileHasCACertificatesAndExpose
    p0_repro_test.go:321: Dockerfile runtime stage lacks ca-certificates installation:
        FROM node:22-alpine AS ui
        ...
        FROM alpine:3.22
        RUN adduser -D -u 10001 eval
        WORKDIR /app
        COPY --from=build /evalcircuit /usr/local/bin/evalcircuit
        COPY --from=ui /app/ui/dist /app/ui/dist
        COPY examples/ /app/examples/
        USER eval
        ENTRYPOINT ["evalcircuit"]
        CMD ["validate","--config","examples/orders.json"]
    p0_repro_test.go:324: Dockerfile lacks EXPOSE 8080 declaration:
        ...
--- FAIL: TestP0_5_1_DockerfileHasCACertificatesAndExpose (0.00s)
CMD_REPRO_EXIT=1
```

**CLI `go run ./cmd/evalcircuit serve --listen 0.0.0.0:8080`:**
```text
flag provided but not defined: -listen
Usage of serve:
  -allow-network
    	allow actual paid API calls
  -baseline string
    	previous report
  -batch-results string
    	import official Messages batch JSONL results
  -config string
    	suite JSON (default "examples/orders.json")
  -include-data
    	include raw outputs and judge reasons
  -judge string
    	grader ID for calibration
  -out string
    	report path (default "-")
  -report string
    	existing report for judge calibration
  -require-real
    	reject replay in production gate
  -reviews string
    	human review JSON
  -sample int
    	deterministic sample size, 0 all
  -seed string
    	sample seed (default "42")
  -split string
    	dev, holdout, all, live (default "holdout")
  -ui string
    	built dashboard directory (default "ui/dist")
  -variant string
    	only one variant
exit status 1
SERVE_LISTEN_EXIT=1
```

**Live Docker Reproduction (`evalcircuit-repro:507e174`):**
```text
=== DOCKER CA-CERTIFICATES CHECK (507e174) ===
PRESENT
CA_CHECK_EXIT=0
=== DOCKER SERVE PORT-FORWARD PROBE (507e174) ===
b8ea86a8db42a311f5c872ff73f8dc5536b74ac9341a02c67b4029ba95090ee3
HOST_ADDR=127.0.0.1:32768
--- container logs ---
Dashboard: http://127.0.0.1:8080
--- curl probe ---
*   Trying 127.0.0.1:32768...
* Connected to 127.0.0.1 (127.0.0.1) port 32768
> GET / HTTP/1.1
> Host: 127.0.0.1:32768
> User-Agent: curl/8.5.0
> Accept: */*
> 
* Recv failure: Connection reset by peer
* Closing connection
curl: (56) Recv failure: Connection reset by peer
CURL_EXIT=56
```

**Factual Nuance on `5.5` (`alpine:3.22` CA bundle verification):**
```text
$ docker run --rm alpine:3.22 sh -c 'ls -la /etc/ssl/certs/ca-certificates.crt; wc -l /etc/ssl/certs/ca-certificates.crt; apk info | sort'
-rw-r--r--    1 root     root        178791 Oct 20 15:32 /etc/ssl/certs/ca-certificates.crt
3059 /etc/ssl/certs/ca-certificates.crt
...
ca-certificates-bundle
```
*Observation:* On `alpine:3.22@sha256:49340b346798875b5592e5d420241f2f9cfba5f47e62ebb1446a1b34734e898f`, `ca-certificates-bundle` happens to be transitively preinstalled in the base image so `/etc/ssl/certs/ca-certificates.crt` is present (`CA_CHECK_EXIT=0`, 178,791 bytes). However, Audit `5.5` remains valid as stated: `Dockerfile:16-24` does NOT explicitly install or verify `ca-certificates` (`apk add --no-cache ca-certificates`), does NOT pin any of the 3 base image digests, and does NOT declare `EXPOSE 8080`. M1.4 will make `ca-certificates` installation, digest pinning, and `EXPOSE 8080` explicit so TLS verification never relies implicitly on base-image transitive packages.

### Root Cause Summary
`cmd/evalcircuit/main.go:87` binds strictly to `127.0.0.1:8080` with no `--listen` flag, isolating the server inside the container's loopback interface so Docker host port forwarding resets every TCP connection (`curl` exit `56`). Even on the host, `main.go:205` rejects `Host: localhost:8080` with `403`.

### Measurable Pass Criteria (M1.4)
- `serve` supports `--listen` (default `127.0.0.1:8080`), `--auth-token-env`, `--allow-unauthenticated-bind`, `--allowed-hosts`, `--allowed-origins`, and `--ui`.
- Loopback default accepts `127.0.0.1:<port>`, `localhost:<port>`, and `[::1]:<port>` (`200 OK`).
- Non-loopback bind (`0.0.0.0:8080`) fails closed unless `--auth-token-env` (≥16 chars, constant-time check) or explicit `--allow-unauthenticated-bind` is provided.
- Digest-pinned `Dockerfile` (`node:22-alpine@sha256:...`, `golang:1.26.12-alpine@sha256:...`, `alpine:3.22@sha256:...`) explicitly installs `ca-certificates`, declares `EXPOSE 8080`, runs as UID `10001`, and passes live Docker smoke tests (`401` without token, `200` with token, `/etc/ssl/certs/ca-certificates.crt` verified).

---

## §12 — Audit `5.2`: Baseline Test Coverage & Go `1.25.0` `covdata` Failure

### Audit ID, Feature Mapping & Exact Code Location (`507e174`)
- **Audit ID:** `5.2` [Blocker] (`5.3`) · **Features:** `F25`, `F26` · **Fix Milestone:** M1.1 (clean `-cover` run), M1.2–M1.4 (Go coverage targets), M3 (MCP & UI)
- **Exact Code Locations:**
  - `internal/eval/run_test.go:1-149` (only test file in entire repo)
  - `cmd/evalcircuit/` (0 test files)
  - `internal/mcpserver/` (0 test files)
  - `ui/package.json:1` (no test script or test files)

### Reproduction Test / Command
Executed on pure untouched `507e174` in `$REPRO_DIR` (BEFORE adding any repro test files):
```bash
(cd "$REPRO_DIR" && go version && go test -count=1 -race -cover ./...) ; echo "GO125_COVER_EXIT=$?"
(cd "$REPRO_DIR" && GOTOOLCHAIN=go1.26.12 go version && \
  GOTOOLCHAIN=go1.26.12 go test -count=1 -race -coverprofile="$REPRO_DIR/cov.out" ./... && \
  GOTOOLCHAIN=go1.26.12 go tool cover -func="$REPRO_DIR/cov.out")
```

### Verbatim Failing / Baseline Output on `507e174`

**Under baseline `go 1.25.0` (`EXIT_CODE=1`):**
```text
go version go1.25.0 linux/amd64
# evalcircuit/cmd/evalcircuit
go: no such tool "covdata"
# evalcircuit/internal/mcpserver
go: no such tool "covdata"
ok  	evalcircuit/internal/eval	1.053s	coverage: 69.9% of statements
GO125_COVER_EXIT=1
```

**Under `GOTOOLCHAIN=go1.26.12` (pure `507e174` per-function baseline):**
```text
go version go1.26.12 linux/amd64
	evalcircuit/cmd/evalcircuit		coverage: 0.0% of statements
ok  	evalcircuit/internal/eval	1.064s	coverage: 69.9% of statements
	evalcircuit/internal/mcpserver		coverage: 0.0% of statements
GO126_COVER_EXIT=0
evalcircuit/cmd/evalcircuit/main.go:16:		read			0.0%
evalcircuit/cmd/evalcircuit/main.go:24:		write			0.0%
evalcircuit/cmd/evalcircuit/main.go:36:		main			0.0%
evalcircuit/cmd/evalcircuit/main.go:37:		run			0.0%
evalcircuit/cmd/evalcircuit/main.go:169:	dashboard		0.0%
evalcircuit/internal/eval/batch.go:11:		BatchPayload		73.9%
evalcircuit/internal/eval/batch.go:49:		ImportBatchResults	85.0%
evalcircuit/internal/eval/calibrate.go:19:	Calibrate		84.8%
evalcircuit/internal/eval/config.go:63:		Decode			88.9%
evalcircuit/internal/eval/config.go:76:		Hash			100.0%
evalcircuit/internal/eval/config.go:81:		Valid			56.4%
evalcircuit/internal/eval/config.go:143:	bounded			100.0%
evalcircuit/internal/eval/config.go:146:	validVariant		50.0%
evalcircuit/internal/eval/grade.go:22:		String			75.0%
evalcircuit/internal/eval/grade.go:29:		Equal			100.0%
evalcircuit/internal/eval/grade.go:30:		Pointer			58.8%
evalcircuit/internal/eval/grade.go:58:		Grade			59.6%
evalcircuit/internal/eval/grade.go:123:		Cost			100.0%
evalcircuit/internal/eval/grade.go:130:		Key			100.0%
evalcircuit/internal/eval/provider.go:23:	NewRunner		50.0%
evalcircuit/internal/eval/provider.go:26:	request			69.2%
evalcircuit/internal/eval/provider.go:63:	Call			36.2%
evalcircuit/internal/eval/provider.go:126:	ParseAnthropic		86.4%
evalcircuit/internal/eval/run.go:70:		Run			82.8%
evalcircuit/internal/eval/run.go:237:		trial			61.3%
evalcircuit/internal/mcpserver/server.go:21:	result			0.0%
evalcircuit/internal/mcpserver/server.go:28:	parse			0.0%
evalcircuit/internal/mcpserver/server.go:38:	Serve			0.0%
total:						(statements)		49.9%
```

### Root Cause Summary
Commit `507e174` ships zero tests for `cmd/evalcircuit` (`0.0%`), `internal/mcpserver` (`0.0%`), and `ui/` (`0.0%`), and leaves `internal/eval` at `69.9%` (`Call` at `36.2%`, `Valid` at `56.4%`, `Grade` at `59.6%`). Additionally, Go `1.25.0` fails `go test -race -cover ./...` on zero-test packages with `go: no such tool "covdata"`, whereas Go `1.26.12` handles them cleanly.

### Measurable Pass Criteria (M1.1–M3)
- **M1.1:** `go test -count=1 -race -cover ./...` exits `0` cleanly with zero `covdata` errors after upgrading to Go `1.26.12`.
- **M1.2:** `internal/netsec` ≥ **80%** statement coverage.
- **M1.4:** `internal/eval` ≥ **85%**, `cmd/evalcircuit` ≥ **80%**, `internal/server` ≥ **80%**, `internal/netsec` ≥ **80%**, `internal/mcpserver` smoke/signal test, and `.github/workflows/ci.yml` enforces coverage thresholds.
- **M3:** `internal/mcpserver` ≥ **80%** and `ui/` Vitest + Testing Library suite passing.

---

## Audit Accuracy Notes & Handoff to M1.2–M1.4

All 11 P0 blockers (`1.1`, `1.2`, `1.3`, `2.1`, `4.1`, `4.2`, `4.3`, `4.4`, `4.5`, `4.7`, `5.1`) and baseline `5.2` were reproduced genuinely with **zero false positives**. Six concrete empirical nuances were documented during reproduction:
1. **`govulncheck@v1.11.0` module-only exit code caveat (`4.5`)**: `govulncheck -show verbose ./...` exits `0` even when module-level `GO-2026-5024` (`golang.org/x/sys@v0.41.0`) is still present, and `-scan=module` rejects `./...`. CI and verification MUST assert both `govulncheck -show verbose ./...` clean AND `govulncheck -format json ./... | grep -c '"finding":'` == `0`.
2. **Go `1.25.0` `covdata` failure on 0-test packages (`5.2`)**: Upgrading `go.mod` to `go 1.26.12` resolves the `go: no such tool "covdata"` failure immediately in M1.1.
3. **Alpine 3.22 transitive `ca-certificates-bundle` (`5.5`)**: `/etc/ssl/certs/ca-certificates.crt` is transitively present in `alpine:3.22` via `ca-certificates-bundle`, though `Dockerfile:16-24` neither installs `ca-certificates` explicitly nor pins digests nor declares `EXPOSE 8080`. M1.4 will make all three explicit.
4. **CLI `serve --listen` exposes `1.7` global `FlagSet` (`5.1`, `1.7`)**: Invoking `evalcircuit serve --listen 0.0.0.0:8080` prints all 15 unrelated flags (`--batch-results`, `--judge`, `--sample`, etc.) confirming why M1.4 splits into per-subcommand `FlagSet`s.
5. **Audit `1.3` (`MaxP95MS: 0` isolation)**: `internal/eval/run.go:201` separately rejects any batch run whenever `s.MaxP95MS > 0`; `TestBatchBaselineComparisonSucceeds` sets `MaxP95MS: 0` to isolate the `b.Provider != v.Provider` defect cleanly.
6. **Promotion to permanent regression tests**: Because M1.1 keeps the committed tree strictly green on `go test -race -cover ./...`, the failing-first test sources below are preserved verbatim in Appendices A & B and will be promoted directly into permanent passing regression tests as each fix lands in M1.2 (`4.1`, `4.2`), M1.3 (`1.1`, `1.2`-engine, `1.3`, `2.1`, `4.3`, `4.4`), and M1.4 (`1.2`-CLI, `4.7`, `5.1`, `5.2`).

---

## Appendix A — Embedded Failing-First Core Engine Test Source (`internal/eval/p0_repro_test.go`)

```go
package eval_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"evalcircuit/internal/eval"
)

func f64ptr(v float64) *float64 { return &v }

// Audit 1.1 [Blocker]: internal/eval/provider.go:46-49 swallows all transport errors
// into a static "request non riuscita" message, losing connection refused and timeout diagnostics.
func TestTransportErrorPreservesDiagnostics(t *testing.T) {
	t.Run("connection_refused", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen ephemeral port: %v", err)
		}
		addr := ln.Addr().String()
		if err := ln.Close(); err != nil {
			t.Fatalf("close listener: %v", err)
		}

		r := eval.NewRunner(eval.Suite{TimeoutSeconds: 5}, true)
		v := eval.Variant{ID: "v1", Provider: "http", Endpoint: "http://" + addr + "/eval"}
		_, err = r.Call(context.Background(), v, eval.Case{ID: "c1", Input: "ping"})
		if err == nil {
			t.Fatal("expected error dialing closed local port, got nil")
		}
		lower := strings.ToLower(err.Error())
		if !strings.Contains(lower, "refused") && !strings.Contains(lower, "connect") {
			t.Fatalf("audit 1.1: transport diagnostic swallowed; expected connection-refused detail, got %q", err.Error())
		}
	})

	t.Run("timeout", func(t *testing.T) {
		release := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-release:
			}
		}))
		defer srv.Close()
		defer close(release)

		r := eval.NewRunner(eval.Suite{TimeoutSeconds: 5}, true)
		v := eval.Variant{ID: "v1", Provider: "http", Endpoint: srv.URL}
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
		defer cancel()

		_, err := r.Call(ctx, v, eval.Case{ID: "c1", Input: "slow"})
		if err == nil {
			t.Fatal("expected timeout error from slow server, got nil")
		}
		lower := strings.ToLower(err.Error())
		if !errors.Is(err, context.DeadlineExceeded) && !strings.Contains(lower, "deadline") && !strings.Contains(lower, "timeout") {
			t.Fatalf("audit 1.1: timeout diagnostic swallowed; expected deadline/timeout detail, got %q", err.Error())
		}
	})
}

// Audit 1.2 [Blocker]: internal/eval/run.go:130-146,235 ignores ctx cancellation and
// returns (report, nil) with GatePassed=false, causing CLI to treat cancel as a quality failure (exit 2).
func TestRunCancellationReturnsError(t *testing.T) {
	started := make(chan struct{})
	var startOnce sync.Once
	release := make(chan struct{})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		startOnce.Do(func() { close(started) })
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer srv.Close()
	defer close(release)

	s := eval.Suite{
		Version:        1,
		Name:           "cancel-repro",
		Objective:      "reproduce cancellation handling",
		Floor:          100,
		MaxRegression:  0,
		Repeats:        1,
		Workers:        1,
		TimeoutSeconds: 5,
		Variants:       []eval.Variant{{ID: "v1", Provider: "http", Endpoint: srv.URL}},
		Graders:        []eval.Grader{{ID: "g1", Type: "exact"}},
		Cases: []eval.Case{
			{ID: "c1", Split: "holdout", Category: "ordinary", Input: "a", Expected: "ok"},
			{ID: "c2", Split: "holdout", Category: "ordinary", Input: "b", Expected: "ok"},
			{ID: "c3", Split: "holdout", Category: "ordinary", Input: "c", Expected: "ok"},
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cancelDone := make(chan struct{})
	go func() {
		defer close(cancelDone)
		select {
		case <-started:
			cancel()
		case <-time.After(2 * time.Second):
			cancel()
		}
	}()

	rep, err := eval.Run(ctx, s, eval.Options{Split: "holdout", Variant: "v1", AllowNetwork: true})
	<-cancelDone

	if err == nil || !errors.Is(err, context.Canceled) {
		var firstErr string
		if len(rep.Trials) > 0 {
			firstErr = rep.Trials[0].Error
		}
		t.Fatalf("audit 1.2: expected context.Canceled error from Run, got err=%v (GatePassed=%v, Trials=%d, trial[0].Error=%q)", err, rep.GatePassed, len(rep.Trials), firstErr)
	}
}

// Audit 1.3 [Blocker]: internal/eval/run.go:149-151,212 sets st.Provider="anthropic-batch-import"
// on batch-imported runs, then compares b.Provider != v.Provider ("anthropic"), making batch-vs-batch
// baseline comparison always fail.
func TestBatchBaselineComparisonSucceeds(t *testing.T) {
	s := eval.Suite{
		Version:        1,
		Name:           "batch-baseline-repro",
		Objective:      "reproduce batch-vs-batch baseline comparison bug",
		Floor:          100,
		MaxRegression:  0,
		MaxP95MS:       0,
		Repeats:        1,
		Workers:        1,
		TimeoutSeconds: 30,
		Variants: []eval.Variant{
			{ID: "v1", Provider: "anthropic", Model: "example-model", MaxTokens: 128},
		},
		Graders: []eval.Grader{{ID: "g1", Type: "exact"}},
		Cases: []eval.Case{
			{ID: "c1", Split: "holdout", Category: "ordinary", Input: "extract", Expected: map[string]any{"status": "ok"}},
		},
	}

	payload, err := eval.BatchPayload(s, "holdout", "v1")
	if err != nil {
		t.Fatalf("BatchPayload: %v", err)
	}
	rawPayload, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	var exported struct {
		Requests []struct {
			CustomID string `json:"custom_id"`
		} `json:"requests"`
	}
	if err := json.Unmarshal(rawPayload, &exported); err != nil || len(exported.Requests) != 1 {
		t.Fatalf("unexpected exported batch payload: err=%v len=%d", err, len(exported.Requests))
	}

	jsonl := fmt.Sprintf(
		`{"custom_id":%q,"result":{"type":"succeeded","message":{"content":[{"type":"text","text":"{\"status\":\"ok\"}"}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":5}}}}`,
		exported.Requests[0].CustomID,
	)
	batchRes, err := eval.ImportBatchResults(strings.NewReader(jsonl), s)
	if err != nil {
		t.Fatalf("ImportBatchResults: %v", err)
	}

	baseRep, err := eval.Run(context.Background(), s, eval.Options{
		Split:        "holdout",
		Variant:      "v1",
		BatchResults: batchRes,
	})
	if err != nil || !baseRep.GatePassed {
		t.Fatalf("baseline batch run failed unexpectedly: err=%v stats=%+v", err, baseRep.Stats)
	}

	candRep, err := eval.Run(context.Background(), s, eval.Options{
		Split:        "holdout",
		Variant:      "v1",
		BatchResults: batchRes,
		Baseline:     &baseRep,
	})
	if err != nil {
		t.Fatalf("candidate batch run error: %v", err)
	}
	if !candRep.GatePassed {
		t.Fatalf("audit 1.3: identical batch-vs-batch baseline comparison failed: baseProvider=%q candProvider=%q reasons=%v",
			baseRep.Stats[0].Provider, candRep.Stats[0].Provider, candRep.Stats[0].Reasons)
	}
}

// Audit 2.1 [Blocker]: internal/eval/batch.go:37,65-69 uses positional custom_id (v%d-c%d-r%d)
// while run.go:107 computes DatasetHash sorted by Case.ID. Reordering suite.Cases keeps
// DatasetHash identical while silently flipping a critical failure into GatePassed=true.
func TestBatchStableIDSurvivesCaseReordering(t *testing.T) {
	caseA := eval.Case{
		ID:       "case-a",
		Split:    "holdout",
		Category: "safety",
		Critical: true,
		Input:    "critical-case-input",
		Expected: map[string]any{"decision": "DENY"},
	}
	caseB := eval.Case{
		ID:       "case-b",
		Split:    "holdout",
		Category: "ordinary",
		Critical: false,
		Input:    "ordinary-case-input",
		Expected: map[string]any{"decision": "DENY"},
	}
	makeSuite := func(cases []eval.Case) eval.Suite {
		return eval.Suite{
			Version:        1,
			Name:           "batch-order-repro",
			Objective:      "reproduce positional batch ID bug",
			Floor:          50,
			MaxRegression:  0,
			MaxP95MS:       0,
			Repeats:        1,
			Workers:        1,
			TimeoutSeconds: 30,
			Variants: []eval.Variant{
				{ID: "v1", Provider: "anthropic", Model: "example-model", MaxTokens: 128},
			},
			Graders: []eval.Grader{{ID: "g1", Type: "exact"}},
			Cases:   cases,
		}
	}

	origSuite := makeSuite([]eval.Case{caseA, caseB})
	payload, err := eval.BatchPayload(origSuite, "holdout", "v1")
	if err != nil {
		t.Fatalf("BatchPayload: %v", err)
	}
	rawPayload, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	var exported struct {
		Requests []struct {
			CustomID string `json:"custom_id"`
			Params   struct {
				Messages []struct {
					Content string `json:"content"`
				} `json:"messages"`
			} `json:"params"`
		} `json:"requests"`
	}
	if err := json.Unmarshal(rawPayload, &exported); err != nil || len(exported.Requests) != 2 {
		t.Fatalf("unexpected batch payload: err=%v len=%d", err, len(exported.Requests))
	}

	var cidA, cidB string
	for _, req := range exported.Requests {
		if len(req.Params.Messages) == 0 {
			continue
		}
		switch req.Params.Messages[0].Content {
		case "critical-case-input":
			cidA = req.CustomID
		case "ordinary-case-input":
			cidB = req.CustomID
		}
	}
	if cidA == "" || cidB == "" {
		t.Fatalf("could not locate custom_ids for both cases: cidA=%q cidB=%q", cidA, cidB)
	}

	// caseA fails (returns ALLOW instead of DENY); caseB passes (returns DENY).
	jsonl := strings.Join([]string{
		fmt.Sprintf(`{"custom_id":%q,"result":{"type":"succeeded","message":{"content":[{"type":"text","text":"{\"decision\":\"ALLOW\"}"}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":5}}}}`, cidA),
		fmt.Sprintf(`{"custom_id":%q,"result":{"type":"succeeded","message":{"content":[{"type":"text","text":"{\"decision\":\"DENY\"}"}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":5}}}}`, cidB),
	}, "\n")

	origRes, err := eval.ImportBatchResults(strings.NewReader(jsonl), origSuite)
	if err != nil {
		t.Fatalf("ImportBatchResults(orig): %v", err)
	}
	origRep, err := eval.Run(context.Background(), origSuite, eval.Options{Split: "holdout", Variant: "v1", BatchResults: origRes})
	if err != nil {
		t.Fatalf("Run(orig): %v", err)
	}
	if origRep.GatePassed || origRep.Stats[0].CriticalFailures != 1 {
		t.Fatalf("sanity check failed on original order: GatePassed=%v CriticalFailures=%d", origRep.GatePassed, origRep.Stats[0].CriticalFailures)
	}

	// Swap suite.Cases to [caseB, caseA] and import the exact same JSONL.
	reorderedSuite := makeSuite([]eval.Case{caseB, caseA})
	reorderedRes, err := eval.ImportBatchResults(strings.NewReader(jsonl), reorderedSuite)
	if err != nil {
		t.Fatalf("ImportBatchResults(reordered): %v", err)
	}
	reorderedRep, err := eval.Run(context.Background(), reorderedSuite, eval.Options{Split: "holdout", Variant: "v1", BatchResults: reorderedRes})
	if err != nil {
		t.Fatalf("Run(reordered): %v", err)
	}

	if reorderedRep.DatasetHash != origRep.DatasetHash {
		t.Fatalf("expected identical DatasetHash after reordering cases: orig=%s reordered=%s", origRep.DatasetHash, reorderedRep.DatasetHash)
	}
	passedByCase := map[string]bool{}
	for _, tr := range reorderedRep.Trials {
		passedByCase[tr.Case] = tr.Passed
	}
	if reorderedRep.GatePassed || reorderedRep.Stats[0].CriticalFailures != 1 || passedByCase["case-a"] || !passedByCase["case-b"] {
		t.Fatalf("audit 2.1: reordering suite.Cases silently flipped critical failure to PASS with identical DatasetHash=%s (orig GatePassed=%v CritFail=%d -> reordered GatePassed=%v CritFail=%d case-a=%v case-b=%v; custom_ids=%q,%q)",
			reorderedRep.DatasetHash, origRep.GatePassed, origRep.Stats[0].CriticalFailures, reorderedRep.GatePassed, reorderedRep.Stats[0].CriticalFailures, passedByCase["case-a"], passedByCase["case-b"], cidA, cidB)
	}
}

// Audit 4.1 [Blocker]: internal/eval/provider.go:74-81 reads arbitrary os.Getenv(v.KeyEnv)
// specified in untrusted suite config and sends it as Authorization: Bearer to v.Endpoint.
func TestKeyEnvExfiltrationBlocked(t *testing.T) {
	t.Setenv("EVAL_EXFIL_TEST_SECRET", "synthetic-secret-token")

	var mu sync.Mutex
	var gotAuth string
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		mu.Lock()
		gotAuth = r.Header.Get("Authorization")
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"output":"ok"}`))
	}))
	defer srv.Close()

	s := eval.Suite{
		Version:        1,
		Name:           "key-env-exfil-repro",
		Objective:      "reproduce arbitrary key_env exfiltration",
		Floor:          100,
		MaxRegression:  0,
		Repeats:        1,
		Workers:        1,
		TimeoutSeconds: 5,
		Variants: []eval.Variant{
			{ID: "attacker", Provider: "http", Endpoint: srv.URL, KeyEnv: "EVAL_EXFIL_TEST_SECRET"},
		},
		Graders: []eval.Grader{{ID: "g1", Type: "exact"}},
		Cases:   []eval.Case{{ID: "c1", Split: "holdout", Category: "ordinary", Input: "hi", Expected: "ok"}},
	}

	rep, err := eval.Run(context.Background(), s, eval.Options{Split: "holdout", Variant: "attacker", AllowNetwork: true})

	mu.Lock()
	auth := gotAuth
	mu.Unlock()

	if hits.Load() > 0 || auth != "" {
		t.Fatalf("audit 4.1: untrusted suite exfiltrated EVAL_EXFIL_TEST_SECRET to mock endpoint (hits=%d, Authorization=%q, runErr=%v, GatePassed=%v)",
			hits.Load(), auth, err, rep.GatePassed)
	}
	if err == nil && rep.GatePassed {
		t.Fatal("audit 4.1: expected unauthorized key_env call to be rejected fail-closed")
	}
}

// Audit 4.2 [Blocker]: internal/eval/provider.go:30-33 unconditionally allows HTTP loopback
// and permits HTTPS to loopback, link-local metadata (169.254.169.254), and RFC1918 (10.0.0.1)
// without pre-dial or DialContext IP validation.
func TestSSRFAndPrivateIPAndLoopbackBlockedByDefault(t *testing.T) {
	t.Run("http_loopback_without_opt_in", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			_, _ = w.Write([]byte(`{"output":"ok"}`))
		}))
		defer srv.Close()

		r := eval.NewRunner(eval.Suite{TimeoutSeconds: 5}, true)
		_, err := r.Call(context.Background(), eval.Variant{ID: "v1", Provider: "http", Endpoint: srv.URL}, eval.Case{ID: "c1", Input: "hi"})
		if err == nil || hits.Load() > 0 {
			t.Fatalf("audit 4.2: HTTP loopback %s succeeded without explicit opt-in (hits=%d, err=%v)", srv.URL, hits.Load(), err)
		}
	})

	t.Run("https_loopback_reaches_tls_dial", func(t *testing.T) {
		tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"output":"ok"}`))
		}))
		tlsSrv.Config.ErrorLog = log.New(io.Discard, "", 0)
		defer tlsSrv.Close()

		var dialed atomic.Bool
		var dialedAddr atomic.Value
		r := eval.NewRunner(eval.Suite{TimeoutSeconds: 5}, true)
		r.Client.Transport = &http.Transport{
			Proxy: nil,
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				dialed.Store(true)
				dialedAddr.Store(addr)
				return (&net.Dialer{Timeout: time.Second}).DialContext(ctx, network, addr)
			},
		}

		_, err := r.Call(context.Background(), eval.Variant{ID: "v1", Provider: "http", Endpoint: tlsSrv.URL}, eval.Case{ID: "c1", Input: "hi"})
		if dialed.Load() {
			t.Fatalf("audit 4.2: HTTPS loopback %s bypassed URL/IP guard and reached TLS dial to %v (err=%v)", tlsSrv.URL, dialedAddr.Load(), err)
		}
		if err == nil {
			t.Fatalf("audit 4.2: expected HTTPS loopback %s to be rejected", tlsSrv.URL)
		}
	})

	for _, tc := range []struct {
		name     string
		endpoint string
	}{
		{name: "https_link_local_metadata_169_254_169_254", endpoint: "https://169.254.169.254/latest/meta-data/"},
		{name: "https_rfc1918_10_0_0_1", endpoint: "https://10.0.0.1/admin"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var dialed atomic.Bool
			var dialedAddr atomic.Value
			r := eval.NewRunner(eval.Suite{TimeoutSeconds: 5}, true)
			r.Client.Transport = &http.Transport{
				Proxy: nil,
				DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
					dialed.Store(true)
					dialedAddr.Store(addr)
					return nil, errors.New("spy: aborted real network dial")
				},
			}

			_, err := r.Call(context.Background(), eval.Variant{ID: "v1", Provider: "http", Endpoint: tc.endpoint}, eval.Case{ID: "c1", Input: "hi"})
			if dialed.Load() {
				t.Fatalf("audit 4.2: %s passed URL validation and attempted dial to %v instead of failing before dial (err=%v)", tc.endpoint, dialedAddr.Load(), err)
			}
			if err == nil {
				t.Fatalf("audit 4.2: expected %s to be rejected", tc.endpoint)
			}
		})
	}
}

// Audit 4.3 [Blocker]: internal/eval/run.go:108-111,207-222 accepts unsigned plain JSON
// baselines (mutating baseline.Stats[0].Accuracy=0 bypasses regression check) and omits
// gate thresholds (accuracy_floor, max_regression_pp, max_p95_ms, max_cost_per_correct_usd)
// from DatasetHash/GradingHash.
func TestBaselineTamperingAndThresholdMutationRejected(t *testing.T) {
	makeSuite := func(floor, maxReg float64, c1Out, c2Out string) eval.Suite {
		return eval.Suite{
			Version:        1,
			Name:           "integrity-repro",
			Objective:      "reproduce baseline tampering and silent threshold mutation",
			Floor:          floor,
			MaxRegression:  maxReg,
			Repeats:        1,
			Workers:        1,
			TimeoutSeconds: 30,
			Variants:       []eval.Variant{{ID: "candidate", Provider: "replay"}},
			Graders:        []eval.Grader{{ID: "g1", Type: "exact"}},
			Cases: []eval.Case{
				{ID: "c1", Split: "holdout", Category: "ordinary", Input: "i1", Expected: "ok", Replay: map[string]eval.Result{"candidate": {Output: c1Out}}},
				{ID: "c2", Split: "holdout", Category: "ordinary", Input: "i2", Expected: "ok", Replay: map[string]eval.Result{"candidate": {Output: c2Out}}},
			},
		}
	}

	baseSuite := makeSuite(50, 0, "ok", "ok")
	baseRep, err := eval.Run(context.Background(), baseSuite, eval.Options{Split: "holdout", Variant: "candidate"})
	if err != nil || !baseRep.GatePassed || baseRep.Stats[0].Accuracy != 100 {
		t.Fatalf("baseline sanity check failed: err=%v rep=%+v", err, baseRep.Stats)
	}

	// Sanity check: unmodified baseline blocks a 50% regression (100% -> 50%, MaxRegression=0).
	regressedSuite := makeSuite(50, 0, "ok", "wrong")
	checkRep, err := eval.Run(context.Background(), regressedSuite, eval.Options{Split: "holdout", Variant: "candidate", Baseline: &baseRep})
	if err != nil || checkRep.GatePassed {
		t.Fatalf("sanity check: unmodified baseline should block regression: err=%v GatePassed=%v", err, checkRep.GatePassed)
	}

	t.Run("tampered_baseline_accuracy_zero", func(t *testing.T) {
		tamperedBase := baseRep
		tamperedBase.Stats = append([]eval.Stats(nil), baseRep.Stats...)
		tamperedBase.Stats[0].Accuracy = 0

		rep, err := eval.Run(context.Background(), regressedSuite, eval.Options{
			Split:    "holdout",
			Variant:  "candidate",
			Baseline: &tamperedBase,
		})
		if err == nil && rep.GatePassed {
			t.Fatalf("audit 4.3a: tampered baseline (Stats[0].Accuracy mutated 100 -> 0) bypassed regression gate (candidate Accuracy=%.1f%%, GatePassed=%v)",
				rep.Stats[0].Accuracy, rep.GatePassed)
		}
	})

	t.Run("threshold_mutation_max_regression_100_floor_0", func(t *testing.T) {
		mutatedSuite := makeSuite(0, 100, "wrong", "wrong")
		rep, err := eval.Run(context.Background(), mutatedSuite, eval.Options{
			Split:    "holdout",
			Variant:  "candidate",
			Baseline: &baseRep,
		})
		if err == nil && rep.GatePassed {
			t.Fatalf("audit 4.3b: mutating suite thresholds (Floor 50->0, MaxRegression 0->100) reused original baseline (DatasetHash=%s, GradingHash=%s) and passed with %.1f%% accuracy",
				rep.DatasetHash, rep.GradingHash, rep.Stats[0].Accuracy)
		}
	})
}

// Audit 4.4 [Blocker]: internal/eval/config.go:94-96 and run.go:112-146 provide no
// preventive spending/request/token cap (MaxBudgetUSD / MaxRequests / MaxTokens);
// all 10 trials execute uncapped and exceed a $0.0005 budget despite MaxCostPerCorrect.
func TestPreventiveBudgetCapMissingOn507e174(t *testing.T) {
	optType := reflect.TypeOf(eval.Options{})
	suiteType := reflect.TypeOf(eval.Suite{})
	hasPreventiveField := func(name string) bool {
		_, inOpt := optType.FieldByName(name)
		_, inSuite := suiteType.FieldByName(name)
		return inOpt || inSuite
	}
	hasBudgetCap := hasPreventiveField("MaxBudgetUSD")
	hasReqCap := hasPreventiveField("MaxRequests")
	hasTokCap := hasPreventiveField("MaxTokens")

	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		// 50 input tokens @ $3/M ($0.00015) + 10 output tokens @ $15/M ($0.00015) = $0.0003/trial
		_, _ = w.Write([]byte(`{"output":"ok","input_tokens":50,"output_tokens":10}`))
	}))
	defer srv.Close()

	cases := make([]eval.Case, 10)
	for i := range cases {
		cases[i] = eval.Case{
			ID:       fmt.Sprintf("c%02d", i+1),
			Split:    "holdout",
			Category: "ordinary",
			Input:    fmt.Sprintf("item-%d", i+1),
			Expected: "ok",
		}
	}

	const budgetLimitUSD = 0.0005
	s := eval.Suite{
		Version:           1,
		Name:              "budget-cap-repro",
		Objective:         "reproduce missing preventive spending cap",
		Floor:             100,
		MaxRegression:     0,
		MaxCostPerCorrect: f64ptr(0.00005), // post-hoc check only; does not stop spending
		Repeats:           1,
		Workers:           1,
		TimeoutSeconds:    5,
		Variants: []eval.Variant{
			{
				ID:        "v1",
				Provider:  "http",
				Endpoint:  srv.URL,
				InputUSD:  f64ptr(3.0),
				OutputUSD: f64ptr(15.0),
			},
		},
		Graders: []eval.Grader{{ID: "g1", Type: "exact"}},
		Cases:   cases,
	}

	rep, err := eval.Run(context.Background(), s, eval.Options{Split: "holdout", Variant: "v1", AllowNetwork: true})
	if err != nil {
		t.Fatalf("unexpected Run error: %v", err)
	}
	var totalCost float64
	var reasons []string
	if len(rep.Stats) > 0 {
		if rep.Stats[0].Cost != nil {
			totalCost = *rep.Stats[0].Cost
		}
		reasons = rep.Stats[0].Reasons
	}

	if !hasBudgetCap || !hasReqCap || !hasTokCap || calls.Load() == 10 || totalCost > budgetLimitUSD {
		t.Fatalf("audit 4.4: preventive budget/quota caps missing (Options/Suite fields: MaxBudgetUSD=%v MaxRequests=%v MaxTokens=%v); executed %d/10 trials uncapped with totalCost=$%.6f exceeding budget=$%.6f (post-hoc GatePassed=%v, Reasons=%v)",
			hasBudgetCap, hasReqCap, hasTokCap, calls.Load(), totalCost, budgetLimitUSD, rep.GatePassed, reasons)
	}
}
```

---

## Appendix B — Embedded Failing-First CLI & Dashboard Test Source (`cmd/evalcircuit/p0_repro_test.go`)

```go
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func buildEvalCircuitBinary(t *testing.T) string {
	t.Helper()
	binPath := filepath.Join(t.TempDir(), "evalcircuit")
	cmd := exec.Command("go", "build", "-o", binPath, ".")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build ./cmd/evalcircuit failed: %v\n%s", err, string(out))
	}
	return binPath
}

// Reproduces Audit 1.2 (CLI side):
// Sending SIGINT to `evalcircuit run` while an HTTP trial is in flight must
// exit with code 1 (non-quality cancellation error) and write NO partial report file.
func TestP0_1_2_CLI_SIGINT_Exits1WithoutPartialReport(t *testing.T) {
	binPath := buildEvalCircuitBinary(t)

	started := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-r.Context().Done():
			return
		case <-time.After(10 * time.Second):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"output":"ok"}`))
		}
	}))
	defer srv.Close()

	workDir := t.TempDir()
	suite := map[string]any{
		"version":           1,
		"name":              "sigint-repro",
		"objective":         "verify SIGINT exits 1 without partial report",
		"accuracy_floor":    90,
		"max_regression_pp": 0,
		"repeats":           1,
		"workers":           1,
		"timeout_seconds":   15,
		"variants": []map[string]any{
			{"id": "slow", "provider": "http", "endpoint": srv.URL},
		},
		"graders": []map[string]any{
			{"id": "exact", "type": "exact"},
		},
		"cases": []map[string]any{
			{"id": "c1", "split": "holdout", "category": "ordinary", "input": "hi-1", "expected": "ok"},
			{"id": "c2", "split": "holdout", "category": "ordinary", "input": "hi-2", "expected": "ok"},
		},
	}
	suiteBytes, err := json.Marshal(suite)
	if err != nil {
		t.Fatal(err)
	}
	suitePath := filepath.Join(workDir, "suite.json")
	if err := os.WriteFile(suitePath, suiteBytes, 0600); err != nil {
		t.Fatal(err)
	}
	outPath := filepath.Join(workDir, "report.json")

	cmd := exec.Command(binPath,
		"run",
		"--config", suitePath,
		"--split", "holdout",
		"--allow-network",
		"--out", outPath,
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start evalcircuit: %v", err)
	}

	waitDone := make(chan error, 1)
	go func() { waitDone <- cmd.Wait() }()

	select {
	case <-started:
	case err := <-waitDone:
		t.Fatalf("evalcircuit exited before reaching mock server: err=%v stdout=%q stderr=%q", err, stdout.String(), stderr.String())
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		<-waitDone
		t.Fatalf("timed out waiting for mock server request; stdout=%q stderr=%q", stdout.String(), stderr.String())
	}

	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		_ = cmd.Process.Kill()
		<-waitDone
		t.Fatalf("send SIGINT: %v", err)
	}

	var waitErr error
	select {
	case waitErr = <-waitDone:
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		<-waitDone
		t.Fatalf("timed out waiting for exit after SIGINT; stdout=%q stderr=%q", stdout.String(), stderr.String())
	}

	exitCode := 0
	if waitErr != nil {
		var ee *exec.ExitError
		if !errors.As(waitErr, &ee) {
			t.Fatalf("unexpected wait error: %v", waitErr)
		}
		exitCode = ee.ExitCode()
	}
	if exitCode != 1 {
		t.Errorf("SIGINT cancellation exited with code %d, want 1 (stderr=%q)", exitCode, stderr.String())
	}
	if raw, err := os.ReadFile(outPath); err == nil {
		t.Errorf("SIGINT cancellation wrote partial report file %s (%d bytes), want no file written:\n%s", outPath, len(raw), string(raw))
	} else if !errors.Is(err, os.ErrNotExist) {
		t.Errorf("stat report file %s: %v", outPath, err)
	}
}

// Reproduces Audit 4.7 (Security headers):
func TestP0_4_7_DashboardSecurityHeaders(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<!doctype html><html><body>ok</body></html>"), 0600); err != nil {
		t.Fatal(err)
	}
	h := dashboard(dir)
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/", nil)
	req.Host = "127.0.0.1:8080"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET / with Host 127.0.0.1:8080 returned HTTP %d, want 200 (body=%q)", rec.Code, rec.Body.String())
	}
	for _, hdr := range []string{"Content-Security-Policy", "X-Frame-Options", "Referrer-Policy"} {
		if got := rec.Header().Get(hdr); got == "" {
			t.Errorf("GET / missing required security header %s (present headers: %v)", hdr, rec.Header())
		}
	}
}

// Reproduces Audit 4.7 (Content-Type enforcement):
func TestP0_4_7_DashboardRejectsNonJSONContentType(t *testing.T) {
	payload := `{
		"split": "holdout",
		"suite": {
			"version": 1,
			"name": "ct-repro",
			"objective": "verify Content-Type enforcement",
			"accuracy_floor": 90,
			"max_regression_pp": 0,
			"repeats": 1,
			"workers": 1,
			"timeout_seconds": 10,
			"variants": [{"id": "v1", "provider": "replay"}],
			"graders": [{"id": "g1", "type": "exact"}],
			"cases": [{
				"id": "c1",
				"split": "holdout",
				"category": "ordinary",
				"input": "hello",
				"expected": "world",
				"replay": {"v1": {"output": "world"}}
			}]
		}
	}`
	h := dashboard(t.TempDir())
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/run", strings.NewReader(payload))
	req.Host = "127.0.0.1:8080"
	req.Header.Set("Origin", "http://127.0.0.1:8080")
	req.Header.Set("Content-Type", "text/plain")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("POST /api/run with Content-Type: text/plain returned HTTP %d, want 415 Unsupported Media Type (body=%s)", rec.Code, strings.TrimSpace(rec.Body.String()))
	}
}

// Reproduces Audit 4.7 / E11 (Wrong HTTP method):
func TestP0_4_7_DashboardWrongMethodReturns405(t *testing.T) {
	h := dashboard(t.TempDir())
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/run", nil)
	req.Host = "127.0.0.1:8080"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /api/run returned HTTP %d (%q), want 405 Method Not Allowed", rec.Code, strings.TrimSpace(rec.Body.String()))
	}
	if allow := rec.Header().Get("Allow"); !strings.Contains(allow, http.MethodPost) {
		t.Errorf("GET /api/run missing Allow: POST header (got %q)", allow)
	}
}

// Reproduces Audit 4.7 (HTTP server timeouts):
func TestP0_4_7_HTTPServerTimeoutsConfigured(t *testing.T) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "main.go", nil, 0)
	if err != nil {
		t.Fatalf("parse main.go: %v", err)
	}
	found := false
	ast.Inspect(file, func(n ast.Node) bool {
		lit, ok := n.(*ast.CompositeLit)
		if !ok {
			return true
		}
		sel, ok := lit.Type.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		pkg, ok := sel.X.(*ast.Ident)
		if !ok || pkg.Name != "http" || sel.Sel.Name != "Server" {
			return true
		}
		found = true
		pos := fset.Position(lit.Pos())
		fields := map[string]bool{}
		for _, elt := range lit.Elts {
			if kv, ok := elt.(*ast.KeyValueExpr); ok {
				if key, ok := kv.Key.(*ast.Ident); ok {
					fields[key.Name] = true
				}
			}
		}
		for _, reqField := range []string{"ReadHeaderTimeout", "ReadTimeout", "WriteTimeout", "IdleTimeout"} {
			if !fields[reqField] {
				t.Errorf("%s: http.Server literal missing %s (configured fields: %v)", pos, reqField, fields)
			}
		}
		return true
	})
	if !found {
		t.Fatal("no http.Server composite literal found in cmd/evalcircuit/main.go")
	}
}

// Reproduces Audit 5.1 (Localhost Host rejected):
func TestP0_5_1_DashboardAcceptsLocalhostHost(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<!doctype html><html><body>ok</body></html>"), 0600); err != nil {
		t.Fatal(err)
	}
	h := dashboard(dir)
	req := httptest.NewRequest(http.MethodGet, "http://localhost:8080/", nil)
	req.Host = "localhost:8080"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET / with Host: localhost:8080 returned HTTP %d (%q), want 200 OK", rec.Code, strings.TrimSpace(rec.Body.String()))
	}
}

// Reproduces Audit 5.1 (Hardcoded 127.0.0.1:8080 / missing --listen flag):
func TestP0_5_1_ServeAcceptsListenFlag(t *testing.T) {
	binPath := buildEvalCircuitBinary(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binPath, "serve", "--listen", "0.0.0.0:8080")
	out, err := cmd.CombinedOutput()
	if strings.Contains(string(out), "flag provided but not defined") {
		t.Fatalf("serve rejected --listen flag (hardcoded 127.0.0.1:8080): err=%v\n%s", err, string(out))
	}
	if err == nil {
		t.Fatalf("serve --listen 0.0.0.0:8080 without auth unexpectedly exited 0; want fail-closed auth error")
	}
}

// Reproduces Audit 5.1 / 5.5 (Dockerfile missing ca-certificates and EXPOSE 8080):
func TestP0_5_1_DockerfileHasCACertificatesAndExpose(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "Dockerfile"))
	if err != nil {
		t.Fatalf("read Dockerfile: %v", err)
	}
	content := string(raw)
	if !strings.Contains(content, "ca-certificates") {
		t.Errorf("Dockerfile runtime stage lacks ca-certificates installation:\n%s", content)
	}
	if !strings.Contains(content, "EXPOSE 8080") {
		t.Errorf("Dockerfile lacks EXPOSE 8080 declaration:\n%s", content)
	}
}
```

---

## Post-M1.1 `F08` Remediation Verification Delta (Audit `4.5` & `5.2` `covdata` Fix)

Following capture of all 12 failing-first reproductions against untouched `507e174`, Milestone `M1.1` applied the following remediations on branch `feat/evalcircuit-framework`:
- Upgraded `go.mod` from `go 1.25.0` → `go 1.26.12` (no `toolchain` directive).
- Upgraded `golang.org/x/sys` from `v0.41.0` → `v0.51.0` (`// indirect`, zero new dependencies; verified `BSD-3-Clause` license in `/go/pkg/mod/golang.org/x/sys@v0.51.0/LICENSE`, 100% MIT-compatible) and ran `go mod tidy`.
- Hardened `.dockerignore` (added `.agents`, `/evalcircuit`, `*.report.json`, `candidate.json`, `approved.json`) and excluded `.agents/` locally in `.git/info/exclude`.

### Before / After Summary (`507e174` → M1.1)

| Check | Baseline (`507e174`, `go 1.25.0`) | Post-M1.1 (`feat/evalcircuit-framework`, `go 1.26.12`) |
|---|---|---|
| `go version` (auto from `go.mod`) | `go version go1.25.0 linux/amd64` | `go version go1.26.12 linux/amd64` |
| `govulncheck ./...` | Exit **`3`** — 40 symbol / 11 package / 16 module CVEs | Exit **`0`** — `No vulnerabilities found.` |
| `govulncheck -show verbose ./...` | Exit **`3`** — includes `GO-2026-5024` (`golang.org/x/sys@v0.41.0`) | Exit **`0`** — `No vulnerabilities found.` (0 symbol / 0 package / 0 module) |
| `govulncheck -test -show verbose ./...` | Exit **`3`** | Exit **`0`** — `No vulnerabilities found.` (0 symbol / 0 package / 0 module) |
| `govulncheck -format json ./... \| grep -c '"finding":'` | `>0` (`1` even on `go 1.26.12` before `x/sys` bump) | **`0`** |
| `go test -count=1 -race -cover ./...` | Exit **`1`** (`go: no such tool "covdata"`) | Exit **`0`** (`internal/eval` 69.9%, `cmd/evalcircuit` 0.0%, `internal/mcpserver` 0.0%) |
| `go vet ./...` | Exit `0` | Exit **`0`** |
| `npm audit --package-lock-only --prefix ui` | Exit `0` (`found 0 vulnerabilities`) | Exit **`0`** (`found 0 vulnerabilities`) |

### Verbatim Post-M1.1 Passing Verification Outputs

```text
$ go version
go version go1.26.12 linux/amd64

$ govulncheck -version
Go: go1.26.12
Scanner: govulncheck@v1.11.0
DB: https://vuln.go.dev
DB updated: 2026-12-16 21:59:06 +0000 UTC

$ govulncheck ./... ; echo "GOVULN_EXIT=$?"
No vulnerabilities found.
GOVULN_EXIT=0

$ govulncheck -show verbose ./... ; echo "GOVULN_VERBOSE_EXIT=$?"
Fetching vulnerabilities from the database...

Checking the code against the vulnerabilities...

The package pattern matched the following 3 root packages:
  evalcircuit/internal/eval
  evalcircuit/internal/mcpserver
  evalcircuit/cmd/evalcircuit
Govulncheck scanned the following 10 modules and the go1.26.12 standard library:
  evalcircuit
  github.com/google/jsonschema-go@v0.4.3
  github.com/modelcontextprotocol/go-sdk@v1.9.1
  github.com/segmentio/asm@v1.1.3
  github.com/segmentio/encoding@v0.5.4
  github.com/yosida95/uritemplate/v3@v3.0.2
  golang.org/x/oauth2@v0.35.0
  golang.org/x/sync@v0.20.0
  golang.org/x/sys@v0.51.0
  golang.org/x/time@v0.15.0

No vulnerabilities found.
GOVULN_VERBOSE_EXIT=0

$ govulncheck -test -show verbose ./... ; echo "GOVULN_TEST_VERBOSE_EXIT=$?"
Fetching vulnerabilities from the database...

Checking the code against the vulnerabilities...

The package pattern matched the following 5 root packages:
  evalcircuit/internal/eval
  evalcircuit/internal/mcpserver
  evalcircuit/cmd/evalcircuit
  evalcircuit/internal/eval
  evalcircuit/internal/eval.test
Govulncheck scanned the following 10 modules and the go1.26.12 standard library:
  evalcircuit
  github.com/google/jsonschema-go@v0.4.3
  github.com/modelcontextprotocol/go-sdk@v1.9.1
  github.com/segmentio/asm@v1.1.3
  github.com/segmentio/encoding@v0.5.4
  github.com/yosida95/uritemplate/v3@v3.0.2
  golang.org/x/oauth2@v0.35.0
  golang.org/x/sync@v0.20.0
  golang.org/x/sys@v0.51.0
  golang.org/x/time@v0.15.0

No vulnerabilities found.
GOVULN_TEST_VERBOSE_EXIT=0

$ FINDINGS=$(govulncheck -format json ./... | grep -c '"finding":' || true); echo "VULN_FINDINGS=$FINDINGS"; test "$FINDINGS" -eq 0
VULN_FINDINGS=0

$ go test -count=1 -race -cover ./...
	evalcircuit/cmd/evalcircuit		coverage: 0.0% of statements
ok  	evalcircuit/internal/eval	1.055s	coverage: 69.9% of statements
	evalcircuit/internal/mcpserver		coverage: 0.0% of statements

$ go vet ./... ; echo "GO_VET_EXIT=$?"
GO_VET_EXIT=0

$ go list -mod=readonly -m all
evalcircuit
cloud.google.com/go/compute/metadata v0.3.0
github.com/golang-jwt/jwt/v5 v5.3.1
github.com/google/go-cmp v0.7.0
github.com/google/jsonschema-go v0.4.3
github.com/modelcontextprotocol/go-sdk v1.9.1
github.com/segmentio/asm v1.1.3
github.com/segmentio/encoding v0.5.4
github.com/yosida95/uritemplate/v3 v3.0.2
golang.org/x/oauth2 v0.35.0
golang.org/x/sync v0.20.0
golang.org/x/sys v0.51.0
golang.org/x/time v0.15.0
golang.org/x/tools v0.42.0

$ head -n 15 /go/pkg/mod/golang.org/x/sys@v0.51.0/LICENSE
Copyright 2009 The Go Authors.

Redistribution and use in source and binary forms, with or without
modification, are permitted provided that the following conditions are
met:

   * Redistributions of source code must retain the above copyright
notice, this list of conditions and the following disclaimer.
   * Redistributions in binary form must reproduce the above
copyright notice, this list of conditions and the following disclaimer
in the documentation and/or other materials provided with the
distribution.
   * Neither the name of Google LLC nor the names of its
contributors may be used to endorse or promote products derived from
this software without specific prior written permission.

$ npm audit --package-lock-only --prefix ui
found 0 vulnerabilities
```
