# 07 — Tunnels (spike S3)

**Goal:** an offer containing `{"$tunnel": "http://127.0.0.1:1234/v1"}` reaches
a node on another machine as a URL that works there, while the engine stays
bound to loopback. **Security task, hard:** this forwards HTTP between
machines; a mistake exposes local services.

**Read first:** handoff `README.md` section 4; spec section 5 ("Tunnels");
`internal/resolve/engine.go` (`Delivery`, `SetDeliver`); `internal/mesh/mesh.go`
(`Forward`); RaspAgent `internal/hub/modelproxy/proxy.go` and
`internal/agent/session/proxy.go`.

## Design (decided — do not redesign)

```text
agent on A ──> http://127.0.0.1:<A's port>/t/<consumer id>/v1/...      (A's loopback listener)
   A daemon ──> http://<B tailnet>:7717/api/v1/local/tunnel/<provider id>/v1/...   (auth: same Tailscale user)
   B daemon ──> http://127.0.0.1:1234/v1/...                            (plain loopback)
```

- **Provider side (B).** When B's engine publishes a state, every `$tunnel`
  object in it is registered: `provider id` = 32 random hex chars, mapped to
  the target URL, kept while that node still publishes it. The published offer
  carries `{"$tunnel": {"machine": "nB", "id": "<provider id>"}}` instead of the
  URL — **the loopback URL never leaves the machine.** Do this in one place:
  wrap the publishing step in `internal/resolve/engine.go` with a hook
  `Options.Publish func(nodeID string, outputs map[string]Output) map[string]Output`
  (approved contract addition; test it there).
  Targets must be `http://127.0.0.1:<port>` or `http://localhost:<port>`; anything else is dropped with a node log line.
- **Consumer side.** `Deliver` replaces the `$tunnel` object:
  - provider is this machine → the plain URL (look the id up locally);
  - provider is another machine → `http://127.0.0.1:<loopback port>/t/<consumer id>` where `consumer id` is 32 random hex chars mapped to `{machine, provider id}`, kept while the wire exists (reconcile against `Store.List()` on each call; drop ids whose wire is gone).
- **`/t/<consumer id>/...` on loopback is the one route that does not need the
  token cookie**: the agent program cannot send it. The unguessable id is the
  credential, exactly like a wire. Mount it before the auth middleware, loopback
  listener only, `Host` check still applied. It must not be reachable on the tailnet listener.
- Proxying: `httputil.ReverseProxy`, `FlushInterval: -1` so streamed tokens
  pass through, WebSocket upgrade supported, hop-by-hop and `Cookie` /
  `Authorization`-for-AgentTree headers not forwarded to the peer daemon's auth
  layer in a way that confuses it (the engine's own `Authorization` header must
  still reach the engine — carry it through).
- No request body or response size limit (model traffic), but a 30 s dial and
  response-header timeout.

## Spike first

Two daemons in one test process (pattern: `internal/daemon/wires_test.go`), a
fake engine that writes one SSE token every 50 ms. Pass: the consumer receives
tokens as they are produced (assert on arrival times, not only content). If it
fails, stop and report.

## Tests

- Same-machine delivery gives the plain URL. Cross-machine delivery works for a normal request, a streamed one and a WebSocket echo.
- Unknown or revoked consumer id → 404; id stops working when the wire is deleted and when the engine switches off.
- `/t/` is 404 on the tailnet listener; `/api/v1/local/tunnel/` rejects a foreign Tailscale user and loopback callers without the token.
- A provider id cannot be used to reach another port or host (`/..`, absolute-URL request lines, `Host` tricks).
- A `$tunnel` to a non-loopback target is not published.
- The published offer seen by a peer contains no `127.0.0.1` URL.

## Report must include

The spike timing numbers, and a short threat list: who can call each new route and what they can reach.
