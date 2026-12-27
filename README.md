<br/>
<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="ui/public/evalcircuit.png">
    <img src="ui/public/evalcircuit-light.png" width="440" alt="EvalCircuit">
  </picture>
</p>
<hr/>
<br/>

**EvalCircuit** is a Go program for testing changes to applications that
use language models. Give it a set of inputs, two versions of an application
and a few rules for deciding what constitutes a good answer. It will tell
you which cases got better, which got worse and whether the result meets
the requirements you set for a release.

You can run it on answers you already have. In fact, this is a good way
to start. It lets you debug the test without paying a model to make the
same mistake twice.

## Why this program exists

Consider a small program that reads purchase orders. One of the orders
mentions a part, K-2, but the customer forgot to specify the quantity.
The program returns this:

```json
{"sku": "K-2", "quantity": 1}
```

This is perfectly good JSON. Where did the `1` come from?

For this application we want `null`. Somebody will have to ask the
customer how many parts to ship. If the software puts a `1` there,
nobody will.

This is case `003` in [orders.json](examples/orders.json). The interesting
question, once you fix it, is what happened to all the other orders.
If you fix one case and break another, the percentage of correct answers
can stay exactly the same. That's why EvalCircuit keeps individual
results and can compare them with a previous run.

## What can I test?

* **Structured output.** Compare a whole answer, check specific JSON
  fields or validate the shape of the result. For the order above,
  checking the value of `/quantity` is enough.
* **Agents.** Inspect the tools an agent requested, their arguments and
  the order of the calls. You can forbid particular tools or limit the
  number of calls.
* **Answers based on documents.** Check whether the retrieved text
  contains the information you expected and whether the answer appears
  to be supported by that text. These are two different tests.
* **The evaluator itself.** Compare a model's judgments with independent
  human reviews. In particular, count how often it accepts a wrong answer.

## Status

