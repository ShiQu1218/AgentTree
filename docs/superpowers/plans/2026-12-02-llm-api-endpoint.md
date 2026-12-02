# LLM API Endpoint Node Implementation Plan (v2 — Post-Adversarial Review)

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add a built-in `llm-api` node to AgentTree so wiring any local or remote LLM node into it exposes a secure, stable, Bearer-key-protected OpenAI-compatible HTTP API (supporting Tailscale + Tailscale Serve HTTPS, Wi-Fi/LAN, Cloudflare Tunnel HTTPS, and Local modes) with an opt-in QR code for mobile apps.

**Architecture:** A new `internal/llmapi` Go package manages per-node isolated HTTP listeners, persistent `0600` API keys in `DataDir/llm-api-keys.json`, loopback-only control enforcement via `graph.Field.LoopbackOnly` and `auth.IsLoopbackContext`, smart network endpoint discovery (default-route UDP probe + virtual NIC filtering), and an OpenAI-compatible reverse proxy over AgentTree's existing local and tunnelled `llm` offers. Each `llm-api` node runs on its own configurable port (`1024–65535`, avoiding daemon ports) completely isolated from AgentTree's `:7717` control plane. The React frontend provides a compact `LlmApiFace` card with copyable endpoint/key, inline confirm regeneration, wired model badges with `default` selection, HTTPS setup hints, and a collapsed-by-default dual-mode inline SVG QR code.

**Tech Stack:** Go 1.27 (`net/http`, `net/http/httputil`, `crypto/rand`, `crypto/subtle`, `mime`), React 19 + TypeScript 5.9 (`@xyflow/react`, `qrcode` for pure inline SVG QR generation), Vitest, Go `testing` with `-race`.

**Spec:** User requirements + two-round adversarial security, stability, and mobile UX review (consensus verdict: `APPROVE WITH REQUIRED MODIFICATIONS`, all S1–S5, B1–B5, U1–U6, and R1–R6 incorporated below).

## Global Constraints

- All code identifiers, comments, string literals, commit messages, and in-code documentation must be in English.
- Preserve AgentTree's security model:
  - Main control plane (`:7717`) and loopback-only `/t/` boundary remain untouched.
  - All exposure-controlling fields on `llm-api` (`enabled`, `access`, `port`, `publicUrl`, `allowCors`) are strictly **loopback-only** (`Field.LoopbackOnly: true`, never bypassed by `AllowRemotePluginInstall`). Remote peers may only wire/unwire `llm` inputs and pick `defaultModel`.
  - API keys are never published in `State.Outputs`, never returned to remote peers in `Call("info")` (omitted when `!auth.IsLoopbackContext(ctx)`), and `Call("regenerate")` is strictly loopback-only.
  - External callers authenticate exclusively to the `llm-api` node's own listener using its per-node 256-bit Bearer API key, which is stripped before forwarding upstream.
- Keep strict CSP compatibility (`default-src 'self'`, no inline scripts, no `dangerouslySetInnerHTML`); render QR codes as pure React `<svg>` elements.
- Support Windows and Linux (`GOOS=windows`, `GOOS=linux` amd64/arm64).
- All user-visible UI strings must have both English and Traditional Chinese (`zh-Hant`) translations in `web/src/i18n.ts`.
- Verification must pass: `gofmt -l .`, `git diff --check`, `go vet ./...`, `go test -race ./...`, cross-platform Go builds, and in `web/`: `npm run typecheck`, `npm test`, `npm run build`.

## Review Focus

1. **Loopback-only exposure boundary & zero key exfiltration:** Remote peers (Tailscale or Cloudflare) cannot enable `llm-api`, change `access`/`port`/`publicUrl`/`allowCors`, call `regenerate`, or read `apiKey` from `info`; `allowCors` defaults to `false` and Host header checks allow Tailscale Serve / Cloudflare `publicUrl` / dynamic LAN IPs without DNS rebinding. (Pinned in Task 1, Task 2 & Task 4)
2. **Long-running remote LLM prefill & unbuffered SSE streaming:** Tunnelled LLM requests over `mesh` and `tunnel` use a 10-minute `ResponseHeaderTimeout` (with pooled `mesh.tunnelTransport` keeping Keep-Alive intact) and `llmapi` uses a dedicated `Proxy: nil` transport, flushing SSE chunks immediately with no system-proxy hijacking. (Pinned in Task 3 & Task 5)
3. **Immediate mid-stream cancellation & zero-block shutdown:** Unwiring a local or remote LLM, disabling `enabled`, regenerating the API key, or shutting down the daemon immediately cancels in-flight SSE streams via `connCtx`/`keyCtx`/`wireCtx` without blocking single-threaded `Resolve()` or leaking goroutines. (Pinned in Task 2, Task 3 & Task 5)
4. **Stable multi-LLM routing (including duplicate Strata `"strata"` models) & safe request rewriting:** Duplicate model IDs are stably disambiguated across all wired backends (including offline ones), `model: "default"` rewrites JSON with proper `Content-Length` update, `MaxBytesReader` returns OpenAI `413` above 16 MiB, `safePath` + OpenAI route/method allowlists prevent local path traversal/SSRF, and `401` rate limiting keys by `CF-Connecting-IP` / `Tailscale-User-Login` when behind a local reverse proxy to prevent self-DoS. (Pinned in Task 3)
5. **Mobile HTTPS & real-world LAN/QR ergonomics:** `tailnet` mode binds both `<tailnetIP>:<port>` and `127.0.0.1:<port>` (with rollback on partial bind failure) so `tailscale serve` provides instant iOS/Android-trusted HTTPS; `lan` mode prioritizes the real outbound NIC via UDP default-route probe and filters Docker/WSL2/Hyper-V virtual NICs; QR code defaults to collapsed with dual mode (App Pairing JSON vs URL Only). (Pinned in Task 2 & Task 6)

