# Using EvalCircuit from an assistant

EvalCircuit includes an MCP server. MCP is the protocol that lets an
assistant such as Claude, Codex or Cursor call the tools of another
program. With it the assistant helps you set up a test one question at a
time, tells you what is wrong and how to fix it, runs the test and
explains the result.

As installed below, the server works on answers you already recorded. It
opens no connection and touches no file. You can give it [one
folder](#give-it-a-folder) and [some models](#let-it-call-real-models),
with a spending limit. It can never show your keys to the assistant, sign a
report or approve a release. Those stay with you.

## Before you start

Build the program and note its full path. An assistant starts the server
from its own directory, so a relative path will not work.

```sh
go build -o evalcircuit ./cmd/evalcircuit
echo "$PWD/evalcircuit"
```

There is nothing to keep running. The assistant starts `evalcircuit mcp`
when it needs it and talks to it through standard input and output.

In the examples below, replace `/full/path/to/evalcircuit` with your path.

## Claude Code

```sh
claude mcp add evalcircuit -- /full/path/to/evalcircuit mcp
```

This adds the server to the current project. Put `--scope user` before
the name to have it in all your projects. Type `/mcp` in a session to
check that it is connected.

## Claude Desktop

Open **Settings**, then **Developer**, and choose **Edit Config**. Add the
server to `claude_desktop_config.json`:

```json
{
  "mcpServers": {
    "evalcircuit": {
      "command": "/full/path/to/evalcircuit",
      "args": ["mcp"]
    }
  }
}
```

If the file already lists other servers, add only the `evalcircuit` part.
On Windows write the path with double backslashes, for example
`C:\\tools\\evalcircuit.exe`. Quit the application completely and open it
again.

## Codex

```sh
codex mcp add evalcircuit -- /full/path/to/evalcircuit mcp
```

Type `/mcp` in a session to see the active servers.

## Cursor

Put the same JSON shown for Claude Desktop in `.cursor/mcp.json` inside a
project, or in `~/.cursor/mcp.json` to have it everywhere.

## Other clients

Any client that can start a local server will do. The command is the full
path of the program and the only argument is `mcp`. Clients that accept
only a web address, such as assistants used in a browser or on a phone,
cannot reach it.

## A first conversation

> Help me set up a test with EvalCircuit for the program that reads our
> purchase orders.

The assistant asks one thing at a time: what the program does, some real
examples with the right answers, what makes an answer right, how many
must be right, and what your program answered. When everything is there it
shows you the cases and asks you to confirm the right answers.

Only you know the right answers. If the assistant invents them, stop it: a
test made of invented answers measures nothing.

## Give it a folder

Without a folder, every suite and report passes through the conversation,
which works for small tests only. With a folder the assistant uses file
names, and the reply holds just a short summary.

```sh
claude mcp add evalcircuit -- /full/path/to/evalcircuit mcp --dir /full/path/to/tests
```

In a JSON configuration, add the same words to `args`:
`["mcp", "--dir", "/full/path/to/tests"]`.

The server sees only the `.json` files in that folder and in those inside
it, not hidden files or links that lead outside. It never replaces a
report. It replaces a suite only when the assistant asks for it
explicitly. The interface opens the same files with **Open file**.

## Let it call real models

This costs money, so you choose everything when you start the server:

```sh
claude mcp add evalcircuit -- /full/path/to/evalcircuit mcp \
  --dir /full/path/to/tests \
  --allow-network --allow-official-anthropic \
  --bind-key ANTHROPIC_API_KEY@api.anthropic.com=ANTHROPIC_API_KEY \
  --model "<model>=<input price>/<output price>" \
  --max-budget-usd 2
```

`--model` is a model the assistant may use, with its price in USD per
million tokens. Copy the prices from your provider. They replace any price
written in the suite. Repeat the option for each model, including the one
used as a judge. For OpenAI-compatible services use `--allow-host` instead
of `--allow-official-anthropic`, as in the `run` command.

The assistant first gets the highest possible cost, without spending, and
has to show it to you. It starts only when it declares that you agreed to
that amount. When a call fails, the highest cost is counted. The limit covers
the whole time the server runs, but **a new conversation starts a new server
with a new limit**. Set a limit on your provider's side too.

A program of your own, called with the `http` provider, has a cost nobody
can know in advance. The assistant prepares the command and you run it.

## Tools

| Tool | What it does |
| --- | --- |
| `setup_guide` | Reads the draft at any stage and returns the next question for you, every problem with its fix, and at the end the right answers to confirm |
| `explain_graders` | Explains the eleven checks: what each looks at, when to use it, its limits, with a good and a bad answer |
| `eval_blueprint` | Returns the steps for designing a test and a small valid suite to start from |
| `validate_suite` | Checks a suite and reports what is wrong with it |
| `check_dataset_quality` | Looks for repeated inputs, cases shared by `dev` and `holdout`, missing critical cases and small samples |
| `run_replay` | Evaluates recorded answers, optionally against a previous report and human reviews, and says how far to trust the result |
| `diagnose_failures` | Groups the failures in a report by variant, category, grader and kind of error |
| `diff_reports` | Lists the cases that got worse or better between two compatible reports |
| `calibrate_judge` | Compares the verdicts of an AI judge with human reviews |
| `production_handoff` | Writes the commands for signing a baseline and for checking a release |
| `list_files` | Lists the suites, reports and reviews in the folder. Only with `--dir` |
| `save_suite` | Saves the suite, even as a draft. Only with `--dir` |
| `run_live` | Runs the test on the models you allowed. Only with `--allow-network` |

There is also a prompt, `design_business_eval`, which starts the
conversation above, and a resource, `evalcircuit://schema/suite-v1`, with
the same starting suite returned by `eval_blueprint`.

## Limits

* Without `--dir`, `run_replay` accepts at most 1000 trials and each JSON
  text at most 4 MB. With it, a file can be 64 MB and a suite can have
  100,000 trials.
* `run_live` cannot sign its report, so the report cannot pass the release
  check in `production_handoff`. That run is yours.
* The assistant declares that you agreed to a cost. The server cannot check
  it. Keep the permission request of your client on for `run_live`.
* Run history and drift are available only from the command line.
* For agents and answers based on documents, show the assistant
  [agent_rag.json](../examples/agent_rag.json).
