# 11 — Access: files and commands on another computer

**Goal:** example 2: Claude Code on A, wired from B's Computer `access` port,
reads and edits files and runs commands on B. **Security task, hard:** this is
remote code execution by design; the controls below are the whole protection.

**Needs:** 07, 10. **Read first:** spec section 8 ("Access") and 9; RaspAgent
`internal/hub/mcpserver/{server,tools}.go`, `internal/agent/winfiles/files.go`
with tests — port the tools and the path checks.

## Build

1. **Computer gets an `access` output** (type `access`) in `graph.Builtins()`.
2. **MCP server** `internal/access` (dependency approved:
   `github.com/modelcontextprotocol/go-sdk`, as RaspAgent uses), Streamable HTTP
   at `/api/v1/local/mcp/<token>` — tools `files_list`, `files_read`,
   `files_write`, `files_delete`, `command_run`.
   - `command_run`: as the signed-in user, argument list or a shell line run by
     the system shell (this tool is a shell on purpose), 120 s default timeout
     (max 600), output capped at 1 MiB, whole process tree killed on timeout (`proctree`).
   - File tools: read cap 10 MiB, write through temp file + rename.
3. **Tokens per wire.** A token exists for each `access` wire that ends on a
   node of *another or the same* machine and is minted by the **provider**:
   the Computer runtime cannot see who is wired to it, so the consumer asks:
   `POST /api/v1/m/{provider}/access/grants {consumer: {machine, node}}` →
   `{token}`; the provider stores grants in `access.json` (0600) and revokes a
   grant when the consumer reports the wire gone (`DELETE .../grants/{token}`)
   or when the consumer machine's snapshot no longer contains that wire (the
   provider can check through the mesh event stream — implement the explicit
   revoke first, the sweep second).
   The consumer's agent runtime does this in `Resolve` and receives the MCP URL
   through a tunnel (task 07) so the agent talks to its own loopback.
   Tokens: 32 random bytes, compared in constant time, never logged.
4. **Allow access** — per-machine setting in `settings.json`:
   `on` (default) | `folders` (file tools limited to listed folders, no
   `command_run`) | `off`. Changeable **only through this machine's loopback
   listener** (`auth` mode check; a forwarded or tailnet request gets 403).
   Canvas: shown on the Computer node; editable only for "this computer".
   With `folders`: canonicalize (`filepath.EvalSymlinks` on the deepest
   existing parent), then require the result to be inside a listed folder;
   reject otherwise. Windows: also reject device paths, `\\?\`, alternate data
   streams, and compare case-insensitively.
5. **Agent side.** The `pty:` kind gains `mcp:` — for Claude Code, write a
   per-session MCP config file (0600, in the data dir, deleted at session end)
   and pass `--mcp-config`. One entry per wired `access` offer, named after the
   provider computer.

## Tests

- Tool behaviour, ported from RaspAgent's tests.
- Path checks in `folders` mode: `..`, absolute paths, symlink and junction out of the folder, Windows device and ADS forms, case differences.
- `off` → every tool refused; `folders` → `command_run` refused.
- Wrong, revoked or missing token → 404 (same as an unknown route); revoke on wire removal.
- Changing Allow access through the tailnet listener or a forwarded request → 403.
- Two-daemon test: agent on A calls `files_read` on B through the tunnel.
- Manual: example 2 on real machines.

## Report must include

A threat list: each new route, who can call it, what it lets them do, in each Allow access mode.
