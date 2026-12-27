# Using EvalCircuit from an assistant

EvalCircuit includes an MCP server. MCP is the protocol that lets an
assistant such as Claude, Codex or Cursor call the tools of another
program. With it you can describe a process in plain words and ask the
assistant to write the test, check the cases and explain what failed.

The server works only on answers you already recorded. It cannot open
network connections, read credentials, spend money, write files or
approve a release. To test a live model, the assistant prepares the
command and you run it.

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

> Use EvalCircuit to design a test for the program that reads our
> purchase orders. A missing quantity must stay empty. Ask me for the
> examples you need.

The assistant should ask you for real cases and for the right answers.
If it invents them, stop it: a test made of invented answers measures
nothing.

## Tools

| Tool | What it does |
| --- | --- |
| `eval_blueprint` | Returns the steps for designing a test and a small valid suite to start from |
| `validate_suite` | Checks a suite and reports what is wrong with it |
| `check_dataset_quality` | Looks for repeated inputs, cases shared by `dev` and `holdout`, missing critical cases and small samples |
| `run_replay` | Evaluates recorded answers, optionally against a previous report and human reviews |
| `diagnose_failures` | Groups the failures in a report by variant, category, grader and kind of error |
| `diff_reports` | Lists the cases that got worse or better between two compatible reports |
| `calibrate_judge` | Compares the verdicts of an AI judge with human reviews |
| `production_handoff` | Writes the commands for signing a baseline and for checking a release |

There is also a prompt, `design_business_eval`, which starts the
conversation above, and a resource, `evalcircuit://schema/suite-v1`, with
the same starting suite returned by `eval_blueprint`.

## Limits

* The tools exchange JSON text, not file names. The assistant has to pass
  the whole suite or report. A report with 800 trials is about 280 KB,
  more than most assistants can handle in one message. Use the command
  line for large suites.
* `run_replay` accepts at most 1000 trials, and each JSON document at most
  4 MB.
* Run history and drift are available only from the command line.
* The starting suite uses the `exact` grader. For agents and answers based
  on documents, show the assistant
  [agent_rag.json](../examples/agent_rag.json).
