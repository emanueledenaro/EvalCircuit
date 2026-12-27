# Operating EvalCircuit

[Back to the README](../README.md)

## Running against a model

The CLI supports Anthropic, OpenAI-compatible chat endpoints and custom
HTTP services. Network access is opt-in. The suite names a credential;
the person running the command decides which environment variable to
bind to which host.

For native providers, put system messages first. The remaining messages
supply the conversation history. Retrieved passages travel with the
final user turn. A configured judge can receive the conversation and
passages too. Check what you're sending before using a hosted service.

## Comparing a release with a signed baseline

In the example below, replace `suite.json` and `api.example.com` with
your own suite and endpoint. Set `SERVICE_API_KEY` and `EC_SIGN_KEY` in
a trusted environment. Keep the signing key out of untrusted PR jobs.
These commands can incur charges. A local spending limit depends on
available pricing and usage information.

```sh
# 1) Run real holdout evaluation and sign the approved baseline (in protected CI)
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
```

The word *baseline* has two uses here. In the orders example it is just
the name of a variant. The file passed to `--baseline` is an earlier
report that you approved. The distinction matters when you want to
know whether a change made a particular case worse.



## Dashboard roles and audit logs

Save this as `rbac.json`. The file names the environment variables
that hold the tokens. A viewer can verify the audit log. A runner or
admin can also run evaluations.

```json
{
  "principals": [
    {"id": "alice", "role": "viewer", "token_env": "ALICE_TOKEN"},
    {"id": "ci", "role": "runner", "token_env": "CI_TOKEN"}
  ]
}
```

```sh
# Start the server after setting ALICE_TOKEN and CI_TOKEN.
./evalcircuit serve --listen 127.0.0.1:8080 --ui ui/dist --rbac-config rbac.json --audit-log audit.jsonl
```

The panel shows the role of the token in use. It reads it from
`GET /api/session`, which gives a role only to a valid token.

Tokens need at least 16 characters. Create one with `openssl rand -hex 32`.

The server speaks plain HTTP. To reach it from other computers, put a
reverse proxy with HTTPS in front and keep `--listen` on `127.0.0.1`.
Otherwise tokens and test data travel readable by anyone on the network.
Set `--allowed-hosts` and `--allowed-origins` to the public address.

A run is stopped after 50 seconds and at most four run together. Refused
callers without a valid token are recorded up to 60 times a minute; the
next entry counts the others.

Use one writer per audit log. To detect a rollback, keep a trusted copy
of the last hash elsewhere. A file cannot tell you that somebody
replaced it with yesterday's copy.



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

## MCP

See the [MCP guide](mcp.md) for setup and the list of tools.

As installed there, the tools open no connection and touch no file. You can
allow one folder and some models with a spending limit. They never show your
keys to the assistant, sign a report or approve a release.

