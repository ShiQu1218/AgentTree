# Task 11 report — implemented and verified on Windows

## Result

Computer now publishes an `access` output. Claude Code accepts many access
wires and gets one named HTTP MCP entry per provider computer through
`pty.mcp: true` and `--mcp-config`. The shipped Claude manifest is version
1.0.2. OpenCode and task 08's engine plugins were not changed.

The new `internal/access` package uses the approved Go MCP SDK v1.7.0 and
provides `files_list`, `files_read`, `files_write`, `files_delete`, and
`command_run`. File paths resolve symbolic links and Windows junctions, including
the deepest existing parent of a new path. Actual file operations use `os.Root`.
Windows device namespaces, UNC paths, alternate data streams, reserved device
names, invalid characters, and trailing dots/spaces are rejected. Allowed
folder paths are canonicalized when saved; Windows comparisons ignore case.

Reads and writes are capped at 10 MiB; reads reject nonregular files. File
content defaults to UTF-8 text, with explicit `encoding: base64` available for
binary data. Invalid UTF-8 is refused rather than silently changed. Writes use
a private temporary file in the destination directory, sync/close it, then
rename it over the destination. Parent directories must already exist; deletion
is limited to regular files, matching the ported RaspAgent implementation.

Commands accept either an argument list or a shell line. They inherit the
daemon's signed-in user, default to 120 seconds, reject timeouts above 600
seconds, and share a 1 MiB stdout/stderr buffer. The existing process-tree
implementation kills descendants on timeout. Shell lines use `cmd.exe` on
Windows and `/bin/sh` on Linux. Windows children use the existing hidden-window
process path. MCP peer forwarding permits up to 610 seconds for response
headers, so JSON tool responses are not cut off by the normal 30-second proxy
limit. This applies only to tunnel requests carrying the standard MCP protocol
version header and does not change authentication.

Providers mint 32-byte random tokens, compare presented tokens in constant
time, and persist grants in `access.json` with mode 0600. Repeated requests for
the same provider/consumer node reuse its active grant. Removing a wire triggers
explicit authenticated revocation, including historical removal events during
rapid reconnects. Providers also revoke grants from authoritative consumer
snapshots/node events; offline cached snapshots do not revoke grants. Settings
changes and grant revocation cancel in-flight commands. No token is logged.

Allow access is stored in `settings.json`: `on` by default, `folders`, or `off`.
Identity-cache writes and access-setting writes now share a serialized atomic
merge, preserving each other's fields. The Computer face displays settings on
online computers, allows edits only on this computer, and translates its new
text into English and Traditional Chinese. The API independently enforces the
listener restriction.

Each session receives a mode-0600 MCP config under the data directory. Start
and Restart refresh grants and prepare the file before stopping any existing
session. Config creation failure preserves that session. Stop, node/plugin
removal, normal daemon shutdown, and natural exit remove the file. Starting
again before the previous exit watcher runs also removes the old file.

## Spike and authentication integration

A throwaway boundary probe used ephemeral loopback HTTP servers and the real
auth middleware and tunnel provider. It confirmed that normal tunnelling strips
daemon credentials: a direct wire-capability path, a wrong token, and a missing
token were rejected before the protected handler; the authenticated control
reached it. That probe was removed after testing.

The final integration keeps the existing Core, Runtime, registry, and delivery
contracts. The provider tunnel recognizes only its own exact built-in MCP
target and dispatches through its original loopback authentication middleware,
using its private daemon credential internally. It cannot dispatch grant or
settings routes this way. The consumer's credential destination is pinned from
the existing daemon `Ready` callback, not derived from an offer. A mismatched
loopback origin is rejected before any credential-bearing request.

Same-machine delivery remains a plain loopback URL. Its private session config
contains that machine's own daemon bearer, which the same-user PTY can already
read from the data directory. Remote delivery remains a consumer `/t/` URL:
the consumer's bearer is stripped there, and the provider's daemon bearer never
enters the consumer's config or an offer. The wire token is checked separately
on every MCP request. Unauthenticated loopback MCP requests and wrong, missing,
or revoked wire tokens return 404.

The retained two-daemon test loads the shipped Claude manifest, substitutes a
test CLI, reads a file through B's tunnel and A's local MCP endpoint, and runs a
remote command that actually sleeps 31 seconds. One focused race run completed
in 32.42 seconds (34.50 seconds including test-process overhead). It also checks
that B's daemon credential is absent from A's config, config removal on Stop,
forwarded-settings rejection, and provider-side 404 after wire removal.

An independent security agent reviewed the implementation and the fixes for
credential destination pinning, config lifecycle, and historical revocation.
Its final read-only review found no further required security fix. The remaining
delayed-event availability limit is recorded below.

## Route threat list

All routes below retain ordinary daemon authentication: loopback requires the
local daemon cookie/bearer; tailnet requires the same Tailscale user. Expected
Host and browser Origin checks still run. `/m/{provider}/...` aliases forward
through that authentication boundary, except settings writes, which are refused
when addressed to another machine.

