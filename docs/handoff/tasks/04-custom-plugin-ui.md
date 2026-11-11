# 04 — Custom plugin UI (spike S2)

**Goal:** a plugin folder with `ui/index.html` draws its own node body inside a
sandboxed iframe. **Security task:** the iframe runs third-party script and
must not be able to reach the API, the token cookie or the canvas page.

**Needs:** 01. **Read first:** handoff `README.md` sections 5–6; spec "Node UI"
and section 9.

## Spike first (stop and report if it fails)

Throwaway page: a React Flow node containing
`<iframe sandbox="allow-scripts" src=...>`. Pass: it renders, exchanges
`postMessage` both ways, and survives pan, zoom, node drag and selection
without reloading. Note what breaks (pointer events over the iframe during a
drag is the usual one; the fix is `pointer-events: none` on the iframe while
any drag or connection is in progress).

## Build

1. **Serving.** `GET /api/v1/m/{machine}/plugins/{plugin}/ui/{path...}` serves
   files from `<data>/plugins/<plugin>/ui/` only: use `os.Root` (or
   `http.FS(os.DirFS(...))` plus a check) so `..` and symlinks cannot leave the
   folder. Response headers on every file:
   `Content-Security-Policy: sandbox allow-scripts; default-src 'self' 'unsafe-inline' data: blob:; connect-src 'none'; frame-ancestors 'self'`,
   `X-Content-Type-Options: nosniff`, `Cross-Origin-Resource-Policy: same-origin`.
   The `sandbox` CSP directive gives the document an opaque origin even if it is
   opened directly, so it never sees the cookie as same-origin script.
   The canvas page's own CSP in `internal/server/server.go` needs `frame-src 'self'`.
2. **Manifest.** A node may set `ui: true`; task 01's loader rejects it when
   `ui/index.html` is missing. The type gets `Face: "plugin-ui"` (set by the
   loader, still forbidden in YAML).
3. **Canvas face** `web/src/nodes/PluginFrame.tsx`, registered as `plugin-ui`:
   iframe with `sandbox="allow-scripts"` (never `allow-same-origin`), fixed
   default size, resizable by the plugin within 120–800 px.
   Messages, all `{agenttree: 1, type, ...}`:
   - canvas → frame: `init {node, nodeType, state, offline, theme}` (`nodeType` is the node's type object; the top-level `type` is the message kind), then `update` with the same shape whenever one changes.
   - frame → canvas: `ready`, `setField {name, value}`, `call {requestId, name, args}` (answered with `result {requestId, ok, value|error}`), `resize {width, height}`.
   Accept a message only when `event.source === iframe.contentWindow`; validate
   every field; ignore the rest. Post to the frame with target origin `"*"`
   (an opaque origin cannot be named) and send nothing secret: no token, no
   other node's data, no secret field values.
4. A sample plugin under `examples/plugins/hello-ui/` used by the tests.

## Tests

- Go: path traversal (`..`, encoded, absolute, symlink out) → 404; headers present; forwarding to a peer works.
- e2e: the sample renders; a field set from the frame sends one PATCH; `call` round-trips; a message from another window is ignored; pan/zoom does not reload the frame (count `ready` messages).
- e2e: script inside the frame cannot `fetch("/api/v1/machines")` (blocked by `connect-src`) and cannot read `parent.document` (throws).

## Report must include

The spike result, and the exact CSP you ended with and why each part is there.
