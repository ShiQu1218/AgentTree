# Hello UI

This self-contained sample opts into the sandboxed node face with `ui: true`.
Its Save button sends a declared field change; Echo demonstrates a correlated
node call. An echo-capable backend is not included: without one, the sample
displays the action API's error. Browser tests supply a mock echo reply.

The parent sends `{agenttree: 1, type: "init" | "update", node, nodeType,
state, offline, theme}`. The UI announces `ready`, sends `setField` or `call`,
and can request `resize {width, height}` (clamped to 120-800 px).
Calls receive `result {requestId, ok, value | error}`.

Only messages from the frame's own contentWindow are accepted by the canvas.
The sample likewise accepts parent messages only. Never add
`allow-same-origin` to the iframe sandbox. Secret fields/defaults and the API
token are not delivered to the UI; network fetches are blocked by CSP.
