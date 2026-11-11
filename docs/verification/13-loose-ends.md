# Task 13 verification

Date: 2026-11-11
Branch: `feat/13-loose-ends`
Starting commit: `d3b012d`

## Contract limitation

Transparent moves of nodes with saved secrets need an owner-to-owner transfer
operation: the browser can no longer read the values, and the existing create
request cannot ask the old owner to transfer them. No new transfer contract was
introduced. Such moves are blocked with an explanation instead of silently
replacing secrets with empty strings. Recreate the node and enter its secrets on
the destination before removing the original. Item 1 therefore has this limit.

## What works

| Brief item | Result and evidence |
|---|---|
| 1 | Creates the destination, rewrites known online dependents, then deletes the original. Offline dependents are skipped with a warning. E2E covers one dependent, offline dependents, and rollback after deletion failure. Saved-secret moves have the limitation above. |
| 2 | The canvas displays the remote port mismatch explanation. E2E checks the node status; the resolver test also asserts the real engine's `takes llm wires` message. |
| 3 | `event.Read` rejects events exceeding 4 MiB, including multiple lines, comments and line delimiters. Tests cover oversized events and the exact boundary. |
| 4 | Node snapshots, node events, lists, create and patch responses redact secrets and carry `secretSet`. Type defaults are redacted too. The store retains the real values. Mesh snapshots and disk cache preserve secret presence. The canvas indicates saved values, clears text secrets, and preserves numeric/boolean input types. |
| 5 | An authenticated loopback listener serves the waiting page and reason before the first Tailscale identity is known. The same listener switches to the API/canvas when ready. Tested with a fake Tailscale source, including unauthenticated rejection. |
| 6 | Local `tailnet` events report availability and reason. The canvas shows outages and clears the banner on recovery. Remote availability cannot replace the local banner; reconnection notices take precedence. |
| 7 | Event-stream failures probe `/api/v1/machines`; a 401 displays the instruction to run `agenttree open` again. E2E covers 401 and ordinary reconnection. |
| 8 | The daemon publishes its PID after binding loopback and removes it on orderly exit. `open` checks process liveness and executable basename before reading/sending the token. PID parsing, permissions and cleanup have tests. |
| 9 | Corrupt-store recovery warnings reach `/api/v1/local/info` and are shown once per canvas mount. The recovery file remains available. Backend and E2E tests cover this. |
| 10 | systemd executable paths escape `%` and the unit includes `Wants=network-online.target`. String-generation tests pass. |
| 11 | Browser-launcher exit failures print the canvas URL. A subprocess test covers unsuccessful exit. Windows launcher processes use `proc.HideWindow`. |
| 12 | Installation stages the complete `.new` binary before stopping the existing daemon. Tests verify staging order and that failed staging does not stop it. |
| 13 | Computers and hosted nodes show DNS names when computer names collide, including nodes whose plugin is missing. E2E covers the labels. |
| 14 | `agenttree update` selects the platform release, enforces HTTPS including redirects, bounds downloads, verifies SHA-256 and invokes the verified binary's `install` command. TLS fixture tests cover success, current version, missing checksum, mismatch, empty download, insecure URL/redirect, HTTP error and size limit. No installation was executed. |

## Final automated verification

All commands ran in this worktree on Windows. Final verification was against
`4e15703`; subsequent changes are this report only.

| Command | Result |
|---|---|
| `gofmt -l .` | Pass, no output. |
| `go vet ./...` | Pass. |
| `go test -race ./...` | Pass. The real Windows autostart registry test is now opt-in and was skipped in the final run. |
| `GOOS=linux GOARCH=arm64 go build ./...` | Pass (cross-build). |
| `GOOS=linux GOARCH=amd64 go build ./...` | Pass (cross-build). |
| `GOOS=windows GOARCH=amd64 go build ./...` | Pass. |
| `cd web; npm ci` | Pass; installed the initially missing local dependencies. |
| `cd web; npm run typecheck` | Pass. |
| `cd web; npm test` | Pass, 23 tests. |
| `cd web; npm run build` | Pass. |
| `cd web; $env:E2E_PORT='4186'; npx playwright test` | Pass, 33 tests. |

