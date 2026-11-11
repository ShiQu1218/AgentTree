# Handoff: building on the node core

This folder is for agents picking up one task from `tasks/`. Read this file
once, then your task file. The design is `docs/superpowers/specs/2026-11-10-agenttree-design.md`;
where a task file and the spec disagree, the task file wins (it is newer).

## What exists

Phase 1 (mesh, auth, store, canvas, installer) is merged. On top of it the
**node core** is done: node types, generic wiring, offer resolution across
machines, and a canvas that draws any node from its type. What is left is
everything that *plugs into* the core. No task should need to change how the
core works.

```text
browser ──HTTP/SSE──> daemon A ──HTTP/SSE over Tailscale──> daemon B
                        │
   store (nodes.json) ──┤   nodes: id, type, title, fields, inputs (wires), position
   registry ────────────┤   node types: ports, fields, and a Runtime per type
   engine ──────────────┘   asks Runtimes for offers, passes them along wires
```

## The contracts you build on

Read the named file before using a contract. Signatures below are exact.

### 1. A node type — `internal/graph/types.go`

```go
type Port  struct { Name, Type string; Many bool }           // Many: inputs only
type Field struct { Name, Widget, Label string; Default, Options any; Secret bool }
type Type  struct { Name, Title, Plugin string; Inputs, Outputs []Port; Fields []Field; Face string }
```

- A wire joins an output and an input whose `Port.Type` strings are equal. Port
  types in use: `host llm workspace access session status screen`. A plugin may
  invent more; nothing needs registering.
- A type with an input of type `host` must name it `host`. Such a node is
  *hosted*: it lives on the machine that stores it and always has exactly one
  wire from that machine's Computer node. The store enforces this.
- Field values: `toggle` → bool, `number` → number, every other widget → string (max 4096 bytes).
- `Face` picks a hand-written canvas component instead of the field form (see 6).
- Type names: lowercase, dot-separated, e.g. `lmstudio.engine`. Built-ins have no dot.

### 2. A runtime — `internal/resolve/registry.go`

```go
type Runtime interface { Resolve(ctx context.Context, r Request) (Result, error) }
type Request struct { Node graph.Node; Type graph.Type; Inputs map[string][]Input }
type Input   struct { Ref graph.Ref; Offer json.RawMessage; Offline bool }
type Result  struct { Outputs map[string]json.RawMessage; Status Status }
type Status  struct { State, Message string }   // ok | starting | error | offline-input | plugin-missing

// Optional, detected by type assertion:
type Caller  interface { Call(ctx context.Context, node graph.Node, name string, args json.RawMessage) (json.RawMessage, error) }
type Remover interface { Remove(nodeID string) }
```

Rules the engine guarantees and expects:

- `Resolve` is called when the node's fields or wires change, when an offer on
  one of its inputs changes, and once at start. It is **not** called for a move
  or a rename. One call at a time, 10 s timeout.
- `Resolve` must return fast. Long work (start a server, load a model) runs in
  your own goroutine: return `starting` now, then publish the outcome with
  `Engine.Emit(nodeID, Result)`. `Emit` is safe from any goroutine.
- `Resolve` must be **idempotent**: the same request twice must not start a
  second process. Compare with what you already run.
- An error return becomes status `error` with the error text shown to the user.
  Write messages for a person: what failed and what to do.
- `Input.Offer == nil`: the source publishes nothing right now. `Input.Offline`:
  its machine is unreachable; the engine turns an `ok` result into `offline-input`.
- Only declared output ports are published. `null` publishes nothing.
- `Remove` is called when the node is deleted: stop its processes.

Register with `Registry.Register(type, runtime)`; replace or remove types at
run time with `Register` / `Unregister` — the engine and every open canvas
follow. A type name owned by another plugin (or by the core) is refused.

### 3. Where your code starts — `cmd/agenttree/setup.go`

```go
func setup(ctx context.Context, c daemon.Core) error
type Core struct { Self, DataDir string; Store *store.Store; Registry *resolve.Registry; Engine *resolve.Engine; Sessions *session.Manager }
```

Add one call per provider. `ctx` ends when the daemon stops: stop your
processes then. HTTP routes are added in `internal/server` (see 5).

### 4. Offers between machines — `internal/resolve/engine.go`

A node may be wired from a node on another machine. The engine reads that
machine's event stream and hands the offer to your `Resolve` like a local one.
You never open a connection yourself. `Options.Deliver` / `Engine.SetDeliver`
is the single hook that may rewrite an offer on its way in; it exists for
tunnels (task 07) and nothing else should use it.

### 5. HTTP and events — `internal/server/`

| Route | Purpose |
|---|---|
| `GET /api/v1/events` | Canvas stream: every machine's events, `machine` set |
| `GET /api/v1/local/events[?metrics=0]` | This machine's stream, read by peers |
| `POST /api/v1/m/{machine}/nodes` | Create `{type,title,position,fields,inputs}` |
| `PATCH /api/v1/m/{machine}/nodes/{id}` | `{title?,position?,fields?,inputs?}`; fields merge by name (null = back to default); inputs replace per port (`[]` removes) |
| `DELETE /api/v1/m/{machine}/nodes/{id}` | Also removes wires that started at it on that machine |
| `POST /api/v1/m/{machine}/nodes/{id}/call/{action}` | Runs `Caller.Call`; body and reply are JSON |

