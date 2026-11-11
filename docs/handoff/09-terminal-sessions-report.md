# Task 09: terminal sessions and Terminal node

## Result

Implemented daemon-owned PTY sessions, authenticated local/forwarded WebSockets,
and the resizable xterm.js Terminal face. No existing handoff contract was changed.
The project owner explicitly authorized continuing without a Linux execution
machine; Linux runtime and manual checks remain unverified, not failed.

The manager is created in `daemon.Run` and shared by the HTTP handler and the
optional test-shell runtime. `daemon.Options.TestShell` is false by default and
has no CLI flag. Normal startup does not register `test.shell`.

Working behavior:

- Idempotent open, close/reopen, info, and daemon shutdown cleanup.
- Memory-only last-1-MiB raw scrollback, replay before live output, fan-out,
  bounded client queues, and slow-client disconnection.
- One terminal size, set by the latest resize; exit code followed by readable
  replay until close/reopen.
- Bounded session input queue and one PTY writer; an application that stops
  reading stdin cannot block WebSocket readers or resize operations.
- Windows Job Objects assigned while the child is suspended, before its first
  instruction. All Windows children use `proc.HideWindow`.
- Windows final-output draining also handles asynchronous ConPTY closure on
  Windows 11 24H2 by retaining a duplicate output-pipe handle until EOF.
- Linux cleanup keeps the leader waitable with `WNOWAIT`, stops and enumerates
  descendants and other process groups in the terminal session, then reaps it.
- Existing token/Tailscale-user authentication; shared Origin validation before
  forwarding strips browser credentials; local and `/m/{machine}` WS routes.
- Binary terminal frames, JSON resize/exit controls, bounded message/size
  validation, 20-second pings, and bounded network writes.
- Terminal offers use `{machine, sessionId}`. The face reconnects with fresh
  replay, shows not-started/exited states, and contains keyboard/wheel events.
- English/Traditional Chinese UI and accessible terminal output. Tab/Shift+Tab
  reach the TUI; Ctrl+Shift+F6 leaves terminal keyboard focus.
- Input is split into at most 64-KiB binary frames, including large UTF-8 pastes.

The canvas CSP was not changed. Its existing `default-src 'self'` fallback
allowed the real same-origin WebSocket in Chromium without a CSP violation.

## S4 library decision and checklist

Selected `github.com/aymanbagabas/go-pty v0.2.3` after the Windows experiment.
It provided the working ConPTY path and a shared Windows/Unix interface using
Unix PTYs on Linux. Both Linux architectures compile successfully. The separate
ConPTY/creack candidate was not needed or tested.

The first full-screen experiment ran Git for Windows Vim 9.1 in a Go-owned
ConPTY, bridged with `github.com/coder/websocket v1.8.15` to xterm.js. The final
canvas check ran PowerShell and launched Vim inside that same session through
the real daemon, authentication, store, engine, SSE, and Terminal face.

| Check | Windows standalone spike | Windows real canvas | Linux |
|---|---|---|---|
| Full-screen TUI | Vim passed | PowerShell + Vim passed | Not executed |
| Colors | Green palette cells asserted; screenshot inspected | Green rendered text asserted; screenshot inspected | Not executed |
| Live resize | Vim reported 148x47 after browser resize | Vim reported 106x27 after node-handle resize | Not executed |
| Ctrl+C | Left insert mode; following Vim command worked | Same, passed | Not executed |
| Shift+Tab | Vim mapping set a variable; `SHIFT=1` asserted | Same, passed | Not executed |
| Arrow keys | Left arrow inserted a character at the expected position | Same, passed | Not executed |
| Paste | Clipboard paste event reached Vim | Clipboard paste event reached Vim | Not executed |
| Traditional Chinese | UTF-8 text round trip | Composition events produced the expected Chinese text | Not executed |
| Wide characters | Chinese/full-width cells asserted width 2 | Chinese/full-width text rendered correctly | Not executed |
| Exit/revisit | Basic process exit checked | PowerShell exit 7, browser reload, replay and exit status passed | Not executed |

Browser checks were driven by Playwright/Chromium. Input examples included
Traditional Chinese and a full-width A. The real-canvas composition test
synthesized composition events; a person using a physical IME was not tested.

## Verification commands and results

