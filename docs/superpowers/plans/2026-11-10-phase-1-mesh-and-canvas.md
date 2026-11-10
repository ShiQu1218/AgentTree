# AgentTree Phase 1: Mesh and Canvas Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** One command installs AgentTree on a computer signed in to Tailscale, and that computer appears on every other computer's canvas with a Computer node and optional Load nodes showing live metrics.

**Architecture:** Every computer runs the same Go daemon. Each daemon stores only the nodes it owns, discovers same-user peers through the Tailscale CLI, and serves a React Flow canvas. The browser talks only to its local daemon, which merges peer event streams into one stream and forwards writes to the owning daemon.

**Tech Stack:** Go 1.27 (standard library HTTP, `gopsutil/v4`, `golang.org/x/sys`), React 19, `@xyflow/react`, Vite 8, Vitest, Playwright.

**Spec:** `docs/superpowers/specs/2026-11-10-agenttree-design.md` (sections 3, 6, 8 Computer and Load, 9, 10, 11, and phase 1 of section 14)

## Global Constraints

- Module path `github.com/ShiQu1218/AgentTree`. Go 1.27. License GPL-3.0.
- All code, comments, identifiers, strings, commit messages and docs in files are in English. UI text ships in English and Traditional Chinese.
- Go dependencies allowed in this phase: `github.com/shirou/gopsutil/v4`, `golang.org/x/sys`. Nothing else.
- Web dependencies allowed: `react`, `react-dom`, `@xyflow/react`, plus dev tools `vite`, `@vitejs/plugin-react`, `typescript`, `vitest`, `@playwright/test`. Use the versions pinned in `D:\Develop\Raspberry Agent\web\package.json` where the package appears there.
- Default port `7717`. Protocol version constant `1`.
- The daemon listens only on `127.0.0.1` and on the machine's Tailscale IPv4 address. It never binds `0.0.0.0` or a LAN address.
- Data folder: `%APPDATA%\AgentTree` on Windows, `~/.config/agenttree` on Linux. Files are written to a temporary name and renamed.
- Targets: `windows/amd64`, `linux/amd64`, `linux/arm64`. `go build ./...` must pass for all three.
- Tailscale is reached only by running the `tailscale` CLI (`status --json`, `whois --json <ip>`). Verified on this machine with Tailscale 1.104.5: `Self.ID` is the stable node ID string, `Self.UserID` is an integer, and `whois` returns `UserProfile.ID` equal to that integer.
- Conventional commit messages. No `Co-Authored-By` trailer.
- Events between daemons and to the browser use Server-Sent Events in this phase. WebSockets arrive in phase 4 with terminals.
- Not in this phase: plugins, the resolver, port types other than `host`, `agenttree update`. Re-running the install one-liner updates the binary.

## Review Focus

1. **Tailscale missing, stopped or signed out when the daemon starts.** With a cached identity the daemon starts and serves its own nodes on loopback; without one it waits and retries instead of exiting. Test in Task 7.
2. **`nodes.json` truncated or hand-edited into invalid JSON.** The daemon keeps the bad file under a new name, starts with a fresh graph and logs what it did; it never silently overwrites it. Test in Task 2.
3. **A same-user tailnet device that does not run AgentTree, or runs something else on port 7717.** It is ignored without errors on the canvas or repeated log lines. Test in Task 6.
4. **A peer stream that dies silently (sleep, resume, network change).** The daemon notices within 45 seconds, marks the peer offline and reconnects. Test in Task 6.
5. **Two computers with the same host name.** Both appear as separate nodes, told apart by their Tailscale DNS name. Test in Task 8.

## File Structure

```text
cmd/agenttree/main.go            subcommands: run, start, install, uninstall, open, version
internal/tailnet/                Tailscale CLI source, parsing, fake for tests
internal/graph/                  Node model and validation
internal/store/                  nodes.json, change subscription
internal/event/                  Event type and SSE encoding and decoding
internal/auth/                   Host, Origin, loopback token, tailnet identity checks
internal/metrics/                Snapshot collection and on-demand broker
internal/server/                 HTTP routes
internal/mesh/                   Peer discovery, peer streams, cache, write forwarding
internal/daemon/                 Wires everything, owns listeners and identity cache
internal/install/                Start-at-sign-in registration per system
internal/web/                    embed.go and the built canvas in dist/
web/                             Canvas source
scripts/install.ps1, install.sh  One-line installers
.github/workflows/               ci.yml, release.yml
```

---

### Task 1: Project scaffold and Tailscale source

**Files:**
- Create: `go.mod`, `.gitignore`, `LICENSE` (GPL-3.0 text, copy from `D:\Develop\Raspberry Agent\LICENSE`), `.github/workflows/ci.yml`
- Create: `internal/tailnet/tailnet.go`, `internal/tailnet/cli.go`, `internal/tailnet/fake.go`
- Create: `internal/tailnet/testdata/status.json`, `internal/tailnet/testdata/whois.json`
- Test: `internal/tailnet/tailnet_test.go`

**Interfaces:**
- Produces:

```go
package tailnet

var ErrUnavailable = errors.New("tailscale unavailable")

type Machine struct {
	ID, Name, DNSName, OS, IP string // IP is the first IPv4 in TailscaleIPs; DNSName has no trailing dot
	UserID                    int64
	Online                    bool
}
type Status struct {
	Self  Machine
	Peers []Machine // sorted by ID
}
type Source interface {
	Status(ctx context.Context) (Status, error)
	WhoIs(ctx context.Context, ip string) (userID int64, err error)
}

func NewCLI() Source // runs the tailscale binary with a 5 second timeout per call

type Fake struct { // safe for concurrent use; exported for other packages' tests
	St    Status
	Err   error
	Users map[string]int64 // ip -> user id; missing ip returns an error
}
func (f *Fake) Set(st Status, err error)
```

