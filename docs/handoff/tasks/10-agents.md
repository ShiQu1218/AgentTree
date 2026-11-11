# 10 — Declarative `pty:` agents, Workspace, Claude Code and OpenCode

**Goal:** example 1 complete: Claude Code on A, shown in a Terminal node, using
a model served on B or C, working in a folder chosen on A.

**Needs:** 01, 09; 07 and 08 for the cross-machine model. **Read first:** spec
section 8 ("Agents and terminal sessions"); RaspAgent
`internal/agent/session/agents.go` (how each agent CLI is launched and which
environment it needs) and `internal/agent/winfiles/workspace.go`.

## Build

1. **Workspace node** — built-in `workspace`: input `host`, output
   `workspace`, field `path` (widget `path`). Offer `{machine, path}`; status
   `error` when the folder does not exist. `Call("browse", {path})` lists
   folders (drives on Windows at the top level) for task 03's dialog: folders
   only, no file contents, hidden entries skipped.
2. **`pty:` kind** `internal/plugin/pty.go`:
   ```yaml
   pty:
     command: claude
     args: ["--model", "{field.model}"]          # an argument with an empty placeholder is dropped
     dir: "{input.workspace.path}"
     env: {ANTHROPIC_BASE_URL: "{input.llm.apiRoot}"}   # a variable with an empty placeholder is not set
     when: {...}                                   # optional per-variant blocks; keep it minimal
   ```
   Placeholders as in task 06 (same parser — share it, do not copy it).
   - `Resolve` never starts or restarts a session. It publishes
     `session: {machine, sessionId: <node id>}` and a status row.
   - `Call("start")`, `Call("stop")`, `Call("restart")` from buttons on the
     node (a small `Face: "agent"` or generic action buttons declared in the
     type — choose the smaller; say which in the report).
   - The configuration a running session was started with is remembered; when
     fields or offers now differ, status message is "Restart to apply" (spec).
   - A `workspace` wire from another machine → `error` with that reason.
   - Program missing → `error` naming the command and the install hint from the manifest (`install:` text).
3. **Model select** for agents: field `model` with `options: {call: models}`;
   `Call("models")` returns the agent's own default plus the `model` of every
   wired `llm` offer that is present.
4. **Shipped plugins** `plugins/claude-code`, `plugins/opencode` (embedded as
   in task 08). Claude Code with a wired local model sets `ANTHROPIC_BASE_URL`,
   `ANTHROPIC_AUTH_TOKEN`, `ANTHROPIC_MODEL` from the `llm` offer; with its own
   default it sets none of them.
5. `host.pty.open` / `host.pty.close` in the backend protocol (task 02), mapped to `session.Manager`.

## Tests

- Fake agent program (prints its argv, env and cwd, then echoes input): start, see output through a Terminal attach, stop.
- Wire change while running → "Restart to apply", session untouched; restart applies it.
- Placeholder dropping rules; remote workspace rejected; missing program message.
- Workspace browse: lists folders, refuses a path that is not a folder, Windows drive list.
- Two-daemon test: agent on A gets `apiBase` pointing at A's loopback tunnel for an engine on B.
- Manual: example 1 from the spec on real machines, both agents. State what you could not run.

## Out of scope

`access` wires and `--mcp-config` (11).
