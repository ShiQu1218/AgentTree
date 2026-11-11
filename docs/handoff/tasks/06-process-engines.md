# 06 — Declarative `process:` engines

**Goal:** an engine is added by YAML alone: start/stop a server, wait for
health, list and load models, publish an `llm` offer.

**Needs:** 01, 02 (`proctree`, node log). **Read first:** spec sections 7
("Manifest" example) and 8 ("Engines"); RaspAgent
`internal/hub/engines/{placeholders,definition,templates}.go` and their tests — port the placeholder parsing and validation.

## The block

```yaml
process:
  start: lms server start          # runs until health passes; may exit (daemonizing CLI) or stay
  stop: lms server stop            # optional; otherwise the started tree is stopped
  health: http://127.0.0.1:1234/v1/models   # loopback URLs only
  models: lms ls --json            # optional; stdout parsed as JSON list of strings or objects with id/name/path
  # models may also be {command: "...", list: "presets"}: `list` is a dotted key path to the array inside a JSON object
  load: lms load {field.model} --context-length {field.context} -y   # optional
  status: {url: http://127.0.0.1:1234/..., rows: {...}}               # optional, design it small
  offer:
    llm: {apiBase: {$tunnel: "http://127.0.0.1:1234/v1"}, apiRoot: {$tunnel: "http://127.0.0.1:1234"}, model: "{field.model}"}
    # apiBase: OpenAI-style base including /v1. apiRoot: the server root, for clients that add their own path (Anthropic SDKs add /v1/messages).
```

## Build

`internal/plugin/process.go`, registered as kind `process` in `setup.go`.

- **Placeholders** `{field.<name>}`, `{input.<port>.<key>}`: checked at load
  against the node's declared fields and inputs; an unknown one fails the load
  naming it. A command line is split into arguments **first**, then
  placeholders are substituted inside single arguments, so a value can never add
  an argument or reach a shell. Nothing runs through `sh -c` / `cmd /c`.
- **Convention:** a field named `enabled` (toggle) is the on/off switch.
- **State machine per node**, driven by `Resolve` and a background goroutine:
  `off → starting → loading → ready`, any → `error`. `Resolve` compares the
  wanted state (fields) with the running one and returns at once; progress is
  published with `Engine.Emit`. Turning off, deleting the node (`Remove`) or
  daemon shutdown runs `stop` and stops the tree.
- Health: poll every second, 120 s limit, then `error` with the last log lines. No automatic retry (spec section 10).
- The `llm` offer is published only in `ready`. The `$tunnel` object is passed
  through untouched (task 07 rewrites it on delivery).
- `Call("models")` runs the `models` command (10 s timeout) for the select widget.
- If the server is already healthy before `start` (the user started it by
  hand), adopt it: do not start a second one, and do not stop it on switch-off.
- Output of every command goes to the node log.

## Tests

A fake engine built by the tests (Go program under `testdata/`: HTTP server on
a free loopback port with `/v1/models`, plus `ls` and `load` subcommands).

- on → `starting` → `ready` with the offer; off → process gone.
- model change while running → `load` runs again, offer changes.
- start command missing → `error` naming the program; health never passes → `error` with log.
- adopt an already-running server.
- placeholder table: valid, unknown name, injection attempts (`; rm`, quotes, spaces) stay one argument.
- delete node and daemon shutdown leave no process (check the PID).

## Out of scope

Tunnels (07). The real LM Studio and Strata manifests (08).
