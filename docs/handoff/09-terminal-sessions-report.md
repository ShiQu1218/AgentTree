# Task 09: S4 blocked before implementation

## Status

S4 has not passed. No contract change is requested. Production implementation
has stopped at the spike gate: this Windows environment has no installed WSL
distribution, and no Linux runtime was available to repeat the required basics.
Installing a distribution or using another machine would exceed this run's
worktree-only scope. This is an environment blocker, not a demonstrated PTY
library failure.

No session manager, WebSocket endpoint, Terminal face, or test shell node has
been added. Existing authentication, forwarding, dependencies, and application
behavior are unchanged. No daemon, listener, service, or installer was started.

## Windows experiment

A throwaway Go module in the ignored `.superpowers/s4/` directory used
`github.com/aymanbagabas/go-pty v0.2.3`. It opened ConPTY, set its size to
100 columns by 30 rows, and started Windows PowerShell with `-NoLogo`,
`-NoProfile`, and an encoded script. The child used `HideWindow: true`.
The script read a line through `Console.ReadLine`, printed the line and console
dimensions, wrote red text, and exited with code 0. The Go program checked
the returned UTF-8 text, dimensions, ANSI escape presence, and successful exit,
with a 15-second deadline and child cleanup.

Input and output contained `台灣測試Ａ中文`. This verifies byte transport through
ConPTY; it does not establish browser rendering, character-cell width, or IME
composition correctness.

The library is **not selected** for production. It is only a candidate with a
passing low-level Windows check. Its documented unified Unix/ConPTY interface
made it a small first experiment:
[go-pty source and usage](https://github.com/aymanbagabas/go-pty).
Neither alternative candidate nor a full-screen TUI was tested. The temporary
module also downloaded `github.com/coder/websocket v1.8.15`, but did not use it.
No dependency was added to the application's module or web package.

## Required spike checklist

| Check | Windows | Linux |
|---|---|---|
| PowerShell startup in a Go-owned PTY | Passed | Blocked: no runtime |
| Claude or full-screen TUI through xterm.js/WebSocket | Not tested | Blocked |
| Colors | ANSI sequences observed; visual rendering not tested | Blocked |
| Resize | Child observed initial 100x30 size; live resize not tested | Blocked |
| Ctrl+C | Not tested | Blocked |
| Shift+Tab | Not tested | Blocked |
| Arrow keys | Not tested | Blocked |
| Paste | Not tested through a browser | Blocked |
| Traditional Chinese input | UTF-8 round trip passed; browser IME not tested | Blocked |
| Wide characters | Full-width character round trip passed; cell rendering not tested | Blocked |

## Verification commands and results

Commands ran from this worktree in PowerShell. Go caches were redirected into
the worktree, and no global configuration was changed:

```powershell
$env:GOPATH = "$PWD/.superpowers/go"
$env:GOMODCACHE = "$PWD/.superpowers/go/pkg/mod"
$env:GOCACHE = "$PWD/.superpowers/go-build"
$env:GOTELEMETRY = 'off'
Push-Location .superpowers/s4
go get github.com/aymanbagabas/go-pty github.com/coder/websocket
go run .
Pop-Location
```

Dependency download succeeded. `go run .` returned:

```text
PASS: Windows ConPTY startup, UTF-8 input/output, 100x30 resize, ANSI output, exit 0
```

Environment checks:

- `go version`: `go1.27.3 windows/amd64`.
- `wsl --list --quiet`: exit 0, no distributions.
- `wsl --exec uname -a`: exit -1; WSL reported no installed distributions.
- `git diff --check`: passed before committing this report.

The Go formatting, vet, race suite, cross-builds, web typecheck, unit tests,
build, and Playwright suite were not run: application code was not changed,
and the task stopped before implementation. `web/node_modules` is absent;
`npm ci` was not needed for this stopped spike. Any resumed e2e run must first
install web dependencies and use `E2E_PORT=4184`.

## Shortcuts, remaining checks, and next step

- The throwaway spike and its caches remain ignored local artifacts; only this
  report is committed.
- A low-level assert-based PowerShell check was the only executable experiment.
  It is partial evidence, not a substitute for the required xterm.js/TUI spike.
- Authentication, Origin validation, foreign-user rejection, peer upgrades,
  credential stripping, pings, CSP, process-tree cleanup, replay, fan-out, and
  browser reconnect behavior remain unimplemented and unverified.
- No second security review occurred; it is required before merging a future
  implementation.

Resume S4 in an authorized environment with Windows and Linux execution, finish
the browser/TUI checklist on both, and select a library only after that passes.
Do not treat this report or the low-level Windows check as task completion.

## Commit

This report is committed as `docs: report blocked terminal sessions spike`.
There are no production implementation commits in this run.