- [ ] **Step 1: Initialize the repository**

Run `git init -b main`, `go mod init github.com/ShiQu1218/AgentTree`. `.gitignore` covers `/dist/`, `/web/node_modules/`, `/web/test-results/`, `*.exe`. `ci.yml` runs on push and pull request: `go vet ./...`, `go test ./...`, and `go build ./...` for the three targets.

- [ ] **Step 2: Write fixtures and failing tests**

`testdata/status.json` is a trimmed `tailscale status --json` with `BackendState: "Running"`, a `Self` (`ID: "nSELF"`, `UserID: 7`, `HostName: "alpha"`, `DNSName: "alpha.example.ts.net."`, `OS: "windows"`, `TailscaleIPs: ["100.64.0.1", "fd7a::1"]`, `Online: true`) and a `Peer` map with `nB` (user 7, online, `100.64.0.2`), `nA` (user 7, offline) and `nX` (user 9, online). `testdata/whois.json` has `UserProfile.ID: 7`. Use only invented addresses and names.

```go
func TestParseStatus(t *testing.T) {
	st, err := parseStatus(read(t, "status.json"))
	// err == nil
	// st.Self == Machine{ID: "nSELF", Name: "alpha", DNSName: "alpha.example.ts.net", OS: "windows", IP: "100.64.0.1", UserID: 7, Online: true}
	// IDs of st.Peers == []string{"nA", "nB", "nX"}
}
func TestParseStatusNotRunning(t *testing.T) {
	_, err := parseStatus([]byte(`{"BackendState":"NeedsLogin"}`))
	// errors.Is(err, ErrUnavailable)
}
func TestParseStatusGarbage(t *testing.T)  { /* parseStatus([]byte("not json")) -> errors.Is(err, ErrUnavailable) */ }
func TestParseWhoIs(t *testing.T)          { /* parseWhoIs(read(t, "whois.json")) == 7, nil */ }
func TestCLIMissingBinary(t *testing.T) {
	s := &cli{bin: "tailscale-does-not-exist"}
	_, err := s.Status(context.Background())
	// errors.Is(err, ErrUnavailable)
}
```

- [ ] **Step 3: Run tests to verify they fail**

Run: `go test ./internal/tailnet/` — Expected: FAIL, undefined `parseStatus`.

- [ ] **Step 4: Implement**

`parseStatus(raw []byte) (Status, error)` and `parseWhoIs(raw []byte) (int64, error)` in `tailnet.go`; `cli{bin string}` in `cli.go` using `exec.CommandContext`; `Fake` in `fake.go`. Every failure to obtain a status wraps `ErrUnavailable`. On Windows set `SysProcAttr.HideWindow` so no console flashes (build-tagged helper).

- [ ] **Step 5: Run tests** — `go test ./internal/tailnet/` — Expected: PASS.

- [ ] **Step 6: Commit** — `chore: scaffold project and add Tailscale CLI source`

---

### Task 2: Graph model and store

**Files:**
- Create: `internal/graph/graph.go`, `internal/store/store.go`
- Test: `internal/graph/graph_test.go`, `internal/store/store_test.go`

**Interfaces:**
- Produces:

```go
package graph

const ComputerID = "computer"
var ErrInvalid = errors.New("invalid node")

type Position struct{ X, Y float64 }                  // json: x, y
type Ref struct{ Machine, Node, Port string }         // json: machine, node, port
type Node struct {
	ID       string           `json:"id"`
	Type     string           `json:"type"`     // "computer" or "load" in this phase
	Title    string           `json:"title"`
	Fields   map[string]any   `json:"fields"`
	Inputs   map[string][]Ref `json:"inputs"`
	Position Position         `json:"position"`
}
func NewID() string                       // 16 lowercase hex characters from crypto/rand
func Validate(n Node, self string) error  // wraps ErrInvalid with the reason
```

```go
package store

var ErrNotFound = errors.New("node not found")
var ErrProtected = errors.New("node is protected")

type Patch struct {
	Title    *string         `json:"title"`
	Position *graph.Position `json:"position"`
}
type Change struct {
	Deleted bool
	Node    graph.Node // for a delete only ID is set
}
func Open(dir, self, computerTitle string) (*Store, error)
func (s *Store) List() []graph.Node                               // copies, sorted by ID
func (s *Store) Create(n graph.Node) (graph.Node, error)          // assigns ID; rejects type "computer" with ErrProtected
func (s *Store) Update(id string, p Patch) (graph.Node, error)
func (s *Store) Delete(id string) error                           // ErrProtected for ComputerID
func (s *Store) Subscribe() (<-chan Change, func())               // buffered 64; a full subscriber is dropped and its channel closed
```

Validation rules: type is `computer` or `load`; title is 1 to 80 runes with no control characters; `X` and `Y` are finite with absolute value at most 1e6; `Fields` is empty; a `computer` has no inputs; a `load` has exactly `{"host": [{Machine: self, Node: "computer", Port: "host"}]}`.

File format: `{"machine": "<self>", "nodes": [...]}` in `<dir>/nodes.json`.

- [ ] **Step 1: Write failing tests**