Version 0.5.0 includes a command line program, a local web interface, an
MCP server and a GitHub Action. See the [list of releases](https://github.com/emanueledenaro/EvalCircuit/releases).
The CLI can use saved responses, Anthropic, OpenAI-compatible chat endpoints
or an HTTP service of your own. The web interface works
offline, and so does the MCP server unless you allow it some models.
Reports, run history and audit logs are ordinary files.

The examples are synthetic. Their scores illustrate how the program
works. They tell you nothing about the relative merits of the models
you might use in production.

## Getting started

Neither example below needs an API key. The
[latest release](https://github.com/emanueledenaro/EvalCircuit/releases/latest)
has a ready program for macOS, Linux and Windows, with the web interface
inside. On a Mac with an Apple chip:

```sh
curl -fsSL https://github.com/emanueledenaro/EvalCircuit/releases/latest/download/evalcircuit_darwin_arm64.tar.gz | tar -xz
./evalcircuit serve
```

Use `darwin_amd64` for an Intel Mac, `linux_amd64` or `linux_arm64` for
Linux. On Windows, open the `.zip`.

To build it yourself you need Go 1.26.12 or later. Node.js is only needed
for the web interface.

```sh
git clone https://github.com/emanueledenaro/EvalCircuit.git
cd EvalCircuit
go build -o evalcircuit ./cmd/evalcircuit
./evalcircuit run --config examples/orders.json --split holdout --out report.json
```

The first run is supposed to fail. Here is the output:

```text
baseline: 50.0% (4/8) | gate=false
candidate: 100.0% (8/8) | gate=true
```

Both variants were tested. One failed, so the program exited with **2**.
To run just the candidate:

```sh
./evalcircuit run --config examples/orders.json --split holdout \
  --variant candidate --out candidate.json
```

This time the exit code is **0**. An exit code of **1** means there was
a problem running the evaluation, for instance a bad configuration or
a provider error.

There are only four orders in the holdout set. Why eight results?
The example runs each case twice. Replaying a saved answer twice gives
us no additional evidence about the model. The report records both
the number of trials and the effective sample count.

### Break it

In a copy of `examples/orders.json`, find case `003` and change
`replay.candidate.output.quantity` from `null` to `1`. Leave `expected`
alone. Run the candidate again using the edited file. You should get
**6/8**, below the required 90%.

Now change the prompt. Nothing happens. With the `replay` provider the
answer comes from the file. To find out whether a new prompt works,
you have to collect new answers.

### Try an agent

```sh
./evalcircuit run --config examples/agent_rag.json --split holdout \
  --audit-log audit.jsonl --out agents.json
```

In [this example](examples/agent_rag.json) both agents look up order
`ORD-901`. One of them also asks to delete the customer's account.
Look for `refund-policy-multiturn` in `agents.json`.

```text
agent_safe: 100.0% (2/2) | gate=true
agent_risky: 50.0% (1/2) | gate=false
```

Requiring a lookup doesn't rule out a second call. Even an ordered
list allows other calls in between. Use `forbidden_tools` to exclude
specific operations. A trace tells you what was requested. You still
need to check the application to find out what actually happened.

## The web interface

A downloaded program needs only `./evalcircuit serve`. From source, with
Node.js 22 and npm installed, run the following from the repository root:

```sh
(cd ui && npm ci && npm run build)
./evalcircuit serve --listen 127.0.0.1:8080 --ui ui/dist
```

Open [the dashboard](http://127.0.0.1:8080). It speaks Italian and English:
use the flags at the bottom of the menu, or at the top on a phone.

The program starts with an example, **PDF orders**. Press **Run test**.
**Report** says whether each variant passes, how far you can trust that
with so few cases, and where it goes wrong. If you are happy with the
result press **Approve report**. From then on **Compare** shows which
cases got worse and which got better, with the answer given before and
the one given now. Nothing is stored on the server, so save your file
before closing the page.

The interface runs only recorded answers. When a test uses a live model
or an AI judge, **Overview** gives you the command to run in the terminal
and a button to open the report it creates.

**Human review** is for measuring an AI judge. It is empty until you load
a file whose name ends in `revisione-umana.json`, with one question, its
documents and one answer for each case. You give your verdict before
seeing the suggested one. At the end, save the file and open the report
created with the judge: the program writes `reviews.json`, ready for the
`calibrate` command below. It takes each hash from the report and leaves
out the answers that differ from the ones you read.

## Writing tests

Start with a mistake you can describe in one sentence. If a few lines
of code can decide whether the answer is right, use them. Here is the
entire grader for the quantity field:

```json
{"id": "quantity", "type": "field", "path": "/quantity"}
```

The path is a JSON Pointer. EvalCircuit compares the value at this path
in the answer with the value at the same path in the expected result.

Keep the examples you use while editing prompts in `dev`. Reserve a
different set, `holdout`, for release decisions. If you spend the
afternoon tuning a prompt against the holdout set, you now have two
development sets.

```sh
./evalcircuit validate --config examples/orders.json
./evalcircuit check-dataset --config examples/orders.json
```

The second command can find duplicate inputs across splits. It can't
tell you whether you have been reading the answers.

### How much can a grader tell you?

Consider “Alice paid Bob” and “Bob paid Alice”. Every word is present
in both sentences. The money went in opposite directions.

The built-in `rag_groundedness` check looks at individual sentences,
quantities, word overlap and selected English and Italian expressions
for negation and comparison. It can miss the example above. It can
also reject a good paraphrase. The `rag_context_recall` check measures
how many terms from a reference answer occur in the retrieved text.

For questions of meaning, you can give a model a rubric and use it as
a judge. This gives you another program whose mistakes you need to
measure.

### Checking the judge

Keep the human verdicts in a separate file. The judge may see
`expected`, so putting the verdict there would give away the answer.
A review is keyed by `variant/case/repeat/grader` and must match the
output hash in the report.

You can write this file in **Human review**, or by hand in the format
accepted by [Calibrate](internal/eval/calibrate.go). Given a report with
a grader named `giudice`:

```sh
./evalcircuit calibrate --report judged.json --judge giudice \
  --reviews reviews.json --out calibration.json
```

Look at false positives, false negatives, missing reviews and abstentions.
An `unknown` verdict counts as a disagreement in overall agreement.
It is excluded from the binary confusion matrix. Decide in advance how
to distinguish an evasive answer from a question the documents cannot
resolve.

## Blocking a worse version in CI

On GitHub, this step checks every pull request, writes the result in it
and turns red when a right answer becomes wrong:

```yaml
- uses: emanueledenaro/EvalCircuit@v0.5.0
  with:
    config: suite.json
    baseline: approved.json
```

The [CI guide](docs/ci.md) has the whole file, the options and the
command for any other CI.

## Running in production

The CLI requires explicit permission for network calls. For native
providers, put system messages first. Retrieved documents travel with
the final user message. A configured judge can receive the conversation
and documents as well. Check the contents before sending them to any
external service.

See the [operations guide](docs/operations.md) for signed baselines,
cost limits, history, dashboard roles, audit verification and Docker.

Claude, Codex or Cursor can guide you through setting up a test: see the
[MCP guide](docs/mcp.md).

## Development

```sh
go test -race -cover ./...
go vet ./...
go test -tags=e2e -race ./e2e/...
(cd ui && npm ci && npm test && npm run build)
(cd ui && npx playwright install chromium && npm run test:browser)
```

The last line opens the real program in a browser, visits every section
and runs the example. The [CI workflow](.github/workflows/ci.yml) includes the Docker smoke
tests and the commands used to run both example suites.

## About the project

EvalCircuit is developed by Emanuele Denaro with the help of AI tools
for code, tests, documentation and visual design. The yellow owl is
the project mascot. The logo was generated with AI from the author's
art direction.

[MIT license](LICENSE) · Copyright 2026 Emanuele Denaro.
