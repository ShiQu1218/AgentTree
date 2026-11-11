# Task 04: stopped for a required message contract change

**Required change:** distinguish the message discriminator from the node type
definition. The brief requires both `{agenttree: 1, type, ...}` and an
`init`/`update` payload containing `{node, type, state, offline, theme}`. The
same top-level `type` property cannot contain both `"init"`/`"update"` and a
node type object. Please approve one explicit wire shape, for example:

```json
{"agenttree":1,"type":"init","node":{},"nodeType":{},"state":{},"offline":false,"theme":"light"}
```

This proposed `nodeType` rename is **not implemented**. Per the run
instructions, work stopped instead of silently changing the task's message contract
or introducing a nested payload. No production changes remain.

## Spike S2

Passed on Windows in Playwright Chromium. A throwaway Vite page mounted a
React Flow node containing an iframe with `sandbox="allow-scripts"` and an
inline `srcDoc` document. The frame rendered, sent `ready` to the parent, and
changed its text after the parent's reply using target origin `"*"`.

The test selected the node, dragged it by its header, panned the canvas, and
clicked Zoom In. The frame retained its text and the parent counted exactly
one `ready` message. The first test run timed out because the test requested
the case-sensitive label `zoom in` instead of `Zoom In`; correcting the
selector produced a pass. This was a test selector error, not a failed spike.

The spike did not exercise dragging across the iframe's surface or a wire
connection. The production implementation would still need to disable frame
pointer events while any node drag, pane drag, or connection is in progress.
The throwaway page and test were removed.

## CSP

No plugin UI route or production CSP change was shipped. The brief's proposed
plugin response CSP remains:

```text
sandbox allow-scripts; default-src 'self' 'unsafe-inline' data: blob:; connect-src 'none'; frame-ancestors 'self'
```

- `sandbox allow-scripts`: permits plugin scripts but keeps an opaque origin,
  including when the document is opened directly; no `allow-same-origin`.
- `default-src 'self' 'unsafe-inline' data: blob:`: the requested default
  resource policy for packaged assets and inline/data/blob content.
- `connect-src 'none'`: blocks fetch, XHR, WebSocket, and similar connections.
- `frame-ancestors 'self'`: limits embedding to the same origin.

The canvas CSP remains exactly:

```text
default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; frame-ancestors 'none'
```

It restricts resources to the canvas origin, permits the graph library's
inline positioning styles and data images, and prohibits embedding the
canvas. Once the message contract is settled, the brief also requires adding
`frame-src 'self'` to allow the plugin frames.

## Verification

- `cd web; npm ci`: passed, 68 packages installed, zero vulnerabilities.
- `cd web; $env:E2E_PORT='4188'; npx playwright test spike.spec.ts`: passed,
  one Chromium test, after fixing the test selector.
- Baseline after removing partial implementation: `gofmt -l .` returned no
  files; `go vet ./...` and `go test -race ./...` passed.
- `go build ./...` passed for `GOOS=linux GOARCH=amd64`,
  `GOOS=linux GOARCH=arm64`, and `GOOS=windows GOARCH=amd64`.
- `cd web; npm run typecheck; npm test; npm run build`: passed; all 22 unit
  tests passed. These checks cover the unchanged application, not task 04.
- `cd web; $env:E2E_PORT='4188'; npx playwright test`: passed, all 20 baseline
  Chromium e2e tests. No other worktree's dev server was reused.
- Initial implementation tests were written and run before implementation;
  they failed as expected for the absent UI route and unsupported `ui`
  manifest field. Partial implementation and these tests were removed when
  the message collision was identified. An intermediate Windows symlink test
  also revealed missing symlink privileges; this is not evidence of a
  sandbox failure or successful symlink protection.

An independent second agent reviewed the task's message format and confirmed
the top-level collision and the need to stop under the run instructions.
That review did not validate implementation security or change the contract.

## Not verified and shortcuts

The feature is not complete. No production path isolation, peer forwarding,
manifest UI validation, secret filtering, PATCH/call bridge, iframe attack
tests, resize behavior, or final security review of an implementation was
completed. The spike uses `srcDoc` instead of the authenticated plugin route;
it proves React Flow/iframe lifecycle compatibility only. No production
shortcut or dependency was introduced.

Linux runtime is unverified because no Linux machine is available. No
installation, default-port daemon, push, merge, rebase, branch switch, global
configuration, or service change was performed.

## Commit

`docs: report plugin UI spike and blocking message contract collision`
(this report only; the commit hash is included in the handoff response).