```go
// graph_test.go — table test TestValidate, self = "nSELF"
// ok:   load with host ref to nSELF/computer/host, title "Load"
// fail: type "engine"; empty title; title of 81 runes; title "a\x00b"; X = NaN; X = 2e6;
//       load with no host; load with host ref to machine "nOTHER"; load with two host refs;
//       load with Fields {"a":1}; computer with any input
// every failure satisfies errors.Is(err, graph.ErrInvalid)

// store_test.go
func TestOpenCreatesComputer(t *testing.T) {
	s, _ := store.Open(t.TempDir(), "nSELF", "alpha")
	// List() has one node: ID "computer", Type "computer", Title "alpha"
}
func TestCreateUpdateDeletePersist(t *testing.T) {
	// Create a load node -> ID has 16 chars; reopen the same dir -> List() has 2 nodes
	// Update title "GPU box" and position {10, 20} -> reopen -> values kept
	// Delete -> reopen -> 1 node; Delete again -> ErrNotFound
}
func TestComputerProtected(t *testing.T) {
	// Delete("computer") -> ErrProtected; Create(Node{Type: "computer"}) -> ErrProtected
	// Update("computer", title "desk") succeeds
}
func TestSubscribe(t *testing.T) {
	// after Subscribe: Create yields Change{Node: created}; Delete yields Change{Deleted: true, Node.ID: id}
	// after cancel(): channel is closed
}
func TestCorruptFileIsKept(t *testing.T) { // Review Focus 2
	// write `{"machine":"nSELF","nodes":[` to nodes.json, then Open
	// Open succeeds; List() has only the computer node
	// exactly one file matching nodes.corrupt-*.json exists with the original bytes
}
func TestMachineIDChange(t *testing.T) {
	// Open(dir, "nOLD", ...), create a load node, reopen with self "nNEW"
	// the load node's host ref machine is "nNEW"
}
func TestFailedWriteKeepsState(t *testing.T) {
	// Open, then remove the data directory with os.RemoveAll so the temporary file cannot be created
	// Create returns an error and List() is unchanged
}
```

- [ ] **Step 2: Run tests to verify they fail** — `go test ./internal/graph/ ./internal/store/` — Expected: FAIL, undefined packages.

- [ ] **Step 3: Implement**

A mutex guards an in-memory map. Each mutation builds the new map, writes `nodes.json.tmp`, renames it, and only then swaps the map and notifies subscribers. The new Computer node's position is `{X: 0, Y: float64(crc32.ChecksumIEEE([]byte(self))%8) * 160}` so several computers do not stack on first view.

- [ ] **Step 4: Run tests** — Expected: PASS.

- [ ] **Step 5: Commit** — `feat: add node model and file store`

---

### Task 3: Request authentication

**Files:**
- Create: `internal/auth/auth.go`
- Modify: `internal/tailnet/fake.go` (add `func (f *Fake) Calls() int`, the number of `WhoIs` calls)
- Test: `internal/auth/auth_test.go`

**Interfaces:**
- Consumes: `tailnet.Source`
- Produces:

```go
package auth

type Mode int
const (
	Loopback Mode = iota
	Tailnet
)
type Config struct {
	Mode     Mode
	Hosts    func() []string // accepted Host header values, including the port
	Token    string          // Loopback only
	Source   tailnet.Source  // Tailnet only
	SelfUser func() int64    // Tailnet only
}
func Middleware(c Config) func(http.Handler) http.Handler
func LoadOrCreateToken(dir string) (string, error) // 64 hex characters in <dir>/token, file mode 0600
const CookieName = "agenttree_token"
```

Rules, checked in this order, with JSON body `{"error":{"code":"<code>","message":"..."}}`:

| Check | Failure |
|---|---|
| `Host` header is in `Hosts()` | 403 `host` |
| Method is not GET, HEAD or OPTIONS, and `Origin` is present and not `http://<Host>` | 403 `origin` |
| Loopback: `GET /?token=<Token>` sets cookie (`HttpOnly`, `SameSite=Strict`, `Path=/`) and redirects 303 to `/` | — |
| Loopback: cookie or `Authorization: Bearer` equals `Token`, compared in constant time | 401 `token` |
| Tailnet: `WhoIs(remote IP) == SelfUser()`; results cached 60 seconds per IP; an error counts as failure | 403 `identity` |

- [ ] **Step 1: Write failing tests**

```go
// Loopback config: Hosts ["127.0.0.1:7717"], Token "t0k"
// TestLoopbackNoToken            GET /api/x                         -> 401 code "token"
// TestLoopbackCookie             GET with cookie agenttree_token=t0k -> 200
// TestLoopbackBearer             GET with Authorization: Bearer t0k  -> 200
// TestLoopbackTokenExchange      GET /?token=t0k -> 303, Location "/", Set-Cookie has HttpOnly and SameSite=Strict
// TestLoopbackWrongExchange      GET /?token=bad -> 401
// TestHostRejected               Host "evil.example:7717" with valid cookie -> 403 code "host"
// TestOriginRejected             POST, Origin "http://evil.example", valid cookie -> 403 code "origin"
// TestOriginSameHostAllowed      POST, Origin "http://127.0.0.1:7717", valid cookie -> 200
// TestNoOriginAllowed            POST without Origin, valid cookie -> 200
// Tailnet config: Hosts ["100.64.0.1:7717"], Fake{Users: {"100.64.0.2": 7, "100.64.0.9": 9}}, SelfUser 7
// TestTailnetSameUser            RemoteAddr 100.64.0.2:5000 -> 200
// TestTailnetForeignUser         RemoteAddr 100.64.0.9:5000 -> 403 code "identity"
// TestTailnetUnknownIP           RemoteAddr 100.64.0.50:5000 -> 403 code "identity"
// TestTailnetCachesWhoIs         two requests from 100.64.0.2 -> the fake recorded one WhoIs call
// TestLoadOrCreateToken          first call creates a 64-character token; second call returns the same value
```

- [ ] **Step 2: Run to verify failure** — `go test ./internal/auth/` — Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run tests** — Expected: PASS.
- [ ] **Step 5: Commit** — `feat: add host, origin, token and tailnet identity checks`

---

### Task 4: Events and the local API

**Files:**
- Create: `internal/event/event.go`, `internal/server/server.go`, `internal/server/local.go`
- Test: `internal/event/event_test.go`, `internal/server/local_test.go`

**Interfaces:**
- Consumes: `store.Store`, `graph.Node`
- Produces:

```go
package event

type Event struct {
	Type    string          `json:"type"`
	Machine string          `json:"machine,omitempty"`
	Data    json.RawMessage `json:"data"`
}
func New(typ string, data any) Event                      // marshals data
func Write(w io.Writer, e Event) error                    // "event: <type>\ndata: <json of e>\n\n"
func WritePing(w io.Writer) error                         // ": ping\n\n"
func Read(r io.Reader, idle time.Duration, fn func(Event)) error
// Read returns an error when no bytes (events or pings) arrive within idle.
```

```go
package server

const Protocol = 1
type Info struct {
	ID, Name, DNSName, OS, Version string
	Protocol                       int
} // json keys: id, name, dnsName, os, version, protocol

type Options struct {
	Store   *store.Store
	Info    func() Info
	Metrics MetricsSource // nil until Task 5
	Peers   Peers         // nil until Task 6
	Web     fs.FS         // nil until Task 7
	Ping    time.Duration // default 15s
}
func New(o Options) http.Handler
```

Local routes:

| Route | Result |
|---|---|
| `GET /api/v1/local/info` | 200 `Info` |
| `GET /api/v1/local/nodes` | 200 `[]Node` |
| `POST /api/v1/local/nodes` | 201 `Node`. Body limit 64 KiB, unknown JSON fields rejected |
| `PATCH /api/v1/local/nodes/{id}` | 200 `Node`, body is `store.Patch` |
| `DELETE /api/v1/local/nodes/{id}` | 204 |
| `GET /api/v1/local/events` | SSE: `snapshot` `{nodes: []}`, then `node` `{node}` and `node.deleted` `{id}`, a ping every `Ping` |

Errors: `graph.ErrInvalid` → 400 `invalid`; `ErrNotFound` → 404 `not_found`; `ErrProtected` → 409 `protected`; anything else → 500 `internal` with a generic message and the detail logged.

- [ ] **Step 1: Write failing tests**

```go
// event_test.go
// TestWriteRead            Write two events and a ping to a buffer; Read yields the two events in order
// TestReadIdleTimeout      Read from a pipe that never writes, idle 50ms -> returns an error within 1s

// local_test.go (httptest.Server around server.New with a temp store, self "nSELF")
// TestInfo                 GET info -> 200, protocol == 1
// TestCreateListPatchDelete
//   POST {"type":"load","title":"Load","position":{"x":1,"y":2},"inputs":{"host":[{"machine":"nSELF","node":"computer","port":"host"}]}} -> 201 with id
//   GET nodes -> 2 nodes; PATCH {"title":"GPU"} -> 200 title "GPU"; DELETE -> 204; DELETE again -> 404 code "not_found"
// TestCreateInvalid        POST type "engine" -> 400 code "invalid"
// TestUnknownField         POST with extra key "x" -> 400 code "invalid"
// TestBodyTooLarge         POST 70 KiB -> 400 code "invalid"
// TestDeleteComputer       DELETE /nodes/computer -> 409 code "protected"
// TestEventsStream         connect; first event type "snapshot" with 1 node; create a node -> "node"; delete -> "node.deleted" with its id
// TestEventsPing           Ping 20ms -> the raw stream contains ": ping" within 1s
```

- [ ] **Step 2: Run to verify failure** — `go test ./internal/event/ ./internal/server/` — Expected: FAIL.
- [ ] **Step 3: Implement.** Use `http.ServeMux` method patterns. The events handler subscribes to the store before it takes the snapshot, so no change is lost between them. Clear the write deadline for the stream with `http.ResponseController`.
- [ ] **Step 4: Run tests** — Expected: PASS.
- [ ] **Step 5: Commit** — `feat: add local node API and event stream`

---

### Task 5: Metrics

**Files:**
- Create: `internal/metrics/metrics.go`, `internal/metrics/broker.go`
- Modify: `internal/server/local.go` (events handler)
- Test: `internal/metrics/metrics_test.go`, `internal/metrics/broker_test.go`, `internal/server/local_test.go`

**Interfaces:**
- Produces:

```go
package metrics

type GPU struct {
	Name           string   `json:"name"`
	UsagePercent   *float64 `json:"usagePercent"`
	VRAMUsedBytes  *int64   `json:"vramUsedBytes"`
	VRAMTotalBytes *int64   `json:"vramTotalBytes"`
}
type Snapshot struct {
	CollectedAt      time.Time `json:"collectedAt"`
	CPUPercent       *float64  `json:"cpuPercent"`
	MemoryUsedBytes  *uint64   `json:"memoryUsedBytes"`
	MemoryTotalBytes *uint64   `json:"memoryTotalBytes"`
	GPU              *GPU      `json:"gpu"`
}
func Collect(ctx context.Context) Snapshot              // a failed part is left nil; never returns an error
func ParseNvidiaSmiCSV(raw string) (*GPU, error)
func NewBroker(collect func(context.Context) Snapshot, interval time.Duration) *Broker
func (b *Broker) Subscribe() (<-chan Snapshot, func())  // collection runs only while at least one subscriber exists
```

- `server.MetricsSource` is `interface{ Subscribe() (<-chan metrics.Snapshot, func()) }`. When set, the local events stream also sends `metrics` events whose data is the snapshot.

- [ ] **Step 1: Port and write failing tests**

Port `ParseNvidiaSmiCSV` and its tests from `D:\Develop\Raspberry Agent\internal\agent\winmetrics\metrics.go` and `metrics_test.go`, keeping only name, usage and VRAM. The `nvidia-smi` query is `--query-gpu=name,utilization.gpu,memory.used,memory.total --format=csv,noheader,nounits`; VRAM values are MiB and are converted to bytes.

```go
// TestParseNvidiaSmiCSV      "NVIDIA GeForce RTX 5080, 37, 2048, 16303" -> name, usage 37, used 2048<<20, total 16303<<20
// TestParseNvidiaSmiGarbage  "" and "a,b" -> error
// TestCollectHasMemory       Collect -> MemoryTotalBytes non-nil and > 0; CollectedAt within the last minute
// TestBrokerIdle             NewBroker(countingCollect, 10ms); wait 60ms with no subscriber -> 0 collections
// TestBrokerDelivers         Subscribe -> receive 2 snapshots within 1s
// TestBrokerStops            cancel the only subscriber; record count; wait 60ms -> count unchanged
// server: TestEventsMetrics  with a fake MetricsSource emitting one snapshot -> stream contains an event type "metrics"
```

- [ ] **Step 2: Run to verify failure** — `go test ./internal/metrics/ ./internal/server/` — Expected: FAIL.
- [ ] **Step 3: Implement.** `Collect` uses `cpu.PercentWithContext(ctx, 0, false)`, `mem.VirtualMemoryWithContext`, and `nvidia-smi` with an 800 ms timeout and a hidden window on Windows. A missing `nvidia-smi` gives a nil `GPU`.
- [ ] **Step 4: Run tests, then `GOOS=linux GOARCH=arm64 go build ./...`** — Expected: PASS and a clean build.
- [ ] **Step 5: Commit** — `feat: add metrics collection and on-demand broker`

---

### Task 6: Mesh

**Files:**
- Create: `internal/mesh/mesh.go`, `internal/mesh/cache.go`, `internal/server/canvas.go`
- Test: `internal/mesh/mesh_test.go`, `internal/server/canvas_test.go`

**Interfaces:**
- Consumes: `tailnet.Source`, `event.Read`, `server.Info`
- Produces:

```go
package mesh

type Peer struct {
	Machine  tailnet.Machine
	State    string // "online", "offline", "incompatible"
	Version  string
	Protocol int
}
type Config struct {
	Source   tailnet.Source
	Port     int
	Protocol int
	CacheDir string
	Poll     time.Duration                    // default 5s
	Idle     time.Duration                    // default 45s
	BaseURL  func(m tailnet.Machine) string   // default "http://<IP>:<Port>"; tests override
	Client   *http.Client                     // default: 2s dial timeout, no overall timeout
	Log      func(format string, args ...any) // default log.Printf; tests count calls
}
func New(c Config) *Mesh
func (m *Mesh) Run(ctx context.Context)
func (m *Mesh) Peers() []Peer                                  // sorted by machine ID
func (m *Mesh) Subscribe() (<-chan event.Event, func())
func (m *Mesh) Forward(machine string) (http.Handler, bool)    // reverse proxy to that peer; false if not online
```

- `server.Peers` is the interface with `Peers`, `Subscribe` and `Forward` above.

Behavior:

- Every `Poll`, read `Source.Status`. Candidates are peers with the same `UserID` as `Self` and `Online` true. Probe each with `GET /api/v1/local/info` (2 second timeout).
- A probe that fails, is not 200, or is not valid `Info` JSON means the device is not an AgentTree peer: it is left out of `Peers()` unless it has a cached snapshot, in which case it is `offline`. Log a probe failure once per state change, not per poll.
- A peer whose `Protocol` differs is `incompatible` and gets no stream.
- While at least one subscriber exists, hold one `GET /api/v1/local/events` stream per online peer and re-emit its events with `Machine` set. When a stream ends or is idle for `Idle`, mark the peer `offline`, emit `machines`, and retry with backoff from 1 to 30 seconds.
- The latest snapshot per peer, kept current by `node` and `node.deleted` events, is saved to `<CacheDir>/peers.json` at most once per second.
- A new subscriber first receives `machines` (data: the `Peers()` list), then one `snapshot` per known peer; a snapshot for a peer that is not online carries `"stale": true`.
- When `Source.Status` returns `ErrUnavailable`, all peers become `offline` and one `machines` event is emitted.

Canvas routes added in `internal/server/canvas.go`:

| Route | Result |
|---|---|
| `GET /api/v1/machines` | Self first, then peers: `[{id, name, dnsName, os, state, self, version, protocol}]` |
| `GET /api/v1/events` | SSE: local events with `Machine` set to self, merged with `Peers.Subscribe()` |
| `/api/v1/m/{machine}/nodes` and `/api/v1/m/{machine}/nodes/{id}` | Self: the local handlers. Peer: `Forward`, path rewritten to `/api/v1/local/...`, `Origin` and `Cookie` headers removed. Not online: 502 `offline` |

- [ ] **Step 1: Write failing tests**

Tests run real `server.New` instances on `httptest` servers as peers, a `tailnet.Fake`, and `BaseURL` mapping machine IDs to those servers. `Poll` 20 ms, `Idle` 200 ms.

```go
// TestDiscoversSameUserPeers   fake has nB (user 7, peer server), nX (user 9, peer server) -> Peers() == [nB online]
// TestIgnoresNonAgentTree      nB answers 200 "<html>" on every path -> Peers() is empty; log line count for nB is 1 after 10 polls   (Review Focus 3)
// TestIncompatible             nB reports protocol 2 -> state "incompatible"; no request to /local/events was made
// TestStreamRelay              Subscribe -> "machines", then "snapshot" machine nB with 1 node; create a node on nB -> "node" with machine nB
// TestNoStreamWithoutSubscriber  no Subscribe; after 5 polls nB received zero /local/events requests
// TestSilentStreamDetected     nB's events handler sends a snapshot then blocks without pings ->
//                              within 1s Peers() shows nB "offline" and a "machines" event arrives               (Review Focus 4)
// TestReconnects               close nB's server, wait for "offline", start a new server for nB -> state returns to "online" and a fresh "snapshot" arrives
// TestCacheSurvivesRestart     relay a snapshot, stop the mesh, start a new Mesh on the same CacheDir with nB unreachable ->
//                              subscriber gets a "snapshot" for nB with "stale": true and Peers() shows nB "offline"
// TestTailscaleDown            fake.Set(Status{}, ErrUnavailable) -> all peers "offline", one "machines" event
// TestForward                  Forward("nB") proxies POST /api/v1/m/nB/nodes to nB's /api/v1/local/nodes -> 201; Forward("nZ") -> false

// canvas_test.go
// TestMachinesListsSelfFirst
// TestEventsMergesLocalAndPeers  first local "snapshot" has machine == self id
// TestWriteToSelf                POST /api/v1/m/<self>/nodes -> 201, node present in the local store
// TestWriteToOfflinePeer         POST /api/v1/m/nZ/nodes -> 502 code "offline"
// TestForwardStripsCookie        the peer handler sees no Cookie and no Origin header
```

- [ ] **Step 2: Run to verify failure** — `go test ./internal/mesh/ ./internal/server/` — Expected: FAIL.
- [ ] **Step 3: Implement.** One goroutine per peer stream, all owned by `Run`'s context. `Forward` uses `httputil.ReverseProxy` with `FlushInterval: -1`.
- [ ] **Step 4: Run tests with the race detector** — `go test -race ./internal/mesh/ ./internal/server/` — Expected: PASS.
- [ ] **Step 5: Commit** — `feat: add peer discovery, event relay and write forwarding`

---

### Task 7: Daemon

**Files:**
- Create: `internal/daemon/daemon.go`, `internal/daemon/identity.go`, `internal/daemon/paths.go`, `internal/web/embed.go`, `internal/web/dist/index.html` (placeholder), `cmd/agenttree/main.go`
- Test: `internal/daemon/daemon_test.go`

**Interfaces:**
- Consumes: everything above
- Produces:

```go
package daemon

type Options struct {
	DataDir      string
	Port         int            // default 7717
	LoopbackAddr string         // default "127.0.0.1:<Port>"; tests use "127.0.0.1:0"
	Source       tailnet.Source
	Web          fs.FS
	Version      string
	Retry        time.Duration  // default 5s
	Ready        func(loopbackURL string) // called once the loopback listener is serving; may be nil
}
func Run(ctx context.Context, o Options) error
func DefaultDataDir() (string, error)
```

Behavior:

- **Identity.** `settings.json` holds `{machine, user, name, dnsName}` from the last successful `Status`. With no cached identity and Tailscale unavailable, `Run` logs `waiting for Tailscale` once and retries every `Retry`. With a cached identity it starts at once.
- **Listeners.** Loopback always. The tailnet listener binds `<Self.IP>:<Port>`; it is opened when Tailscale becomes available and reopened when the IP changes. A loopback bind failure returns an error containing `AgentTree is already running or port <Port> is in use`.
- **Hosts.** Loopback accepts `127.0.0.1:<port>` and `localhost:<port>`. Tailnet accepts `<IP>:<Port>`, `<Name>:<Port>` and `<DNSName>:<Port>`.
- **Web.** `GET /` and unknown non-API paths serve `index.html` from `Web`; other files are served by name.
- **Logging.** `cmd/agenttree` writes to `<DataDir>/agenttree.log`, truncating it at start when it exceeds 10 MiB.
- **`cmd/agenttree`.** `run` calls `daemon.Run` with `tailnet.NewCLI()`; `open` reads the token file and opens `http://127.0.0.1:7717/?token=<token>` in the default browser; `version` prints the version set with `-ldflags -X`. `start`, `install` and `uninstall` arrive in Task 9.

- [ ] **Step 1: Write failing tests**

Two daemons run in one process. Daemon A has `Self.IP` `127.0.0.2`, daemon B `127.0.0.3`, same port, same user 7, each with its own `Fake` listing the other as an online peer and `Users` mapping `127.0.0.1`, `127.0.0.2` and `127.0.0.3` to 7 (the source address of a loopback connection differs between systems).

```go
// TestTwoDaemonsSeeEachOther   GET A /api/v1/machines (with A's token) -> 2 machines, both "online"
// TestCrossMachineWrite        POST A /api/v1/m/<B id>/nodes a load node hosted on B -> 201; B's local nodes has 2 nodes;
//                              A's /api/v1/events stream delivers a "node" event with machine == B id
// TestPeerLoss                 cancel B -> A's stream delivers "machines" with B "offline"; B's nodes still arrive as a stale snapshot to a new subscriber
// TestForeignUserRejected      B's fake maps all three addresses to user 9 -> GET http://127.0.0.3:<port>/api/v1/local/info returns 403 code "identity"
// TestLoopbackNeedsToken       GET A loopback /api/v1/machines without token -> 401
// TestStartsWithoutTailscaleUsingCache   run once with a working fake, stop; run again with ErrUnavailable ->       (Review Focus 1)
//                              Ready is called, loopback /api/v1/local/nodes returns the saved nodes, /api/v1/machines lists only self
// TestWaitsForFirstIdentity    fresh DataDir, fake starts ErrUnavailable, Retry 20ms -> Ready not called within 100ms;
//                              fake.Set(working) -> Ready called within 1s                                           (Review Focus 1)
// TestTailnetListenerFollowsIP fake changes Self.IP from 127.0.0.2 to 127.0.0.4 -> a request to 127.0.0.4:<port> succeeds within 1s
// TestPortInUse                hold the loopback port, Run -> error contains "already running or port"
// TestServesIndex              GET / with token cookie -> 200 body from Web; GET /some/route -> same body
```

- [ ] **Step 2: Run to verify failure** — `go test ./internal/daemon/` — Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run all tests with the race detector** — `go test -race ./...` — Expected: PASS.
- [ ] **Step 5: Verify by hand on this machine**

Run: `go run ./cmd/agenttree run` in one terminal, then `go run ./cmd/agenttree open`.
Expected: the browser shows the placeholder page; `curl -H "Authorization: Bearer <token>" http://127.0.0.1:7717/api/v1/machines` lists this computer as `self`; `curl http://<this machine's LAN IP>:7717/` fails to connect.

- [ ] **Step 6: Commit** — `feat: assemble daemon with loopback and tailnet listeners`

---

### Task 8: Canvas

**Files:**
- Create: `web/package.json`, `web/vite.config.ts`, `web/tsconfig.json`, `web/playwright.config.ts`, `web/index.html`
- Create: `web/src/main.tsx`, `web/src/graph.ts`, `web/src/api.ts`, `web/src/i18n.ts`, `web/src/Canvas.tsx`, `web/src/nodes/ComputerNode.tsx`, `web/src/nodes/LoadNode.tsx`, `web/src/styles.css`
- Test: `web/src/graph.test.ts`, `web/tests/e2e/canvas.spec.ts`
- Modify: `.github/workflows/ci.yml` (add `npm ci`, `npm run typecheck`, `npm test`, `npm run build`, `npx playwright test`)

**Interfaces:**
- Consumes: `GET /api/v1/machines`, `GET /api/v1/events`, `/api/v1/m/{machine}/nodes[/{id}]`, and the event and JSON shapes from Tasks 4 to 6
- Produces: `npm run build` writes to `../internal/web/dist`

```ts
// graph.ts
export type State = {
  machines: Record<string, Machine>;              // by id; Machine mirrors /api/v1/machines items
  nodes: Record<string, Record<string, Node>>;    // machine id -> node id -> node
  metrics: Record<string, Metrics>;               // machine id -> latest snapshot
};
export const empty: State;
export function reduce(s: State, e: ServerEvent): State;   // pure; returns a new object
export function toFlow(s: State): { nodes: FlowNode[]; edges: FlowEdge[] };
export function formatBytes(n: number): string;            // below 1 GiB "512 MB", otherwise "1.5 GB"
```

`toFlow` rules: a flow node's id is `<machine>/<node id>`; each input ref becomes an edge from `<ref.machine>/<ref.node>` to the node; a node whose machine is not `online` has `data.offline = true` and `draggable = false`; when two machines share a `name`, both Computer nodes show `dnsName` under the title.

Canvas behavior:

| Action | Request |
|---|---|
| Drag a node, on release | `PATCH /api/v1/m/<machine>/nodes/<id>` with `position` |
| Drag from a Computer's `host` handle to empty canvas | Menu with "Load"; choosing it sends `POST /api/v1/m/<that machine>/nodes` with the drop position and the host ref |
| Drag from a different Computer's `host` handle onto a Load node's `host` input | Move: `POST` to the new machine, then `DELETE` on the old one. If the `POST` fails, nothing is deleted |
| Double-click a title, type, Enter | `PATCH` with `title` |
| Select a node, press Delete | `DELETE`. Not offered for Computer nodes |

A failed request shows the server's `message` in a dismissible bar and leaves the canvas as the server last reported it. The event stream reconnects automatically (`EventSource`); while it is down a "Reconnecting" bar is shown. Language is Traditional Chinese when `navigator.language` starts with `zh`, otherwise English. Test IDs: `node-computer`, `node-load`, `metric-cpu`, `metric-memory`, `metric-gpu`, `metric-vram`, `error-bar`.

Load node face: CPU percent, memory used and total, GPU percent, VRAM used and total. A null value shows "Not available". An `incompatible` machine's Computer node shows which side must update: the one with the lower `protocol`.

- [ ] **Step 1: Scaffold and write failing unit tests**

```ts
// graph.test.ts
// reduce: "snapshot" for nB replaces only nB's nodes and leaves nA's nodes untouched
// reduce: "node" upserts one node; "node.deleted" removes it
// reduce: "machines" marking nB offline keeps nB's nodes
// reduce: "metrics" stores the snapshot under its machine
// reduce: returns a new object and does not mutate its input (Object.freeze the input)
// toFlow: a load node on nB yields edge "nB/computer" -> "nB/<id>"
// toFlow: nodes of an offline machine have data.offline === true and draggable === false
// toFlow: two machines named "alpha" both carry their dnsName; a uniquely named machine does not   (Review Focus 5)
// formatBytes: 536870912 -> "512 MB"; 1610612736 -> "1.5 GB"
```

- [ ] **Step 2: Run to verify failure** — `cd web && npm test` — Expected: FAIL, `reduce` not exported.
- [ ] **Step 3: Implement `graph.ts`, `api.ts`, `i18n.ts`; run `npm test`** — Expected: PASS.
- [ ] **Step 4: Write failing end-to-end tests**

Playwright serves the Vite build and fulfils `/api/v1/machines` and `/api/v1/events` with fixtures through `page.route`.

```ts
// canvas.spec.ts
// two machines online -> two elements with test id node-computer
// a load node with metrics {cpuPercent: 37, memoryUsedBytes: 1610612736, gpu: null} -> metric-cpu "37%", metric-memory contains "1.5 GB", metric-gpu "Not available"
// machine nB offline with a stale snapshot -> its nodes have class "offline"; pressing Delete on its load node sends no request
// drag from nB's host handle to empty canvas, choose "Load" -> one POST to /api/v1/m/nB/nodes whose body has inputs.host[0].machine === "nB"
// POST answered 502 {"error":{"code":"offline","message":"Computer is offline"}} -> error-bar shows "Computer is offline"
// two machines both named "alpha" -> both DNS names are visible                                         (Review Focus 5)
// navigator.language "zh-TW" -> the menu item reads "負載"
```

- [ ] **Step 5: Run to verify failure** — `npx playwright test` — Expected: FAIL.
- [ ] **Step 6: Implement the components; run `npm run typecheck && npm test && npx playwright test`** — Expected: PASS.
- [ ] **Step 7: Build and check in the real daemon**

Run: `cd web && npm run build`, then `go run ./cmd/agenttree run` and `go run ./cmd/agenttree open`.
Expected: this computer's Computer node is visible; dragging from its handle and choosing Load adds a Load node whose CPU value changes every second; the node is still there after restarting the daemon.

- [ ] **Step 8: Commit** — `feat: add canvas with computer and load nodes`

---

### Task 9: Installation and release

**Files:**
- Create: `internal/install/install.go`, `internal/install/install_windows.go`, `internal/install/install_linux.go`
- Create: `scripts/install.ps1`, `scripts/install.sh`, `.github/workflows/release.yml`, `README.md`, `README.zh-TW.md`
- Modify: `cmd/agenttree/main.go`
- Test: `internal/install/install_test.go`, `internal/install/install_windows_test.go`

**Interfaces:**
- Produces:

```go
package install

func Install(exe string) (installed string, err error) // copies exe, registers start at sign-in, returns the installed path
func Uninstall() error                                 // removes the registration and the copied binary; keeps the data folder
func StartDetached(exe string) error                   // starts "<exe> run" with no console and returns
func unitFile(exe string) string                       // Linux systemd user unit text
```

| System | Binary location | Start at sign-in |
|---|---|---|
| Windows | `%LOCALAPPDATA%\AgentTree\agenttree.exe` | `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`, value `AgentTree` = `"<path>" start` |
| Linux | `~/.local/bin/agenttree` | `~/.config/systemd/user/agenttree.service`, then `systemctl --user daemon-reload` and `enable --now agenttree` |

`agenttree install`: fail with `Tailscale is not signed in. Sign in, then run this command again.` when `Source.Status` is unavailable; otherwise install, start the daemon, wait up to 10 seconds for `GET /api/v1/local/info`, and run `open`. Installing over a running copy stops it first (Windows: terminate the process holding the installed path; Linux: `systemctl --user stop`). No administrator rights are requested at any point.

`scripts/install.ps1` and `install.sh`: download the binary for the current system and `SHA256SUMS` from the latest GitHub release of `ShiQu1218/AgentTree`, stop on a checksum mismatch, then run `agenttree install`.

`release.yml`: on a `v*` tag, build the web canvas, build the three targets with the version in `-ldflags`, write `SHA256SUMS`, and attach everything to a draft release.

- [ ] **Step 1: Write failing tests**

```go
// TestUnitFile             unitFile("/home/u/.local/bin/agenttree") contains "ExecStart=/home/u/.local/bin/agenttree run",
//                          "Restart=on-failure" and "WantedBy=default.target"
// TestCopyReplacesExisting Install's copy step overwrites an older file and keeps the executable bit (Linux)
// Windows only:
// TestRunKeyRoundTrip      register under a test value name -> the value reads `"<path>" start`; unregister -> the value is gone
```

- [ ] **Step 2: Run to verify failure** — `go test ./internal/install/` — Expected: FAIL.
- [ ] **Step 3: Implement.** Port the detached, windowless start from `D:\Develop\Raspberry Agent\internal\agent\process\process_windows.go`.
- [ ] **Step 4: Run tests and all three builds** — Expected: PASS.
- [ ] **Step 5: Write the READMEs.** Requirements, the two one-line install commands, what appears on the canvas, how to uninstall, and the security model from spec section 9 in three sentences.
- [ ] **Step 6: Verify on real hardware**

On this Windows machine: `go build -o agenttree.exe ./cmd/agenttree && .\agenttree.exe install`. Expected: the canvas opens with this computer; after signing out and in again the daemon is running with no console window. On a second tailnet machine (Windows or the Raspberry Pi), copy the matching binary and run `agenttree install`. Expected: each canvas shows both computers within 10 seconds; a Load node created on one is visible on the other; shutting one down greys out its nodes on the other within 45 seconds. Record the results in `docs/verification/phase-1.md`.

- [ ] **Step 7: Commit** — `feat: add installer, release workflow and documentation`