The Go build environment variables were set in separate PowerShell processes.
New behavioral tests were run before their corresponding fixes where applicable;
the missing behavior failed, then passed after implementation.

## Shortcuts and remaining risks

- Saved-secret moves stop at the contract limitation above. No browser secret
  readback route or insecure transfer workaround was added.
- Missing plugins and removed fields are conservatively redacted because their
  current schema cannot establish that their values are public.
- Moves use the existing browser create/patch/delete sequence and its last-known
  graph. Offline wires require manual reconnection. Rollback is best effort;
  failures retain the new copy and warn rather than deleting a still-referenced
  node. This is not a distributed transaction.
- Availability events sample the daemon's cached Tailscale status at most once
  per second per stream; the existing Tailscale polling interval is unchanged.
- PID verification implements the requested liveness/executable-name check. It
  does not authenticate socket ownership, verify an executable signature, or
  eliminate the process-exit/port-reuse race.
- The updater ports only release download, bounded reads and checksum validation
  from RaspAgent. Installation reuses the existing command. No automatic update,
  rollback system or configurable repository was added. Downloads are held in
  memory with a 256 MiB binary limit, as in the source implementation.
- E2E tests retain the existing fake EventSource/API fixtures. Go integration
  tests use fake Tailscale identities and real local HTTP listeners. They do not
  prove behavior across real devices or a real tailnet.
- No new dependencies were added.

## Not verified manually

- Two real machines discovering each other.
- Linux x64 or Raspberry Pi runtime, systemd behavior, and POSIX PID permissions
  at runtime (the permission assertion is skipped on Windows).
- Windows sign-out/sign-in startup and the absence of a visible console flash.
- Real headless Linux `xdg-open`; the failure path used a controlled subprocess.
- A real release download followed by installation/update, Windows live binary
  replacement, or either one-line installation script against a real release.
- Malicious listener/PID-reuse scenarios beyond the prescribed PID checks.

No `agenttree install` command, default-port daemon, service installation, push,
merge, rebase or branch switch was run.

Execution exception: the first full verification ran the pre-existing
`TestRunKeyRoundTrip` before its side effect was noticed. It temporarily created
and removed `AgentTreeTestValue` in the current user's Windows Run registry key;
the test passed and removed the value. It left no persistent autostart entry.
The test now requires `AGENTTREE_TEST_AUTOSTART=1`; final verification did not
modify that registry key. This exception is recorded rather than claiming that
no system setting was ever touched.

## Implementation commits

The report itself is committed separately after this list.

```text
a2479e0 fix: cap complete peer events at four MiB
c83fec6 fix: escape systemd paths and request network target
aeddfc1 fix: stage replacement binary before stopping daemon
10acfc9 fix: identify hosted nodes on same-named computers
d9c6b57 fix: explain expired canvas authentication
ff61980 test: show mismatched remote wire errors on nodes
ce9f311 fix: preserve outgoing wires when moving nodes
97534b4 fix: keep secret fields out of API responses and events
971affa fix: surface recovered store warnings on the canvas
656a48d fix: serve an authenticated page while waiting for Tailscale
cbbf8f4 fix: report Tailscale outages and recovery on canvas
3e57182 fix: verify daemon PID before exposing the browser token
b3ec3b9 fix: print canvas URL when browser launcher exits unsuccessfully
f3d3040 feat: download and verify releases with agenttree update
168e52c test: require opt-in before changing Windows autostart settings
1bd0c9b fix: include line delimiters in the event size limit
f716705 fix: redact secret defaults and support clearing saved values
c4a5b57 test: cover move rollback and offline dependents
69a863e fix: retain remote secret presence through mesh snapshots and cache
24a8ab8 fix: hide the browser launcher console on Windows
2888185 fix: preserve owner labels and avoid overlapping connection notices
315c7c5 fix: reset PID file permissions when replacing stale staging files
b78d030 test: assert the remote wire mismatch explanation
4e15703 fix: preserve numeric and boolean secret field values
```