---

### Task 1: `LoopbackOnly` Field Enforcement, `auth.IsLoopbackContext`, Built-in `llm-api` Type, and Atomic `KeyStore`

**Files:**
- Modify: `internal/auth/auth.go` (add `IsLoopbackContext(ctx context.Context) bool`)
- Modify: `internal/graph/types.go` (add `LoopbackOnly bool` to `Field`; add `"llm-api"` to `Builtins()`)
- Modify: `internal/server/local.go` (enforce `LoopbackOnly` fields in `createNode` and `patchNode` strictly via `auth.IsLoopback(r)`)
- Modify: `internal/server/local_fields_test.go` (test `LoopbackOnly` rejection even when `AllowRemotePluginInstall` is true)
- Modify: `internal/resolve/registry.go` (add placeholder runtime for `"llm-api"` in `RegisterBuiltins`)
- Create: `internal/llmapi/keys.go`
- Create: `internal/llmapi/keys_test.go`

**Interfaces:**
- Consumes: `internal/auth` (`modeKey{}`), `internal/graph` (`Type`, `Port`, `Field`), `internal/server` (`createNode`, `patchNode`)
- Produces:
  - `auth.IsLoopbackContext(ctx context.Context) bool`
  - `graph.Field.LoopbackOnly bool` (`json:"loopbackOnly,omitempty"`)
  - Built-in `"llm-api"` type (`Face: "llm-api"`, inputs: `host`, `llm` (`Many: true`); fields:
    - `enabled` (toggle, default `false`, `LoopbackOnly: true`)
    - `access` (select, default `"tailnet"`, options `["tailnet", "lan", "cloudflare", "local"]`, `LoopbackOnly: true`)
    - `port` (number, default `7720`, `LoopbackOnly: true`)
    - `publicUrl` (text, default `""`, `LoopbackOnly: true`)
    - `allowCors` (toggle, default `false`, `LoopbackOnly: true`)
    - `defaultModel` (text, default `""`, `LoopbackOnly: false` — remote peers can switch default wired model)
  )
  - `llmapi.KeyStore` with `LoadKeys(dir string) (*KeyStore, error)`, `Ensure(nodeID string) (string, error)`, `Regenerate(nodeID string) (string, error)`, `Delete(nodeID string) error`, `Verify(nodeID, token string) bool`.

- [ ] **Step 1: Write failing tests for `IsLoopbackContext`, `LoopbackOnly` enforcement, built-in type, and `KeyStore`**

