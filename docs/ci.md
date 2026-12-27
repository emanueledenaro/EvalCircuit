# Blocking a worse version in CI

EvalCircuit can check every pull request. When an answer that was right
becomes wrong, the check turns red and a comment names the case.

## In five minutes, on GitHub

You need two files in your repository:

- `suite.json`, your test. The panel saves it with **Save file**.
- `approved.json`, a report you have read and accepted. In the panel, approve
  a report, open **Block releases automatically** and download it.

Then create `.github/workflows/evalcircuit.yml`:

```yaml
name: EvalCircuit
on: pull_request
permissions:
  contents: read
  pull-requests: write
jobs:
  eval:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: emanueledenaro/EvalCircuit@v0.5.0
        with:
          config: suite.json
          baseline: approved.json
          variant: candidate
```

The panel writes this file for you, with the name of your variant.

The check is red, but GitHub still lets people merge until you make it
required: **Settings > Rules > Rulesets**, then **Require status checks**.

## Where do the new answers come from?

A test with recorded answers repeats what is in the file. If a pull
request changes the prompt and not the answers, nothing can change. There
are two ways to test the new version.

**Record again.** A script of yours asks your application the questions
and writes the answers in `suite.json`, before the check runs.

**Let your application answer.** Start it inside the job and point a
variant at it:

```json
{"id": "app", "provider": "http", "endpoint": "http://127.0.0.1:3999/eval"}
```

EvalCircuit sends a `POST` with `input`, `case_id` and, when the case has
them, `messages` and `context`. Your application replies with
`{"output": ...}`.

```yaml
      - run: npm start &
      - run: curl --retry 20 --retry-connrefused --retry-delay 1 -s http://127.0.0.1:3999/ > /dev/null
      - uses: emanueledenaro/EvalCircuit@v0.5.0
        with:
          config: suite.json
          baseline: approved.json
          variant: app
          args: |
            --allow-network
            --allow-loopback
            --allow-insecure-http-loopback
            --allow-host=127.0.0.1:3999
```

If your application calls a paid model, so does this job. EvalCircuit
cannot limit that spending: set a limit with your provider.

## What blocks a pull request

- The score is below the floor, or a critical case is wrong.
- The score dropped more than the requirements allow.
- Any case that was right is now wrong, even when another case got better
  and the score is the same. Turn this off with `fail-on-regression: false`.

When you add a case or change a check, the approved report no longer
matches the test. The check says so: run the test again, read the result
and replace `approved.json` in the same pull request. Look at changes to
this file as you would at changes to a password: whoever edits it decides
what counts as good.

## Options

| Input | Default | |
|---|---|---|
| `config` | | The test. Required. |
| `baseline` | | The approved report. |
| `variant` | all | The variant to test. |
| `split` | `holdout` | The group of cases. |
| `fail-on-regression` | `true` | Block when any case got worse. |
| `language` | `en` | `en` or `it`, for the comment. |
| `comment` | `true` | Write in the pull request. |
| `args` | | More options of `evalcircuit run`, one per line. |
| `report` | `evalcircuit-report.json` | Where to save the report. |
| `version` | `v0.5.0` | The version to download. |
| `binary` | | A program you already have: nothing is downloaded. |

The outputs are `result` (`passed`, `blocked` or `error`) and `report`.

## Safety

- The comment names cases and checks. It never shows questions or answers.
- Keep keys in secrets and pass their names with `--bind-key`. GitHub does
  not give secrets to pull requests from forks, so a test that needs a key
  fails there. Do not switch to `pull_request_target` to avoid it: it would
  hand your keys to code written by strangers.
- From a fork the token can only read, so there is no comment. The result
  is in the summary of the check.
- The program is checked against the checksums of its release. To rely on
  nothing that can move, use the full commit hash instead of `@v0.5.0`.

## Any other CI

```sh
curl -fsSLO https://github.com/emanueledenaro/EvalCircuit/releases/download/v0.5.0/evalcircuit_linux_amd64.tar.gz
tar -xzf evalcircuit_linux_amd64.tar.gz
./evalcircuit run --config suite.json --variant candidate \
  --baseline approved.json --fail-on-regression \
  --out report.json --summary summary.md
```

The exit code is **0** when the version can go out, **2** when it is
blocked and **1** when the test could not run. `summary.md` holds the
same text as the comment.