`/m/{machine}/...` runs locally or is forwarded to the owner; the local form
is `/api/v1/local/...`. A new per-node route must be added in both
`server.go` (local) and `canvas.go` (`onMachine`, which also rewrites the
forwarded path — extend it there).

Events: `machines`, `snapshot {nodes,types,states,stale}`, `node`,
`node.deleted`, `state {id,state}`, `types {types}`, `metrics`. A state is
`{outputs: {port: {type, value}}, status: {state, message}}`.

Every route is behind `internal/auth`: loopback needs the token cookie, the
tailnet listener accepts only the same Tailscale user. **Never add a listener
or a route that skips that middleware.** WebSocket routes (tasks 09, 12) go
through the same middleware and the same `/m/{machine}/` forwarding.

### 6. Canvas — `web/src/`

- `nodes/NodeView.tsx` draws every node: ports from the type, then a face or
  the field form, then the status. To give a type a custom body, write a
  component taking `{ data: NodeData }` and add it to the `faces` map; set
  `Face` on the Go type.
- `nodes/Fields.tsx` holds the `widgets` map. A new widget is a component
  taking `WidgetProps`, added to the map.
- `graph.ts` is pure state (`reduce`, `toFlow`) with unit tests; `Canvas.tsx`
  holds the interactions. `api.ts` has `callNode(machine, id, action, args)`.
- All visible text goes through `i18n.ts`, English and Traditional Chinese both.
- Inside a node, give inputs the class `nodrag` and stop key events from
  bubbling (see `keep` in `Fields.tsx`), or Backspace deletes the node.

## Rules for every task

1. Branch from `feat/node-core` (or `main` once it is merged): `git checkout -b feat/<task-name>`.
2. Test first. Go: table tests, `go test -race ./...`. Web: `npm test` (unit) and `npx playwright test` (e2e, in `web/`).
3. Before you say done, all of these pass:
   ```bash
   gofmt -l . && go vet ./... && go test -race ./...
   GOOS=linux GOARCH=arm64 go build ./... && GOOS=windows GOARCH=amd64 go build ./...
   cd web && npm run typecheck && npm test && npm run build && npx playwright test
   ```
4. Code, comments, strings, commit messages in English. Conventional commits (`feat:`, `fix:`, `test:` …), no co-author trailer.
5. Windows and Linux (x64, arm64) both. OS-specific code goes in `_windows.go` / `_linux.go` (or `_other.go`) files, as `internal/proc` and `internal/install` do. A child process on Windows is started through `proc.HideWindow`.
6. Do not change the contracts in this file. If a task cannot be done without it, stop and write the needed change at the top of your report — do not work around it.
7. No new dependency for something a few lines can do. Dependencies named in a task file are approved.
8. Never bind anything to a LAN address. Loopback or the daemon's existing listeners only.
9. Porting from RaspAgent (`D:\Develop\Raspberry Agent`, GPL-3.0, same licence): copy the proven logic and its tests, drop what the task does not need. Do not import the RaspAgent module.
10. Report at the end: what works, how you verified it (commands and results), what you did not verify, and every shortcut taken.

## Tasks

| # | Task | Needs | Can start now | Care level |
|---|---|---|---|---|
| 01 | Plugin manifests (`plugin.yaml` → node types) | — | yes | normal |
| 02 | Backend plugins (JSON-RPC over stdio) and tracked processes | 01 | | normal |
| 03 | Canvas widgets: select from the node, path, rows, gauge, node log | — | yes | normal |
| 04 | Custom plugin UI in a sandboxed iframe (spike S2) | 01 | | **security** |
| 05 | Installing plugins from git, on one or all computers | 01 | | **security** |
| 06 | Declarative `process:` engines | 01, 02 | | normal |
| 07 | Tunnels (spike S3) | — | yes | **security, hard** |
| 08 | Status view node; LM Studio and Strata plugins | 03, 06, 07 | | normal |
| 09 | Terminal sessions and the Terminal node (spike S4) | — | yes | **security, hard** |
| 10 | Declarative `pty:` agents; Workspace node; Claude Code and OpenCode plugins | 01, 09 | | normal |
| 11 | Access: MCP server, access wires, Allow access | 07, 10 | | **security, hard** |
| 12 | Screen view (spike S5) | — | yes | **security** |
| 13 | Loose ends from phase 1 | — | yes | normal |

"Security" tasks get a second agent (or a person) reviewing the result before
merge. "Hard" tasks start with a spike: prove the risky part in a throwaway
program first, and stop to report if the spike fails.

Tasks 01, 03, 07, 09, 12 and 13 touch different files and can run in parallel.
