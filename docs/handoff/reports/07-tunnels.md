# Task 07 report

## Result

Implemented the approved `resolve.Options.Publish` hook for both Resolve and
Emit, including cleanup on node deletion. Tunnel markers are recursively
rewritten in objects and arrays without converting JSON numbers to floats.
Local targets never enter published states: peers receive only a machine ID
and a random 128-bit provider ID. Invalid targets are removed and logged with
the publishing node ID.

Same-machine delivery returns the original URL. Remote delivery returns a
loopback consumer URL. Normal HTTP, query strings, 128 KiB request/response
bodies, SSE and WebSocket upgrades work through two actual daemons. Both proxy
hops use 30-second dial/response-header timeouts and immediate flushing, with
no model body-size limit. localhost is pinned to IPv4/IPv6 loopback without DNS.

Removing a wire revokes its consumer ID and cancels active SSE/WebSocket
connections. Historical store events are retained so quickly reconnecting a
wire cannot revive its old ID. Losing store events revokes all consumer IDs.
Stopping a provider, replacing its target, deleting its node, or shutting down
the daemon cancels its old capabilities.

## Spike S3

Before implementation, a temporary test ran two daemon.Run instances in one
process with fake Tailscale identities and a fake engine producing six tokens
50 ms apart. It used ephemeral loopback ports and a nondefault test peer port.
The temporary spike modifications were removed after passing.

Token arrival times: **52.0104, 102.6689, 152.9992, 203.5250, 253.8763,
304.2365 ms**. The assertion checked each arrival against its production time
plus 100 ms; receiving the whole response at once would fail.

The retained two-daemon integration test also passed, including under the race
detector. One run measured **50.1838, 100.4651, 151.1549, 201.6534, 252.3184,
302.5769 ms**. It checks each arrival against production time plus 150 ms.

## Threat boundaries

| Route | Who may call it | Reach |
| --- | --- | --- |
| Loopback `/t/<consumer-id>/...` | A local caller possessing the random consumer ID; no AgentTree token required; Host and Origin checked | Only that wire's registered remote provider and its base-path descendants |
| Tailnet `/t/...` | Nobody | 404 after ordinary authentication; not mounted as a tunnel |
| `/api/v1/local/tunnel/<provider-id>/...` | Same-user Tailscale peers, or loopback callers with the normal AgentTree token | Only the active registered loopback target and its base-path descendants |

Foreign Tailscale users and unauthenticated loopback callers cannot use the
provider route. Absolute request targets, dot-segment traversal, encoded
traversal and backslashes are rejected; neither Host nor a path can choose
another upstream host or port. Excessively nested escapes are rejected with
bounded decoding work.

AgentTree cookies and its own Bearer token are stripped. Engine Authorization
travels in a private inter-daemon header, restored only after provider-route
authentication. Supplied private headers are overwritten at the consumer.
Responses cannot set cookies on the daemon origin and receive CSP sandbox,
no-referrer, nosniff and no-store headers.

An independent security agent reviewed the implementation and the fixes for
credential leakage, same-origin HTML, active-connection revocation and rapid
wire reconnection. Its final review found no remaining required fix.

## Verification

All commands ran inside this worktree. No installer, default-port daemon,
global configuration, service, push, merge, rebase or branch switch was used.

| Command | Result |
| --- | --- |
| `gofmt -l .` | No files listed |
| `go vet ./...` | Passed |
| `go test -race ./...` | Passed |
| `go test -race ./internal/tunnel ./internal/daemon -count=3` | Passed; includes rapid reconnect and subscription overflow |
| `GOOS=linux GOARCH=arm64 go build ./...` | Passed |
| `GOOS=linux GOARCH=amd64 go build ./...` | Passed |
| `GOOS=windows GOARCH=amd64 go build ./...` | Passed |
| `npm ci` in web | Passed; node_modules was initially absent |
| `npm run typecheck` in web | Passed |
| `npm test` in web | 22 tests passed |
| `npm run build` in web | Passed |
| `E2E_PORT=4183 CI=1 npx playwright test` in web | 20 tests passed; server reuse disabled |
| `git diff --check` | Passed |

The environment-variable commands above use shell-neutral notation; the actual
Windows run used process-local PowerShell `$env:` assignments.

## Shortcuts and unverified work

No production feature was deferred and no dependency was added. The throwaway
spike was replaced by retained integration coverage. The WebSocket test uses a
minimal hand-written handshake and masked echo frame rather than adding a
WebSocket dependency; it is not an exhaustive protocol conformance test.

Not verified: real Tailscale devices, Linux execution, real model servers,
browser enforcement of the proxy CSP, or a 30-second wall-clock timeout test.
Linux targets were cross-compiled; network identity used the existing fake
Tailscale source. A leaked consumer URL remains a credential until revocation,
as required by the design. Same-machine URLs remain direct local engine URLs.
