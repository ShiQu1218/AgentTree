# Task 06: declarative process engines

Implemented on Windows, branch `feat/06-process-engines`.

## Working behavior

- `process:` manifests are validated on load and registered by daemon setup.
- An `enabled` toggle defaults to its declared value; a type without this field
  runs whenever it is resolved. Background workers publish starting, loading,
  ready and error progress using the existing status contract (`starting` with
  a loading message, `ok` when ready). Offers are absent until ready.
- Start, stop, load and models run as argument arrays through `proctree`, never
  through a shell. Command output shares the existing node log.
- Health polls once per second with a 120-second startup limit. Errors include
  recent log lines and do not retry an unchanged request.
- Model changes reload without restarting the server. Healthy existing servers
  are adopted and are never stopped by this runtime.
- Owned servers and model-list commands are cleaned up on node deletion,
  provider shutdown or plugin removal/replacement. Disabled engines stop their
  owned server. Failed replacements leave the old runtime intact.
- A launcher may exit while its child server continues. The new optional
  `proctree.Spec.KeepTree` retains that tree until explicit stop/cancellation;
  existing callers retain their previous cleanup behavior. On Linux the guardian
  retains the unreaped launcher until shutdown to prevent process-group ID reuse.
- `$tunnel` markers survive offer expansion for task 07 to handle.
- `models` accepts a JSON list of strings or objects, choosing the first nonempty
  `id`, `name`, or `path` and returning a string list for the select widget.

## Shared parser for task 10

Task 06 owns `internal/plugin/placeholders.go`. Reuse these exported functions;
do not copy the parser:

```go
ValidatePlaceholders(value string, typ graph.Type) error
SplitCommand(command string) ([]string, error)
ExpandPlaceholders(value string, r resolve.Request) (string, error)
ExpandCommand(command []string, r resolve.Request) ([]string, error)
```

Validate and split templates at load time, then expand the resulting arguments
at runtime. Supply `Request.Type` for field defaults and `Request.Inputs` for
offer values. Inserted values are never parsed again, even when they contain
quotes, whitespace, shell operators or another placeholder.

Supported placeholders are `{field.name}` and `{input.port.key}`, with nested
object traversal such as `{input.llm.api.model}`. Unknown fields/ports are load
errors naming the placeholder; absent/non-scalar offer keys are runtime errors,
because input offer schemas are not part of the core contract.

## Optional status shape

```yaml
status:
  url: http://127.0.0.1:1234/status
  rows:
    Speed: metrics.tokensPerSecond
    Queue: queue
```

This requires a `status` output and publishes
`{rows: [{label: "Queue", value: ...}, {label: "Speed", value: ...}]}` once per
second, in sorted label order. Missing or non-scalar values are omitted.

## Verification

All final checks passed on Windows:

- `gofmt -l .` (no output), `git diff --check`, `go vet ./...`.
- `go test -race ./...`.
- `GOOS=linux GOARCH=amd64 go build ./...`.
- `GOOS=linux GOARCH=arm64 go build ./...`.
- `GOOS=windows GOARCH=amd64 go build ./...`.
- In `web/`: `npm ci` (zero audit findings), `npm run typecheck`, `npm test`
  (29 tests), `npm run build`, `E2E_PORT=4190 npx playwright test` (56 tests).

Process tests build `testdata/engine/main.go` and verify actual Windows PIDs:
start/ready/off, reload without restart, deletion/shutdown/uninstall, adoption,
short-lived launchers and daemonized child servers, missing executables,
unhealthy servers, load failures, models normalization and cancellation,
placeholder injection, manifest validation and rejected off-loopback redirects.
The unhealthy-server test uses a shortened 1.5-second internal deadline rather
than sleeping for the full production timeout.

The initial e2e run had 55 passes and a screen-frame timeout. The screen test
passed alone, and a subsequent full run passed all 56. Existing Vite bundle-size
and ResizeObserver warnings remain; no screen/frontend changes were made.

## Shortcuts and unverified behavior

- URL hosts must be literal loopback IPs (IPv4 or IPv6). `localhost` is not
  accepted; supporting it safely needs a loopback-pinned dialer. Redirects are
  validated and environment HTTP proxies are disabled.
- Command templates support whitespace and single/double quotes. Backslashes
  remain literal for Windows paths; there is no shell expansion or backslash
  escape language. Literal quote characters can use the opposite quoting style.
- Input placeholders select the first wire. Add indexed syntax only if a
  concrete many-input plugin needs it. Keys are checked at runtime as above.
- Status rows support scalar dotted JSON keys only, without expressions,
  array indexing or custom polling options.
- HTTP/model-list responses are limited to 1 MiB; logs reuse the existing
  in-memory 200-line buffer and 1 MiB line truncation.
- Linux runtime behavior is unverified: no Linux machine was available. Both
  required Linux cross-builds pass, including the retained-tree guardian path.
- Real LM Studio/Strata execution and manifests belong to task 08 and were not
  tested. Tunnels and PTY agents remain with tasks 07 and 10.
- No daemon installation, default-port daemon, push, merge, rebase, global
  configuration or service changes were performed.