In `internal/server/local_fields_test.go`:
- Add test confirming a remote peer cannot create or patch a `LoopbackOnly` field (e.g., `llm-api`'s `enabled`, `access`, `port`, `publicUrl`, `allowCors`) even when `AllowRemotePluginInstall: true`, receiving `403`, while loopback succeeds and remote peer CAN patch non-`LoopbackOnly` fields (`defaultModel`) and wire `llm` inputs.

In `internal/llmapi/keys_test.go`:
- `TestBuiltinType`: asserts `graph.Builtins().Type("llm-api")` exists, `Face == "llm-api"`, `enabled` defaults to `false`, `allowCors` defaults to `false`, `enabled`/`access`/`port`/`publicUrl`/`allowCors` have `LoopbackOnly == true`, `defaultModel` has `LoopbackOnly == false`, and `graph.ValidateType(t) == nil`.
- `TestKeyStorePersistenceAtomicAndPermissions`: tests `Ensure`, reload, `Verify`, `Regenerate` (old fails, new passes), `Delete`, and on non-Windows verifies `0600` file permissions and refuses world/group-readable key file.

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/server/... ./internal/llmapi/...`
Expected: FAIL.

- [ ] **Step 3: Implement `auth.IsLoopbackContext`, `Field.LoopbackOnly`, server enforcement, and `KeyStore`**

- In `internal/auth/auth.go`: implement `IsLoopbackContext(ctx context.Context) bool` reading `modeKey{}` and have `IsLoopback(r)` call `IsLoopbackContext(r.Context())`.
- In `internal/graph/types.go`: add `LoopbackOnly bool` (`json:"loopbackOnly,omitempty"`) and register `"llm-api"` in `Builtins()`.
- In `internal/server/local.go`: add `refuseLoopbackOnlyFields` in `createNode` and `patchNode` returning `403` (`"loopback_only"`) whenever `!auth.IsLoopback(r)` and any `LoopbackOnly` field is present in the request (independent of `AllowRemotePluginInstall`).
- In `internal/resolve/registry.go`: add no-op placeholder for `"llm-api"` in `RegisterBuiltins`.
- In `internal/llmapi/keys.go`: implement `KeyStore` using `crypto/rand` (`"at_" + 64 hex chars`), `os.CreateTemp` + `Chmod(0o600)` + `Sync()` + `Close()` + `os.Rename`, non-Windows permission check on load (`mode.Perm()&0o077 != 0`), and `subtle.ConstantTimeCompare` in `Verify`.

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test -race ./internal/auth/... ./internal/graph/... ./internal/server/... ./internal/resolve/... ./internal/llmapi/...`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/auth/auth.go internal/graph/types.go internal/server/local.go internal/server/local_fields_test.go internal/resolve/registry.go internal/llmapi/keys.go internal/llmapi/keys_test.go
git commit -m "feat(llmapi): add loopback-only field enforcement, llm-api type, and atomic key store"
```

---

### Task 2: Network Discovery, Host Allowlist, Stable Model IDs, and Multi-Listener Lifecycle

**Files:**
- Create: `internal/llmapi/network.go`
- Create: `internal/llmapi/manager.go`
- Create: `internal/llmapi/manager_test.go`

**Interfaces:**
- Consumes: `llmapi.KeyStore`, `auth.IsLoopbackContext`, `resolve.Registry`, `resolve.Engine`, `resolve.Request`, `resolve.Result`, `graph.Node`
- Produces:
  - `type Endpoint struct { Mode string \`json:"mode"\`; Label string \`json:"label"\`; URL string \`json:"url"\`; HTTPS bool \`json:"https"\` }`
  - `type ModelInfo struct { ID string \`json:"id"\`; UpstreamModel string \`json:"upstreamModel"\`; Source string \`json:"source"\`; Online bool \`json:"online"\`; Default bool \`json:"default"\` }`
  - `type NodeInfo struct { Running bool \`json:"running"\`; Enabled bool \`json:"enabled"\`; Access string \`json:"access"\`; ListenAddrs []string \`json:"listenAddrs"\`; Port int \`json:"port"\`; APIKey string \`json:"apiKey,omitempty"\`; APIKeyRestricted bool \`json:"apiKeyRestricted,omitempty"\`; Endpoints []Endpoint \`json:"endpoints"\`; PrimaryURL string \`json:"primaryUrl"\`; CloudflaredCmd string \`json:"cloudflaredCmd,omitempty"\`; TailscaleServeCmd string \`json:"tailscaleServeCmd,omitempty"\`; Models []ModelInfo \`json:"models"\`; Error string \`json:"error,omitempty"\` }`
  - `type Manager struct` with:
    - `New(ctx context.Context, dir string, reservedPorts []int, tailnetIP, tailnetDNS func() string) (*Manager, error)`
    - `Register(reg *resolve.Registry, engine *resolve.Engine) error`
    - `Resolve(ctx context.Context, r resolve.Request) (resolve.Result, error)`
    - `Call(ctx context.Context, node graph.Node, name string, args json.RawMessage) (json.RawMessage, error)` (`"info"` and `"regenerate"`)
    - `Remove(nodeID string)`
    - `NotifyNetworkChange()`
    - `Shutdown()` (closes all listeners and waits on `Manager.wg`)

- [ ] **Step 1: Write failing tests for URL validation, virtual NIC filtering, dual-listener rollback, stable model IDs, loopback-only Call, and clean shutdown**

In `internal/llmapi/manager_test.go`, write:
- `TestNormalizePublicURL`: accepts `https://llm.example.com` -> `https://llm.example.com/v1`, preserves `/v1`, trims trailing slashes, rejects `javascript:alert(1)`, `ftp://x`, userinfo, query/fragment, and empty host.
- `TestVirtualNICFilterAndDefaultRouteOrder`: verifies `filterAndSortLANIPs` drops `vEthernet`, `docker0`, `br-123`, `WSL`, `tailscale0`, `169.254.x.x`, `100.64.x.x` and places the default-route IP first ahead of lexicographically smaller IPs.
- `TestPortValidationAndReservedPorts`: rejects `port: 0`, `port: 80`, `port: 70000`, `port: 7717` (daemon loopback port), `port: 7718` (Cloudflare port) in production validation; verifies `allowEphemeralPort` works in tests.
- `TestDualListenerTailnetAndRollback`: in `tailnet` mode, verifies binding `<tailnetIP>:<port>` + `127.0.0.1:<port>` (using a shared port when ephemeral); forces second bind conflict and verifies the first listener is rolled back and closed with `StateError`.
- `TestStableModelDisambiguation`: wires two nodes both publishing `model: "strata"` -> assigned `"strata"` and `"strata@<shortNodeID>"`; marks first node offline -> verifies second node retains `"strata@<shortNodeID>"` (no ID drift!).
- `TestCallInfoAndRegenerateLoopbackRestriction`: calls `Call("info")` with non-loopback context -> asserts `APIKey == ""` and `APIKeyRestricted == true`; calls `Call("regenerate")` with non-loopback context -> asserts error; with loopback context -> asserts key returned and regenerated.
- `TestShutdownWaitsWithoutLeak`: starts listener, opens connection, calls `Shutdown()` -> completes promptly with zero goroutine/socket leaks.

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/llmapi/...`
Expected: FAIL.

- [ ] **Step 3: Implement `internal/llmapi/network.go`**

Implement:
- `normalizePublicURL(raw string) (string, error)`
- `defaultOutboundIPv4() string`: non-sending `net.Dial("udp4", "1.1.1.1:80")` extracting `LocalAddr().(*net.UDPAddr).IP` (returns `""` on offline hosts).
- `isVirtualInterface(name string) bool`: case-insensitive prefix/substring filter for `vethernet`, `wsl`, `docker`, `br-`, `virbr`, `vboxnet`, `vmnet`, `utun`, `tailscale`, `zt`.
- `lanIPv4s(excludeIP string) []string`: enumerates up non-loopback non-virtual IPv4 interfaces, excluding link-local and `100.64.0.0/10`, placing `defaultOutboundIPv4()` first if present.
- `buildEndpoints(...)` and `hostAllowed(r *http.Request, ...)` implementing R1:
  - Normalizes `r.Host` (lowercase, splits host/port).
  - `local`: `127.0.0.1:<port>`, `localhost:<port>`, `publicUrl` host.
  - `cloudflare`: `127.0.0.1:<port>`, `localhost:<port>`, `publicUrl` host (and returns clear 403 JSON explaining to set `Public URL` if `Host` is a Cloudflare tunnel hostname not yet entered in `publicUrl`).
  - `tailnet`: `127.0.0.1:<port>`, `localhost:<port>`, `<tailnetIP>:<port>`, any port on `<tailnetDNS>` (for `tailscale serve`), and `publicUrl` host.
  - `lan`: `127.0.0.1:<port>`, `localhost:<port>`, `<tailnetIP>:<port>`, `<tailnetDNS>`, `publicUrl` host, and dynamically cached (10s TTL) active non-loopback host IPv4s on `<port>`.

- [ ] **Step 4: Implement `internal/llmapi/manager.go`**

Implement `Manager`:
- Maintains `instances map[string]*instance`, `wg sync.WaitGroup`, `allowEphemeralPort bool` (test-only).
- Each `instance` manages `listeners []net.Listener`, `servers []*http.Server`, `connCtx`/`connCancel`, `keyCtx`/`keyCancel`, and `wires map[graph.Ref]*wiredBackend` (each carrying its own `ctx`/`cancel`, `apiBase`, `exposedID`, `upstreamModel`, `online`).
- Reconciling wires preserves `ctx`/`cancel` for unchanged active wires and immediately calls `cancel()` on any removed or newly offline wire (B3).
- Stable model IDs are assigned deterministically across ALL wired backends (online + offline) in wire order (R5).
- On port/mode/bind change: calls `connCancel()`, `srv.Close()` on every old server, and waits for `serveDone` (milliseconds, never blocks `Resolve()`), then binds new listeners with rollback on partial failure (B2, R4).
- All `http.Server` instances set `BaseContext` to `connCtx`, `ReadHeaderTimeout: 10 * time.Second`, `IdleTimeout: 60 * time.Second`, `MaxHeaderBytes: 1 << 20` (S4).
- `Call("info")` refreshes `lanIPv4s()` dynamically (U4) and strips `APIKey` unless `auth.IsLoopbackContext(ctx)` (S1).
- `Call("regenerate")` requires `auth.IsLoopbackContext(ctx)`, rotates key in `KeyStore`, cancels old `keyCtx`, and creates a fresh `keyCtx` (S1, B3).

- [ ] **Step 5: Run tests to verify they pass**

Run: `go test -race ./internal/llmapi/...`
Expected: PASS.

- [ ] **Step 6: Commit**

```bash
git add internal/llmapi/network.go internal/llmapi/manager.go internal/llmapi/manager_test.go
git commit -m "feat(llmapi): add network discovery, host allowlist, stable models, and lifecycle manager"
```

---

### Task 3: OpenAI-Compatible Proxy, Strict Validation, Rate Limiting, Streaming, and Mid-Stream Cancellation

**Files:**
- Modify: `internal/tunnel/tunnel.go` (export `SafePath` / `LocalURL` helpers or share equivalent validation, and raise `transport.ResponseHeaderTimeout` to `10 * time.Minute` while keeping 30s `DialContext`)
- Modify: `internal/mesh/mesh.go` (pre-build pooled `m.tunnelTransport` with `ResponseHeaderTimeout: 10*time.Minute + 10*time.Second` for `/api/v1/local/tunnel/` without per-request `Clone()`)
- Create: `internal/llmapi/proxy.go`
- Create: `internal/llmapi/proxy_test.go`

**Interfaces:**
- Consumes: `Manager` instance state (`wires`, `KeyStore.Verify`, `hostAllowed`, `connCtx`, `keyCtx`, `wire.ctx`)
- Produces:
  - `tunnel.SafePath(path string) bool`, `tunnel.LocalURL(raw string) *url.URL`
  - `mesh.Mesh.tunnelTransport` (pooled 10m response header timeout for tunnel routes)
  - `func (m *Manager) handler(nodeID string) http.Handler`

- [ ] **Step 1: Write failing tests for proxy security, routing, rewriting, streaming, and cancellation**

In `internal/llmapi/proxy_test.go`, write:
- `TestProxyHostAllowlistAndCORS`:
  - Rejects forged `Host: evil.attacker.com` with `403`.
  - When `allowCors: false`: `OPTIONS` does not return `Access-Control-Allow-Origin: *`.
  - When `allowCors: true`: `OPTIONS` returns `204` with `Access-Control-Allow-Origin: *`, and upstream duplicate `Access-Control-Allow-Origin` & `Set-Cookie` headers are stripped.
- `TestProxyAuthRateLimitAndProxyClientIP`:
  - Missing/wrong Bearer key returns `401` OpenAI JSON error.
  - Exceeding 20 `401` failures/min from one `CF-Connecting-IP` returns `429` for that IP, while a valid request from a different `CF-Connecting-IP` via the same `127.0.0.1` loopback still succeeds `200` (no self-DoS!).
  - Verifies upstream never receives the `llm-api` Bearer key.
- `TestProxyPathTraversalMethodAndSSRF`:
  - Rejects `/v1/%2e%2e/api/delete`, `/v1/../admin`, `/v1/unknown-endpoint` with `400`/`404`.
  - Rejects `GET /v1/chat/completions` with `405 Method Not Allowed`.
  - Rejects wired offers whose `apiBase` is non-loopback (`http://169.254.169.254/...`) or points to `/api/v1/local/...`.
- `TestProxyModelsDefaultHotSwapContentLengthAndMultipart`:
  - `GET /v1/models` lists `default` and wired models; `GET /v1/models/default` and `GET /v1/models/<id>` return single model object (`404` for unknown).
  - `POST /v1/chat/completions` with `{"model":"default","temperature":0.2}` rewrites `"model"` to a longer actual model name (`"qwen2.5-coder-32b-instruct"`) and updates `Content-Length` cleanly so upstream parses valid JSON.
  - Rewiring or changing `defaultModel` routes subsequent `default` requests to the new model; explicit offline `defaultModel` returns `503` instead of silently switching models.
  - Trailing slash in `apiBase` (`http://127.0.0.1:<port>/v1/`) does not produce `//chat/completions`.
  - `POST /v1/audio/transcriptions` with `multipart/form-data` streams directly to default backend without JSON parsing.
  - JSON body exceeding 16 MiB returns `413` OpenAI JSON error (not truncated JSON).
- `TestProxyMidStreamCancellationOnUnwireAndRegenerate`:
  - Starts slow SSE stream from local mock LLM -> verifies chunks arrive incrementally -> unwires LLM mid-stream -> verifies upstream request context cancels promptly and stream terminates.
  - Repeats with `Regenerate` key mid-stream -> verifies active stream terminates immediately and old key returns `401`.

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/llmapi/...`
Expected: FAIL.

- [ ] **Step 3: Update `internal/tunnel/tunnel.go` and `internal/mesh/mesh.go`**

- In `internal/tunnel/tunnel.go`: export `SafePath` and `LocalURL`; change `transport.ResponseHeaderTimeout` from `30 * time.Second` to `10 * time.Minute` (keep `dialLocal` 30s timeout).
- In `internal/mesh/mesh.go`: add `tunnelTransport http.RoundTripper` field initialized in `mesh.New` from a single cloned `http.Transport` with `ResponseHeaderTimeout: 10*time.Minute + 10*time.Second` (30s `DialContext`). In `Forward`, when `!p.remote && strings.HasPrefix(r.URL.Path, "/api/v1/local/tunnel/")`, use `m.tunnelTransport` directly (preserving TCP Keep-Alive; keep existing plugin install 2m clone path intact).

- [ ] **Step 4: Implement `internal/llmapi/proxy.go`**

Implement:
- Dedicated `proxyTransport` with `Proxy: nil`, pinned localhost `DialContext` (30s timeout), `ResponseHeaderTimeout: 10 * time.Minute`, `IdleConnTimeout: time.Minute` (R3 — never uses `http.DefaultTransport`).
- Bounded per-IP `authLimiter` (20 failures/min per client IP, max 1024 tracked entries with pruning) keying by `CF-Connecting-IP` in `cloudflare` mode (when from loopback), `Tailscale-User-Login` / rightmost `X-Forwarded-For` in `tailnet` mode (when from loopback), else `RemoteAddr` IP (R2).
- `apiBase` validation: must pass `tunnel.LocalURL(apiBase)` AND reject `/api/v1/local/` paths (allowing engine endpoints or `/t/<valid-32-hex>`).
- Route & method allowlist + `tunnel.SafePath`:
  - `GET`/`HEAD`: `/v1/models`, `/v1/models/{id}` (handled locally).
  - `POST`: `/v1/chat/completions`, `/v1/completions`, `/v1/embeddings`, `/v1/responses`, `/v1/audio/transcriptions`, `/v1/audio/translations`.
  - Wrong method on known path -> `405`; unknown path -> `404`.
- Request handling:
  - Enforce `hostAllowed` (403 JSON with actionable message if Cloudflare `publicUrl` not set).
  - Handle CORS only when `allowCors == true`.
  - Verify Bearer token via `KeyStore.Verify` + `authLimiter`.
  - For JSON `POST` (`mime.ParseMediaType`), acquire 16-slot body semaphore, read via `http.MaxBytesReader` (16 MiB -> `413`), resolve target backend (`default`/empty -> `defaultModel` if set else first online; exact `exposedID` -> that backend), rewrite `"model"` to `upstreamModel`, update `r.Body`, `r.ContentLength`, delete `Content-Length` & `Transfer-Encoding`.
  - Bind proxy request context to `r.Context()`, `keyCtx`, and `wire.ctx` via `context.AfterFunc`.
  - Proxy via `httputil.ReverseProxy` (`Transport: proxyTransport`, `FlushInterval: -1`), trimming trailing slash on `targetURL.Path` (R6), stripping `Authorization`/`Cookie`/`Origin`/`Sec-Fetch-Site`/`Proxy-Authorization` outbound, stripping `Set-Cookie`/`Access-Control-*` inbound, setting `X-Content-Type-Options: nosniff`, `Cache-Control: no-store`, `X-Accel-Buffering: no`, and mapping `ErrorHandler` failures to OpenAI `502` JSON errors.

- [ ] **Step 5: Run tests to verify they pass**

Run: `go test -race ./internal/tunnel/... ./internal/mesh/... ./internal/llmapi/...`
Expected: PASS.

- [ ] **Step 6: Commit**

```bash
git add internal/tunnel/tunnel.go internal/mesh/mesh.go internal/llmapi/proxy.go internal/llmapi/proxy_test.go
git commit -m "feat(llmapi): add secure OpenAI proxy, streaming cancellation, and pooled 10m tunnel transport"
```

---

### Task 4: Wire `llmapi.Manager` into `daemon.Run` + Two-Daemon Integration Tests

**Files:**
- Modify: `internal/daemon/daemon.go`
- Create: `internal/daemon/llmapi_test.go`

**Interfaces:**
- Consumes: `llmapi.New`, `llmapi.Manager.Register`, `llmapi.Manager.NotifyNetworkChange`, `llmapi.Manager.Shutdown`, `daemon.Run`
- Produces: Active `llm-api` runtime inside every running daemon with Tailscale flap debouncing, standalone `selfDNS` guard, reserved port protection, and clean teardown.

- [ ] **Step 1: Write failing two-daemon integration test**

In `internal/daemon/llmapi_test.go`, write `TestTwoDaemonLLMAPIRemoteStreamAndSecurity`:
- Spins up two `daemon.Run` instances (Machine A = remote GPU host, Machine B = API host) using existing fake Tailscale helpers.
- Registers a fake LLM engine on Machine A publishing `{"apiBase":{"$tunnel":"http://127.0.0.1:<mockPort>/v1"},"model":"remote-qwen"}` streaming 4 SSE chunks 40 ms apart.
- Verifies Machine A (remote peer) CANNOT create/enable `llm-api` on Machine B with `enabled: true` or `access: "lan"` (`403`).
- Machine B (loopback) creates `llm-api` (`access: "local"`, `port: <freePort>`, `enabled: true`) wired to Machine A's fake LLM.
- Verifies Machine A calling `info` on Machine B's `llm-api` gets `apiKey: ""` and `apiKeyRestricted: true`, and calling `regenerate` fails.
- Machine B (loopback) calls `info` to retrieve `primaryUrl` and `apiKey`.
- Sends `GET <primaryUrl>/models` and `POST <primaryUrl>/chat/completions` (`model: "default"`, `stream: true`) with `Bearer <apiKey>` -> asserts incremental SSE delivery and rewritten `"model":"remote-qwen"`.
- Machine A (remote peer) removes the `llm` wire on Machine B's `llm-api` (allowed!) -> asserts next chat request returns `503`.

- [ ] **Step 2: Run test to verify it fails**

Run: `go test -race -run TestTwoDaemonLLMAPIRemoteStreamAndSecurity ./internal/daemon`
Expected: FAIL.

- [ ] **Step 3: Wire `llmapi.Manager` in `internal/daemon/daemon.go`**

In `internal/daemon/daemon.go`:
- Add `d.selfDNS() string`: returns `d.id.DNSName` only when `d.ip != ""` (and not standalone), else `""` (B5).
- Compute `reservedPorts` from daemon's actual loopback port and Cloudflare listen port (if configured).
- Create `llmAPI, err := llmapi.New(ctx, o.DataDir, reservedPorts, d.selfIP, d.selfDNS)` and call `llmAPI.Register(registry, engine)`.
- In `d.watch`: track consecutive Tailscale refresh failures; call `llmAPI.NotifyNetworkChange()` when `d.ip` changes to a new non-empty IP, or after 3 consecutive failed polls (B5).
- On shutdown (after `<-ctx.Done()`), call `llmAPI.Shutdown()` before returning from `daemon.Run()` (B2).

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test -race ./internal/daemon/...`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/daemon/daemon.go internal/daemon/llmapi_test.go
git commit -m "feat(daemon): integrate llmapi manager with debounced tailnet watch and clean shutdown"
```

---

### Task 5: Frontend `LlmApiFace`, Inline SVG `QrCode`, i18n, and Unit Tests

**Files:**
- Modify: `web/package.json` (add `qrcode` and `@types/qrcode`)
- Modify: `web/src/api.ts` (add `loopbackOnly?: boolean` to `FieldDef`)
- Modify: `web/src/graph.ts` (add `"llm-api"` to `BUILTIN_TYPES`)
- Modify: `web/src/i18n.ts` (English & Traditional Chinese strings)
- Create: `web/src/nodes/QrCode.tsx`
- Create: `web/src/nodes/LlmApiNode.tsx`
- Modify: `web/src/nodes/NodeView.tsx` (register `"llm-api": LlmApiFace`)
- Modify: `web/src/styles.css`
- Create: `web/src/nodes/LlmApiNode.test.ts`

**Interfaces:**
- Consumes: `callNode(machine, node, "info" | "regenerate")`, `ActionsContext.setField`, `NodeData`, `qrcode` (`QRCode.create`)
- Produces:
  - `qrSvgMatrix(value: string): boolean[][]` and `<QrCode value={...} label={...} />` (pure React `<svg>`, CSP-safe, zero `dangerouslySetInnerHTML`)
  - `buildQrPayload(url: string, apiKey: string, mode: "pairing" | "url"): string`
  - `buildCurlCommand(url: string, apiKey: string, model: string): string`
  - `LlmApiFace` component registered under `faces["llm-api"]`

- [ ] **Step 1: Install `qrcode` dependency in `web/`**

Run: `cd web && npm install qrcode && npm install -D @types/qrcode`
Expected: `package.json` and `package-lock.json` updated cleanly with 0 audit vulnerabilities.

- [ ] **Step 2: Write failing unit tests in `web/src/nodes/LlmApiNode.test.ts`**

Test:
- `buildQrPayload("https://llm.example.com/v1", "at_abc123", "pairing")` returns `{"url":"https://llm.example.com/v1","apiKey":"at_abc123","model":"default"}`.
- `buildQrPayload("https://llm.example.com/v1", "at_abc123", "url")` returns `"https://llm.example.com/v1"` (no key!).
- `qrSvgMatrix("https://llm.example.com/v1")` produces a square boolean matrix (`size >= 21`, all rows length `size`) with dark modules.
- `buildCurlCommand("https://llm.example.com/v1", "at_abc123", "default")` produces a ready-to-run `curl` command targeting `/chat/completions` with Bearer auth.
- `BUILTIN_TYPES["llm-api"]` matches Go's built-in definition (`face: "llm-api"`, `enabled` default `false`, `loopbackOnly: true` on exposure fields).

- [ ] **Step 3: Run tests to verify they fail**

Run: `cd web && npm test`
Expected: FAIL.

- [ ] **Step 4: Implement `QrCode.tsx`, `LlmApiNode.tsx`, `api.ts`, `graph.ts`, `NodeView.tsx`, `i18n.ts`, and `styles.css`**

- In `web/src/nodes/LlmApiNode.tsx`:
  - Compact default card layout (U6):
    1. Header controls: Enable toggle (disabled with local-only tooltip when `!data.machine.self`), access mode badge, running indicator.
    2. Primary Endpoint URL row (selector if multiple endpoints) + Copy URL button + HTTPS warning note when URL is `http://` (U1).
    3. Wired models list (online/offline dot, `default` badge; clickable to set `defaultModel` when multiple LLMs are wired; clear hint when no LLM is wired).
    4. Action bar: `Copy API Key` (hidden with local-only notice when `apiKeyRestricted` or `!data.machine.self`), `Show QR` toggle (collapsed by default — U2!), and collapsible `<details>` for Settings & Setup.
  - Expanded QR panel (collapsed by default):
    - 2-mode toggle: **App Pairing (JSON)** (with warning that it embeds the API key) vs **URL Only** (safe for general cameras/apps).
    - Renders pure inline SVG `<QrCode>`.
  - Collapsible Settings & Setup (`<details className="nodrag">`):
    - Access mode select (`Tailscale`, `Wi-Fi / LAN`, `Cloudflare Tunnel (HTTPS)`, `Local only`), Port number input, Public URL input, Allow CORS toggle — all disabled when `!data.machine.self`.
    - Key visibility toggle (Show/Hide) + inline two-step Regenerate (`Regenerate` -> `Confirm` / `Cancel`, no `window.confirm`).
    - Mode-specific setup hints with copy buttons:
      - `tailnet`: `tailscale serve --bg --https=8443 http://127.0.0.1:<port>` hint for iOS/Android HTTPS (U1).
      - `lan`: Windows Defender Firewall note (B5).
      - `cloudflare`: Quick Tunnel (temporary) vs Named Tunnel (permanent domain) + note that it is separate from AgentTree's peer Cloudflare setting and has Cloudflare's 100s TTFB / TLS-termination caveats (U5).
    - Copyable `curl` test command (U6).
  - Debounce `callNode("info")` by 150 ms with a monotonic sequence ref to ignore stale responses (U6).

- [ ] **Step 5: Run frontend typecheck, tests, and build**

Run: `cd web && npm run typecheck && npm test && npm run build`
Expected: PASS.

- [ ] **Step 6: Commit**

```bash
git add web/package.json web/package-lock.json web/src/api.ts web/src/graph.ts web/src/i18n.ts web/src/nodes/QrCode.tsx web/src/nodes/LlmApiNode.tsx web/src/nodes/LlmApiNode.test.ts web/src/nodes/NodeView.tsx web/src/styles.css
git commit -m "feat(web): add LLM API node face with compact controls, setup hints, and dual-mode QR code"
```

---

### Task 6: Full Verification Across Go, Cross-Builds, and Web

**Files:**
- Verify all modified and created files.

- [ ] **Step 1: Run formatting and static analysis**

Run:
- `gofmt -l .` (Expected: empty output)
- `git diff --check` (Expected: exit 0)
- `go vet ./...` (Expected: exit 0)

- [ ] **Step 2: Run full Go test suite with race detector**

Run: `go test -race ./...`
Expected: All packages PASS.

- [ ] **Step 3: Verify cross-platform Go builds**

Run (PowerShell):
- `$env:GOOS='windows'; $env:GOARCH='amd64'; go build ./...`
- `$env:GOOS='linux'; $env:GOARCH='amd64'; go build ./...`
- `$env:GOOS='linux'; $env:GOARCH='arm64'; go build ./...`
Expected: All three exit 0.

- [ ] **Step 4: Run web checks and build**

Run: `cd web && npm run typecheck && npm test && npm run build`
Expected: All pass cleanly.