`npm ci` ran before web work because `web/node_modules` was absent. Approved
xterm dependencies were then installed. `go mod tidy` completed successfully.
Go/npm caches and later Go test temporary files were directed into
`.superpowers/` in this worktree; the temporary module cache was cleaned after
validation so the repository-wide formatting check excludes downloaded sources.

| Command | Result |
|---|---|
| `gofmt -l .` | Passed; no output after scratch/cache cleanup |
| `go vet ./...` | Passed |
| `go test -race ./... -timeout=120s` | Passed on Windows amd64, all packages |
| `GOOS=linux GOARCH=amd64 go build ./...` | Passed |
| `GOOS=linux GOARCH=arm64 go build ./...` | Passed |
| `GOOS=windows GOARCH=amd64 go build ./...` | Passed |
| `GOOS=windows GOARCH=arm64 go build ./...` | Passed |
| `GOOS=linux GOARCH=amd64 go test -c -o .superpowers/session-linux-amd64.test ./internal/session` | Compiled, not executed |
| `GOOS=linux GOARCH=arm64 go test -c -o .superpowers/session-linux-arm64.test ./internal/session` | Compiled, not executed |
| `cd web; npm run typecheck` | Passed |
| `cd web; npm test` | 23 passed |
| `cd web; npm run build` | Passed; bundle-size warning described below |
| `cd web; E2E_PORT=4184 CI=1 npx playwright test` | 22 passed; isolated dev server |
| `node .superpowers/s4/check.cjs` | Standalone Windows Vim checklist passed |
| `node .superpowers/s4/canvas.cjs` | Real-canvas Windows checklist, CSP, exit/reload replay passed; no browser errors |
| `git diff --check` | Passed |

The environment assignments above use shell-neutral notation; on this machine
PowerShell `$env:NAME=...` assignments were used. No branch switch, push, merge,
rebase, installer, global configuration, or service change was performed. The
manual test daemon listened only on `127.0.0.1:4184`, with isolated worktree data
and fake Tailscale identity; it was stopped afterward. Port 7717 was not used.

Tests cover echo/Unicode round trips, initial/live replay, two clients, output
bounds, slow viewers, resize reaching the program, exit/reopen, tree cleanup,
unread-stdin backpressure, token/Origin/foreign-user rejection, unknown sessions,
invalid controls, exit replay, real `mesh.Forward` upgrade/credential stripping,
and a quiet connection surviving the actual 20-second ping interval. Frontend
tests cover offered-session lookup/offline state, binary keys, 72-KB UTF-8 paste
framing, node resize, reconnect replacement, not-started and exited states.
Linux-only tests additionally cover an exited leader whose background job has
its own process group and still holds the PTY.

## Review, shortcuts, and limits

- A second agent performed a read-only security/concurrency review and re-reviewed
  the fixes. Final review found no remaining clear must-fix issue. It did not
  independently run tests. Linux behavior still needs real execution.
- Linux was cross-built and its session tests compiled, as authorized by the
  owner. No Linux runtime, Linux manual checklist, or Linux race run is claimed.
- The spike programs, JSON evidence, binaries, and screenshots are ignored local
  artifacts under `.superpowers/`; they are not production entry points or
  committed test harnesses. Durable unit/e2e coverage is committed.
- Chromium was tested; other browsers, physical IMEs, and real multi-machine
  Tailscale hardware were not. Peer tests use real HTTP upgrades and the mesh
  proxy on loopback, with deterministic identity fixtures.
- Node dimensions remain browser-local, matching the existing graph model;
  reload starts from the default size. No persistence schema was added.
- Input queues are bounded at sixteen messages of at most 64 KiB. Saturation
  rejects further input rather than growing memory or blocking readers.
- The production web bundle reports approximately 757-KB minified JS, about
  218-KB gzip, with the approved xterm dependency. No unrelated code-splitting
  feature was added.
- Vite development e2e logs transient ResizeObserver notifications during the
  node-resize gesture. All assertions pass; the built real-canvas run recorded
  no browser error or CSP violation. This development warning was not suppressed.

Local evidence: `.superpowers/s4/windows-spike.png`, `result.json`,
`windows-canvas.png`, and `canvas-result.json`.

## Commits

- `6d95d9e docs: report blocked terminal sessions spike` — original environment
  report, superseded by the owner's continuation decision and this report.
- `df4fc68 feat: add daemon-owned terminal sessions and canvas terminal`.
- This report: `docs: record terminal sessions verification results`.
