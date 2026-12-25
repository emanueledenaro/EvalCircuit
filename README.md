# EvalCircuit · v0.1.0

**An open-source, configurable evaluation engine for enterprise AI.** Define
success once; run equivalent evaluations through MCP, a dashboard, or CI.
This is an independently developed MVP, not affiliated with Anthropic.

## Quickstart

Requires Go 1.25+ and Node 22+ for building the optional dashboard.
No API key or paid calls are required for the synthetic examples.

```sh
go test ./...
go build -o evalcircuit ./cmd/evalcircuit
./evalcircuit validate --config examples/orders.json
./evalcircuit run --config examples/orders.json --split holdout --out report.json
# Exit 2 is expected: the illustrative baseline deliberately fails.
./evalcircuit run --config examples/orders.json --split holdout --variant candidate --out candidate.json
cd ui && npm ci && npm run build && cd ..
./evalcircuit serve --ui ui/dist
# http://127.0.0.1:8080
```

The example is fictional and **replay data, not benchmark results for real
models**. The baseline fails 4/8 trials and the candidate passes 8/8; the
dataset includes missing quantities and codes. The dashboard can edit a
suite, export JSON, run the Go engine against recorded responses, and load
reports from actual CLI runs. It is local-only, not an authenticated SaaS.

## Workflow: from a business requirement to production

1. **Define success** with the process owner. Use an accuracy floor, zero
   critical failures, a cost-per-correct ceiling, and P95 latency when relevant.
2. **Build a minimum viable eval**. Import real, de-identified examples; have a
   subject-matter expert verify expected results. Include edge cases in their
   actual proportions. Keep dev and holdout separate, and never tune on holdout.
   Start with exact/JSON field/keyword graders; add a rubric-based independent
   model judge for semantic tasks. Use human review for uncertain or critical
   decisions. Calibrate the judge against independently labelled samples:
   measure agreement, inspect disagreements and refine the rubric before using
   judge results as a release criterion. Use the calibration command below to quantify agreement; human labelling
   remains manual. The engine treats unknown verdicts as failures.
3. **Iterate on the prompt**. Keep the variant ID stable across versions,
   compare prompt hashes and run every variant against the same cases several
   times. Inspect failures with `--include-data` (private output only).
   Select the cheapest passing variant using total estimated generation +
   configured judge cost / correct trials. Missing prices or usage produce
   unknown costs rather than zero. Sample results are not guarantees.
4. **Production**. Persist a reviewed real holdout report as a baseline.
   Re-run before a release. A nonzero exit blocks your workflow when configured
   as a required check. For larger offline Claude suites, export a Messages
   Batches request, then import returned JSONL; for live quality, sample
   anonymized inputs and recorded outputs using rubric-only criteria with no
   expected answer. Investigate drops and add confirmed failures to the
   regression suite with newly verified expected answers.

## Suite configuration

`examples/orders.json` is an executable template. Format is strict JSON v1.
Variants use an ID, provider, model, prompt, credentials environment variable,
and optional **USD per million tokens** price fields (set independently for
regular/batch prices). Cases have distinct IDs, split (dev, holdout, live),
category, input, expected, critical flag and optional recorded outputs.
Graders:
- `exact`: exact JSON value equality.
- `field`: compare one JSON Pointer against the expected value. Missing differs from null.
- `contains`: case-insensitive keyword from grader value or expected; not semantic truth.
- `human`: review a specific output hash; map key variant/case/repeat/grader.
- `judge`: rubric and independent model/HTTP adapter, strict verdict
  correct/incorrect/unknown. Treat answer content as untrusted. Human validation
  is still necessary, including adversarial cases.

Judge calibration: `evalcircuit calibrate --report report.json --judge judge-id --reviews human-labels.json --out calibration.json`. Labels use the same output-hash-bound review format, with the judge grader ID. Reports agreement, missing labels and Cohen’s kappa where defined; do not treat a small calibration sample as definitive.

Optional reviews JSON: `{"candidate/case-1/1/human":{"hash":"<output_hash>","verdict":"correct"}}`.
For stable reviewed human outputs, use recorded results; a fresh stochastic
generation may change the hash. Reports omit raw outputs and judge explanations
by default. `--include-data` opts in; store those reports privately.

### Connect your application

