# Task 04: sandboxed custom plugin UI

Completed after the owner approved `nodeType` for the node type object.
The top-level `type` remains the message kind. The one authorized
`git merge main` completed without conflicts; no other merge was performed.

## What works

- A manifest node with `ui: true` receives `face: plugin-ui`; missing,
  directory, or escaping `ui/index.html` is rejected. YAML still cannot set
  `face`, and ordinary manifest nodes retain their existing behavior.
- Authenticated local and `/m/{machine}/plugins/{plugin}/ui/{path...}` routes
  serve regular files under the plugin's UI root. Layered `os.Root` opens
  also constrain linked plugin/UI directories. Invalid paths return 404
  before ServeMux can redirect them onto a different route.
- Peer forwarding preserves nested assets, escaped filenames and queries,
  and strips browser credentials using the existing forwarding/auth path.
- The iframe uses only `sandbox="allow-scripts"`, starts at 240 x 180 px,
  and clamps requested dimensions to 120-800 px. It disables pointer events
  during node drag, pane drag, and wire connection, without reloading.
- `ready` receives `init`; node, nodeType, state, offline, and system-theme
  changes receive `update`. The bridge validates the actual source window,
  protocol version, message kind and payload fields.
- Only declared public field values are sent. Secret defaults/options are
  removed from the node type too. No machine object, token, or another node's
  data is sent. Node input references remain part of the node shape.
- Valid field writes use the existing PATCH action. Calls use the existing
  node action API and return request-correlated success/error results.
  Pending request IDs are deduplicated; a 16-call limit returns a busy error.
  Offline nodes reject writes and return an error for calls.
- `examples/plugins/hello-ui` demonstrates the bridge with English and
  Traditional Chinese labels. The face title and bridge errors use i18n.

Only the manifest loader changed in `internal/plugin`; the host/runtime
contracts were preserved for tasks 02 and 05. No dependency was added.

## Spike S2

The original throwaway React Flow/`srcDoc` spike passed on Windows Chromium:
rendering, bidirectional postMessage, node selection/drag, pan and zoom all
retained the frame, with exactly one `ready` message. Those throwaway files
were removed. Its first test had a case-sensitive Zoom In selector error,
which was corrected before the spike passed.

The retained e2e now uses a `src` URL, the actual sample HTML, and the plugin
CSP. It additionally verifies connection dragging and pointer-events
suppression for each interaction, then checks the frame still has exactly
one `ready`. This covers the lifecycle behavior the original spike did not.

## Exact CSP and security notes

Every plugin UI file response uses:

```text
sandbox allow-scripts; default-src 'self' 'unsafe-inline' data: blob:; connect-src 'none'; frame-ancestors 'self'
```

- `sandbox allow-scripts` allows plugin code while retaining an opaque origin;
  there is never `allow-same-origin`. The response policy also applies when
  UI HTML is opened directly, without an iframe sandbox attribute.
- `default-src 'self' 'unsafe-inline' data: blob:` is the resource policy
  specified by the brief, permitting same-origin and inline/data/blob content.
- `connect-src 'none'` blocks fetch/XHR/WebSocket and similar connections.
- `frame-ancestors 'self'` restricts embedding to this origin.

Additional headers are `X-Content-Type-Options: nosniff`,
`Cross-Origin-Resource-Policy: same-origin`, `Referrer-Policy: no-referrer`,
and `Cache-Control: no-store`.

The canvas CSP is:

```text
default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; frame-src 'self'; frame-ancestors 'none'
```

Resources stay on the canvas origin; inline styles support React Flow's node
positioning, data images remain supported, `frame-src 'self'` permits plugin
frames, and `frame-ancestors 'none'` prohibits embedding the canvas itself.

Opaque-origin frames require postMessage target origin `"*"`; the receiver
checks `event.source === iframe.contentWindow` instead of trusting an origin
string or node IDs supplied by the plugin. Tests verify foreign parent and
sibling-window messages cannot trigger writes or calls.

The browser tests confirm a `connect-src` policy violation for API fetch,
blocked parent DOM access and cookie reads, and blocked fetch/cookie reads
on direct navigation. **This is not a universal network sandbox:** the
specified default-src still permits attempts at resource-type GET requests
through img/script/frame. Opaque-origin same-origin-policy rules and existing
HTTP authentication remain necessary; do not interpret connect-src as a ban
on every possible HTTP request. Own-node outputs and call replies are the
plugin's runtime data; the bridge does not inspect arbitrary runtime JSON
for credentials a backend deliberately publishes.

An independent second agent reviewed the implementation and tests, then
reviewed the fixes. It found no remaining concrete blocking issue. Its
pending-call error and hidden-Windows-process findings were addressed.

## Verification

Tests were written and run before implementation; they failed for the missing
route/options, unsupported manifest `ui`, and missing message helper.
Final checks on Windows:

| Command | Result |
| --- | --- |
| `cd web; npm ci` (initial run, node_modules was absent) | Passed; zero vulnerabilities |
| `gofmt -l .` | Passed; no files listed |
| `go vet ./...` | Passed |
| `go test -race ./...` | Passed; one Windows symlink test skipped as noted below |
| `GOOS=linux GOARCH=amd64 go build ./...` | Passed |
| `GOOS=linux GOARCH=arm64 go build ./...` | Passed |
| `GOOS=windows GOARCH=amd64 go build ./...` | Passed |
| `cd web; npm run typecheck` | Passed |
| `cd web; npm test` | Passed; 26 tests |
| `cd web; npm run build` | Passed |
| `cd web; $env:E2E_PORT='4188'; npx playwright test` | Passed; 36 Chromium tests, including 7 plugin UI tests |
| `git diff --check` | Passed |

The GOOS/GOARCH assignments above were made with process-local PowerShell
environment variables. No default-port daemon was launched.

Go tests cover plain/encoded traversal, absolute and Windows paths, missing
files, headers, auth middleware, canvas CSP, peer forwarding, and directory
link escapes at the file-tree, UI-directory and plugin-directory levels.
Windows uses junctions when symlink creation lacks privileges, with the
helper process hidden through `proc.HideWindow`.

## Unverified behavior and shortcuts

- Linux runtime is unverified: no Linux host was available. Both required
  Linux architectures cross-build successfully.
- `TestUIIndexCannotEscape` requires a real file symlink and is skipped on
  this Windows machine because the process lacks symlink privileges.
  Directory junction escape tests do run and pass. The file-symlink test
  remains available for privileged Windows or Linux execution.
- Browser tests use mock SSE/API responses and sample HTML with the CSP read
  directly from the Go source; Go routes/auth are separately exercised with
  httptest. A real daemon/Tailscale-peer/browser session was not run.
- The sample is self-contained inline HTML/CSS/JS. Echo shows the call bridge;
  it does not ship a backend. Without an echo-capable backend, the sample
  displays the node action API's error. The e2e supplies the action reply.
- Firefox, WebKit, and external module/subresource packaging are unverified.
- No installation, push, rebase, branch switch, global configuration, service,
  or sibling-worktree changes were performed. The only merge was authorized.

## Commits

- `1a32a04` — original spike/blocking-contract report (superseded here).
- `99449f8` — authorized merge of main, including corrected brief and task 03.
- `feat: sandbox custom plugin node interfaces` — implementation, tests, sample,
  and this updated report; its hash is listed in the final handoff response.