| Route | Caller and effect | `on` | `folders` | `off` |
| --- | --- | --- | --- | --- |
| `POST /api/v1/local/access/grants`, alias `POST /api/v1/m/{provider}/access/grants` | Authenticated loopback or same-user tailnet caller; mint/reuse a grant for `{consumer:{machine,node}}` | Mint allowed | Mint allowed; policy still limits tools | Mint allowed; tools still refused |
| `DELETE /api/v1/local/access/grants/{token}`, matching `/m/{provider}` alias | Same caller class; revoke that token and cancel its commands | Revoke | Revoke | Revoke |
| `GET /api/v1/local/access/settings`, matching `/m/{provider}` alias | Same caller class; read mode and allowed folder paths | Read | Read | Read |
| `PATCH /api/v1/local/access/settings`, alias `PATCH /api/v1/m/{self}/access/settings` | Only this machine's authenticated loopback listener; changes policy. Tailnet and another-machine/forwarded writes get 403 | May change mode/folders | May change mode/folders | May change mode/folders |
| `/api/v1/local/mcp/{token}` (Streamable HTTP) | Ordinary daemon auth **and** a valid wire token; initialize/list tools or invoke them. Missing-token `/mcp` and `/mcp/` are 404 | Files and commands with the signed-in user's rights | Files only, inside canonical allowed folders; commands refused | Every tool refused |

Reused routes: the existing loopback `/t/{consumer-id}` requires its random
capability and enforces Host/Origin checks. The existing provider
`/api/v1/local/tunnel/{provider-id}` requires normal daemon authentication.
Only the exact registered local MCP target gets internal daemon authentication;
its final wire token and Allow access are still checked. No listener, LAN bind,
or general unauthenticated API route was added.

`on` intentionally delegates the signed-in user's file and shell rights. This
includes the ability to read credentials or change files the user can change;
grant revocation cannot undo data already read or a command's completed effects.
The loopback-only settings rule is an HTTP control boundary, not a sandbox
against an already authorized unrestricted shell.

## Verification

All commands ran in this worktree on `feat/11-access`. No installer, default-port
daemon, global configuration/service change, branch switch, push, merge, or
rebase was used. Daemon tests use explicit ephemeral loopback/test-peer ports.
`web/node_modules` already existed, so `npm ci` was not needed.

| Command | Final result |
| --- | --- |
| `gofmt -l .` | Passed; no files listed |
| `go vet ./...` | Passed |
| `go test -race ./...` | Passed across all packages |
| `go test -race ./internal/daemon -run TestAgentAcrossDaemons -count=1 -v` | Passed, including real MCP traffic and the 31-second remote command |
| `go test -race ./internal/access ./internal/daemon ./internal/settings -count=1` | Passed |
| `go test -race ./internal/plugin -run TestPTYMCPConfigLifecycle -count=1 -v` | Passed; immediate re-start cleanup and failed-config restart preservation |
| `go test ./internal/access -run 'TestLinksAndLimits\|TestWindowsJunctionEscape' -count=1 -v` | Passed; symbolic-link creation unavailable, junction fallback and explicit junction test exercised |
| `GOOS=linux GOARCH=amd64 go build ./...` | Passed |
| `GOOS=linux GOARCH=arm64 go build ./...` | Passed |
| `GOOS=windows GOARCH=amd64 go build ./...` | Passed |
| `npm run typecheck` in web | Passed |
| `npm test` in web | 29 tests passed |
| `npm run build` in web | Passed |
| `E2E_PORT=4192 CI=1 npx playwright test` in web | 59 tests passed; server reuse disabled |
| `git diff --check` | Passed |

Environment assignments above use shell-neutral notation; actual commands used
process-local PowerShell `$env:` assignments. Web build retained the existing
large-chunk warning. Passing e2e output also included ResizeObserver warnings.

## Every shortcut and remaining verification

1. A delayed provider-side removal event can revoke a newly minted grant after
   a rapid reconnect. This fails closed. Start/Restart refreshes grants and the
   MCP config; no new graph revision/generation contract was introduced. The
   code contains a `shortcut:` comment. End-to-end availability under an
   accumulated provider event backlog is not proven.
2. Forced daemon termination may leave private MCP config files. Normal session
   exit/shutdown cleanup is covered; startup orphan-file recovery was not added.
   The code contains a `shortcut:` comment.
3. Natural-exit cleanup reuses the existing 250 ms session watcher instead of
   introducing a session notification interface. Normal Stop/removal/shutdown
   cleanup is synchronous through the existing provider lifecycle.

Not verified: real Claude Code, physical-machine example 2, real Tailscale
networking, Linux runtime on either architecture, actual Windows symbolic-link
creation (this account lacks that privilege), a full 120/600-second wall-clock
command, forced-crash cleanup, or Windows ACL hardening beyond the existing
data-directory/file-permission model. Windows junction traversal and process-tree
timeout behavior were exercised. Linux cross-builds passed; lack of a Linux
machine is not a failed spike.

## Commits

- `49110ac feat: add revocable MCP access wires and local access controls`
- The accompanying `docs: document access verification and security boundaries`
  commit records this report; its hash is listed in the final handoff message.