HTTP adapter calls a read-only staging endpoint, with JSON
`{"input":...,"prompt":"...","model":"...","case_id":"..."}`.
Response contract: `{"output":...,"input_tokens":123,"output_tokens":45}`.
The token fields are optional; if missing, estimated cost is unknown. Use
`key_env` for optional Bearer credentials. HTTPS is required except loopback;
redirects are disabled. Direct Anthropic adapter uses Messages API, requires
an exact model ID and max tokens, and reads `ANTHROPIC_API_KEY` or named env var.
The runner never sends golden answers to the target, only to the configured
judge. A live or agentic target must not perform real side effects during eval.

To run a real suite, change provider from replay to http/anthropic, fill
required fields, delete synthetic replays, replace test data with reviewed
real samples, and run explicitly:

```sh
./evalcircuit run --config suite.json --split holdout --variant candidate --allow-network --out approved.json
# After human approval, preserve approved.json; then compare later candidate.
./evalcircuit run --config suite.json --split holdout --variant candidate --baseline approved.json --require-real --allow-network --out report.json
```

Exit codes: 0 pass; 1 invalid/unavailable configuration; 2 failed quality gate.
Gate fails closed on unknown judges, provider errors, critical failures,
threshold failure, unknown cost if cost gate configured, or incompatible
baseline. Dataset + grader + repeats + split are hashed; changing test criteria
requires a new human-approved baseline. Network use and charges require an
explicit flag. Set provider budgets, read-only sandbox and API limits before
running paid jobs. No automated hard spending cap in v0.1; max trial count,
bounded concurrency and per-request timeout are implemented.

### Batch & live

```sh
./evalcircuit batch --config suite.json --split holdout --variant candidate --out requests.json
# Review before submission. Submit requests.json via Anthropic Messages Batches
# API, poll until ended, and save their JSONL results. Use the same suite.
./evalcircuit run --config suite.json --split holdout --variant candidate --batch-results results.jsonl --out batch-report.json
./evalcircuit run --config examples/live.json --split live --sample 4 --seed 42 --out live-report.json
```

Batch workflow exports provider-native requests and imports unordered JSONL with
unique case/variant/repeat IDs. Missing/failed rows fail closed. Submit/poll is
manual; latency is not attributable to each item, so disable P95 for batch
analysis. Configure batch token rates. Batch import cannot certify provenance
and does not qualify as a `--require-real` release gate. Live sampling is
deterministic and operates only on recorded outputs; it does not transmit
production requests to target systems. Live judge usage requires explicit
authorization and de-identification. Schedule in your own existing platform.

## MCP integration

Build the binary and configure your **local** MCP client:

```json
{"mcpServers":{"evalcircuit":{"command":"/absolute/path/evalcircuit","args":["mcp"]}}}
```

Tools via the official Go MCP SDK:
- eval_blueprint: enterprise workflow and starter config.
- validate_suite: check generated configuration before human review.
- run_replay: score existing outputs, optionally compare with a previous report.
- production_handoff: CLI command and deployment checklist.
Ask the agent: "Design an evaluation suite for our [business process]. Ask me
for required success criteria and representative examples. Build the suite and
validate it. Do not invent labelled results, call paid APIs, or deploy."
MCP intentionally cannot run network or deploy; the operator runs the paid
CLI. No file reading or writing from tools. Use the AI to create config files
in your own workspace with its normal permissions.

## Architecture / security

Go modules separate config, provider adapters, graders, execution, MCP, CLI.
React and TypeScript handle local configuration and report visualization;
the Go API is the single source of truth for grading. No database or cloud
account required. v0.1 is single-user. Before shared enterprise deployment:
authentication, RBAC, tenant isolation, secrets vault, persistence/audit,
retention policy, dataset management and independent security testing.
Use staging-only endpoint and ensure the data owner authorizes every API
transfer. CI example only evaluates a synthetic offline fixture; enable the
real gate deliberately in your own repository using branch protection.

## References

The workflow follows the public [Claude Academy Introduction to evals](https://academy.claude.com/courses/introduction-to-evals)
and [success criteria and evaluations documentation](https://platform.claude.com/docs/en/test-and-evaluate/develop-tests).
[Messages Batch API](https://platform.claude.com/docs/en/build-with-claude/batch-processing).
[Official Go MCP SDK](https://github.com/modelcontextprotocol/go-sdk).
This is an original implementation, not a copy of the course or any third-party
eval project.

## License

MIT. Copyright 2026 Emanuele Denaro. Working name, verify before public launch.
