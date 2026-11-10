# 02 — Backend plugins and tracked processes

**Goal:** a plugin with `backend: {command: [...]}` runs its own program, and
that program implements its node types over JSON-RPC. Also the process service
every later task uses to run programs.

**Needs:** 01. **Read first:** handoff `README.md` section 2; spec "Backend protocol".

## Build

### A. `internal/proctree` — tracked process trees

Port `D:\Develop\Raspberry Agent\internal\agent\process` (Windows job objects,
Unix process groups) with its tests.

```go
type Spec struct { Command []string; Dir string; Env []string; Stdout, Stderr io.Writer; Stdin io.Reader }
type Process struct{ /* ... */ }
func Start(ctx context.Context, s Spec) (*Process, error)   // never through a shell
func (p *Process) Wait() error
func (p *Process) Stop(grace time.Duration) error            // whole tree: ask, wait, then kill
```

Killing the daemon must not leave children running (job object with
kill-on-close on Windows; `Pdeathsig` on Linux). Use `proc.HideWindow`.
`Command[0]` is resolved with `exec.LookPath`; a missing program returns an
error that names it.

### B. `internal/plugin/backend.go` — the `backend` kind

- One process per plugin, started on first `Resolve`, working directory = plugin folder.
- JSON-RPC 2.0, one JSON object per line on stdin/stdout. Lines capped at 1 MiB. stderr goes to the node log (see below).
- Core → plugin: `node.resolve {node, type, inputs}` → `{outputs, status}`; `node.call {node, name, args}` → any JSON; `node.remove {id}` (notification).
- Plugin → core: `host.emit {id, outputs, status}` (→ `Engine.Emit`), `host.log {id, line}`, `host.process.start {id, command, dir, env}` → `{pid}`, `host.process.stop {id}`.
  Processes started through `host.process.*` belong to that node and are stopped on `node.remove` and at shutdown.
- Crash: every node of the plugin gets status `error` with the last stderr lines (`Engine.Emit`); restart with backoff 1 s, 2 s, 4 s … max 60 s; after a restart, re-resolve the plugin's nodes. To re-resolve, add `func (e *Engine) Refresh(nodeIDs ...string)` to `internal/resolve/engine.go` (it marks nodes dirty through the existing `kick` channel). This is an approved addition to the contract; test it there.
- A request the plugin does not answer within the caller's context returns an error; the reader goroutine must not leak.

### C. Node log

`internal/plugin/log.go`: a ring of the last 200 lines per node, in memory.
`GET /api/v1/m/{machine}/nodes/{id}/log` returns `{lines: [...]}`. (Task 03 shows it.)

## Tests

- `proctree`: start, stop a tree with a grandchild, missing program error. Use a helper built from the test binary (`os.Args[0]` with an env switch), not shell scripts, so the tests run on Windows and Linux.
- A sample backend plugin **in Go under `internal/plugin/testdata/echo-backend/`** built by the test, and a second one in **Python or Node only if that interpreter is present** (skip otherwise): resolve, call, emit, log.
- Kill the backend mid-run: nodes show `error`, then recover after restart.
- Malformed line, oversized line, unknown method: plugin gets a JSON-RPC error, daemon keeps running.
- `go test -race` clean; no goroutine left after `Host` shutdown (check with a counter or `goleak`-style assertion written by hand — no new dependency).

## Out of scope

`host.pty.*` (task 10 adds it). Declarative blocks (06, 10). Sandboxing: a backend runs with the user's rights; that is the documented trust model.
