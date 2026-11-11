# 09 — Terminal sessions and the Terminal node (spike S4)

**Goal:** a program runs in a pseudo-terminal owned by the daemon; any browser
can attach with xterm.js, detach, and come back. **Security task, hard:** an
attached terminal is a shell as the user.

**Read first:** handoff `README.md` section 5; spec section 8 ("Agents and
terminal sessions"); `internal/auth/auth.go`; `internal/server/canvas.go` (`onMachine`).

## Spike first (stop and report if it fails)

On Windows: start `claude` (or, without it, `powershell` plus a full-screen TUI
such as `vim`) in ConPTY from Go and bridge it to xterm.js over a WebSocket.
Pass: colours, resize, Ctrl+C, Shift+Tab, arrow keys, paste, and Unicode
(Traditional Chinese input and wide characters). Candidates:
`github.com/aymanbagabas/go-pty` (both systems),
`github.com/UserExistsError/conpty` + `github.com/creack/pty`. Pick by the
spike, not by this list. Repeat the basics on Linux.

## Build

1. `internal/session`
   ```go
   type Spec struct { Command []string; Dir string; Env []string; Cols, Rows int }
   type Manager struct{ /* ... */ }
   func (m *Manager) Open(id string, s Spec) error      // id chosen by the caller (the agent node's id)
   func (m *Manager) Close(id string) error             // stops the process tree
   func (m *Manager) Attach(id string) (*Client, error) // replay scrollback, then live output
   func (m *Manager) Info(id string) (Info, bool)       // running, exit code, started at, cols, rows
   ```
   - Scrollback: last 1 MiB of raw output per session, memory only. A new client gets it first.
   - Many clients per session; output fans out; a slow client is dropped, never blocks the PTY reader.
   - Resize: the terminal has one size — the most recent client's.
   - Process exit: clients get the exit code; the session stays readable until closed or reopened.
   - Daemon shutdown closes every session's tree.
2. WebSocket `GET /api/v1/m/{machine}/sessions/{id}/ws` (dependency approved:
   `github.com/coder/websocket`). Binary frames = terminal bytes both ways; text
   frames = JSON control (`{type:"resize",cols,rows}`, server → `{type:"exit",code}`).
   - Goes through the existing auth middleware. **Check `Origin` on the upgrade yourself** — it is a GET, so the middleware's state-changing check does not cover it; reuse the middleware's allowed-origin logic, do not write a second one.
   - Forwarding to another machine: `mesh.Forward` is a `ReverseProxy` and passes upgrades; verify with a test, and make sure browser credentials are stripped as `onMachine` does.
   - `mesh` idle/timeouts must not cut a quiet terminal: send a ping every 20 s.
3. **Terminal node** — built-in type `terminal`: input `session` (type
   `session`, single), no host input, `Face: "terminal"`. Canvas face: xterm.js
   (`@xterm/xterm`, `@xterm/addon-fit`, approved), attaches to
   `{machine, sessionId}` from the wired offer, resizable node, `nodrag nowheel`
   inside, reconnects with the scrollback when the socket drops. Shows "not
   started" / "exited (code)" states. The canvas CSP needs `connect-src 'self'`
   to already allow same-origin WebSockets — verify, do not loosen it.
4. A test-only node type `test.shell` (registered only when the daemon runs
   with a test option, not shipped) that opens the user's shell, to exercise the
   whole path before task 10 exists.

## Tests

- `session`: echo program round trip, scrollback replay, two clients, slow client dropped, resize reaches the program, exit code, close kills the tree. Windows and Linux.
- WebSocket: no token → 401/403; wrong `Origin` → 403; foreign Tailscale user → 403; unknown session → 404; forwarded to a peer daemon works.
- e2e with a fake WebSocket: output appears, keys are sent, reconnect replays.
- Manual: the spike checklist again through the real canvas, on Windows and Linux.

## Report must include

Spike results per key and per system, and the library chosen with the reason.
