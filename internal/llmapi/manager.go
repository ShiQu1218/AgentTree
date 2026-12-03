package llmapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/auth"
	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/resolve"
)

const (
	typeName      = "llm-api"
	llmPort       = "llm"
	defaultPort   = 7720
	minPort       = 1024
	maxPort       = 65535
	fallbackModel = "llm"     // exposed name for a backend that never published a model
	defaultAlias  = "default" // model name meaning the node's default; never a wire's exposed ID
)

// Endpoint is one URL a client may use to reach a node.
type Endpoint struct {
	Mode string `json:"mode"`
	// Kind is a stable ID the UI translates: local, tailnetIp, tailnetDns, tailscaleServe,
	// lan or public. Label is its English fallback for kinds the UI does not know.
	Kind  string `json:"kind"`
	Label string `json:"label"`
	URL   string `json:"url"`
	HTTPS bool   `json:"https"`
}

// ModelInfo is one wired LLM as clients see it.
type ModelInfo struct {
	ID            string `json:"id"`
	UpstreamModel string `json:"upstreamModel"`
	Source        string `json:"source"`
	Online        bool   `json:"online"`
	Default       bool   `json:"default"`
}

// NodeInfo answers Call("info"). APIKey is only filled for this computer's own canvas.
type NodeInfo struct {
	Running           bool        `json:"running"`
	Enabled           bool        `json:"enabled"`
	Access            string      `json:"access"`
	ListenAddrs       []string    `json:"listenAddrs"`
	Port              int         `json:"port"`
	APIKey            string      `json:"apiKey,omitempty"`
	APIKeyRestricted  bool        `json:"apiKeyRestricted,omitempty"`
	Endpoints         []Endpoint  `json:"endpoints"`
	PrimaryURL        string      `json:"primaryUrl"`
	CloudflaredCmd    string      `json:"cloudflaredCmd,omitempty"`
	TailscaleServeCmd string      `json:"tailscaleServeCmd,omitempty"`
	Models            []ModelInfo `json:"models"`
	Error             string      `json:"error,omitempty"`
}

// config is a node's parsed fields.
type config struct {
	enabled      bool
	access       string
	port         int
	publicURL    string // normalized, ends in /v1; "" when unset
	allowCors    bool
	defaultModel string
}

// wiredBackend is one wire on the llm input. ctx is cancelled when the wire is removed,
// goes offline or changes its apiBase, which ends the requests streaming through it.
type wiredBackend struct {
	ref           graph.Ref
	ctx           context.Context
	cancel        context.CancelFunc
	apiBase       string
	upstreamModel string // last known, kept while offline (ruling R3)
	exposedID     string
	online        bool
	apiRoot       string    // server root of a backend that lists more models; "" if none
	contextLength int       // context length to load models with; 0 = the server's default
	catalog       lmCatalog // what apiRoot listed last
	catalogAt     time.Time // when catalog was last fetched
}

// run is one set of listeners serving a node.
type run struct {
	srv       *http.Server
	listeners []net.Listener
	serving   sync.WaitGroup
	failed    atomic.Bool // a Serve loop ended on its own; the next Resolve rebinds
}

// instance is everything live for one llm-api node. All fields are guarded by Manager.mu;
// the proxy reads them under that lock.
type instance struct {
	cfg        config
	err        string // last config or bind error
	bound      string // bind key of run; "" when not running
	port       int    // the port actually bound
	run        *run
	connCtx    context.Context // base of every request on run; cancelled when run stops
	connCancel context.CancelFunc
	keyCtx     context.Context // cancelled when the API key is regenerated
	keyCancel  context.CancelFunc
	order      []graph.Ref // wires in wire order
	wires      map[graph.Ref]*wiredBackend
}

// Manager runs the listeners of every llm-api node on this computer.
type Manager struct {
	base       context.Context
	stopBase   context.CancelFunc
	keys       *KeyStore
	loaded     *KeyStore                 // per LM Studio engine ("<machine>/<node>"): the instance AgentTree loaded there
	loadLocks  map[string]chan struct{}  // per engine; guarded by mu
	inflight   map[string]map[string]int // per engine: requests in progress per upstream model; guarded by mu
	unloading  map[string]bool           // engines whose own model is being swapped out; guarded by mu
	switching  map[string]bool           // engines with a switch unload in progress; guarded by mu
	idle       chan struct{}             // closed and replaced whenever a request ends; guarded by mu
	loadedAt   *KeyStore                 // per engine: the loadRecord of what loaded holds
	reserved   []int
	tailnetIP  func() string
	tailnetDNS func() string
	engine     atomic.Pointer[resolve.Engine]
	self       string         // this machine's ID; set by Register, guarded by mu
	tunnelPort int            // the daemon's loopback port serving /t/; 0 = any. Guarded by mu
	wg         sync.WaitGroup // every Serve goroutine

	// allowEphemeralPort lets tests bind port 0.
	allowEphemeralPort bool

	mu        sync.Mutex
	instances map[string]*instance
	closed    bool
}

// New loads the API keys in dir. reservedPorts are the daemon's own ports, which a node may not take.
func New(ctx context.Context, dir string, reservedPorts []int, tailnetIP, tailnetDNS func() string) (*Manager, error) {
	keys, err := LoadKeys(dir)
	if err != nil {
		return nil, err
	}
	loaded, err := loadStore(dir, loadedFile)
	if err != nil {
		return nil, err
	}
	loadedAt, err := loadStore(dir, loadedAtFile)
	if err != nil {
		return nil, err
	}
	base, stop := context.WithCancel(ctx)
	return &Manager{
		base: base, stopBase: stop, keys: keys, loaded: loaded, loadLocks: map[string]chan struct{}{}, inflight: map[string]map[string]int{}, unloading: map[string]bool{}, switching: map[string]bool{}, idle: make(chan struct{}), loadedAt: loadedAt, reserved: slices.Clone(reservedPorts),
		tailnetIP: tailnetIP, tailnetDNS: tailnetDNS, instances: map[string]*instance{},
	}, nil
}

// Register makes the Manager the runtime of the built-in llm-api type. self is this
// machine's ID; wires from other machines must come through a tunnel route.
func (m *Manager) Register(reg *resolve.Registry, engine *resolve.Engine, self string) error {
	m.mu.Lock()
	m.self = self
	m.mu.Unlock()
	m.engine.Store(engine)
	typ, ok := reg.Type(typeName)
	if !ok {
		return errors.New("llmapi: the llm-api type is not registered")
	}
	return reg.Register(typ, m)
}

// SetTunnelPort pins remote wires to the daemon's /t/ consumer route on this loopback port (R6).
// The daemon always sets it; 0 (the default) accepts a /t/ route on any loopback port.
func (m *Manager) SetTunnelPort(port int) {
	m.mu.Lock()
	m.tunnelPort = port
	m.mu.Unlock()
}

func statusResult(state, message string) resolve.Result {
	return resolve.Result{Status: resolve.Status{State: state, Message: message}}
}

// Resolve applies a node's fields and wires. It binds or closes listeners synchronously;
// both take milliseconds, and closing never waits for in-flight requests.
func (m *Manager) Resolve(_ context.Context, r resolve.Request) (resolve.Result, error) {
	cfg, cfgErr := parseConfig(r.Node.Fields, m.reserved, m.allowEphemeralPort)
	var tailIP string
	if cfgErr == nil && cfg.enabled && cfg.access == accessTailnet {
		tailIP = m.tailnetIP()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return statusResult(resolve.StateError, "The LLM API is shutting down."), nil
	}
	inst := m.instanceLocked(r.Node.ID)
	m.unloadSwitchedLocked(r.Inputs[llmPort])
	inst.reconcileWires(m.base, m.self, m.tunnelPort, r.Inputs[llmPort])
	inst.cfg = cfg
	fail := func(msg string) (resolve.Result, error) {
		inst.stopRun()
		inst.err = msg
		return statusResult(resolve.StateError, msg), nil
	}
	switch {
	case cfgErr != nil:
		return fail(cfgErr.Error())
	case !cfg.enabled:
		inst.stopRun()
		inst.err = ""
		return statusResult(resolve.StateOK, "Off. Turn on Enabled to serve the API."), nil
	}
	if _, err := m.keys.Ensure(r.Node.ID); err != nil {
		return fail("Could not create the API key: " + err.Error())
	}
	hosts, err := bindHosts(cfg.access, tailIP)
	if err != nil {
		return fail(err.Error())
	}
	key := fmt.Sprintf("%d|%s", cfg.port, strings.Join(hosts, ","))
	if inst.run == nil || inst.bound != key || inst.run.failed.Load() {
		inst.stopRun()
		if err := m.startLocked(r.Node.ID, inst, cfg.port, hosts); err != nil {
			return fail(err.Error())
		}
		inst.bound = key
	}
	inst.err = ""
	return statusResult(resolve.StateOK, fmt.Sprintf("Serving %d model(s) on %s.", len(inst.order), strings.Join(listenAddrs(inst.run), ", "))), nil
}

// bindHosts are the addresses a mode listens on. Tailnet also listens on loopback so that
// `tailscale serve` can front it with HTTPS.
func bindHosts(access, tailIP string) ([]string, error) {
	switch access {
	case accessTailnet:
		if tailIP == "" {
			return nil, errors.New("Tailscale has no address on this computer. Start Tailscale, or choose another access mode.")
		}
		return []string{tailIP, "127.0.0.1"}, nil
	case accessLAN:
		return []string{"0.0.0.0"}, nil
	default:
		return []string{"127.0.0.1"}, nil
	}
}

func (m *Manager) instanceLocked(nodeID string) *instance {
	if inst, ok := m.instances[nodeID]; ok {
		return inst
	}
	inst := &instance{wires: map[graph.Ref]*wiredBackend{}}
	inst.keyCtx, inst.keyCancel = context.WithCancel(m.base)
	m.instances[nodeID] = inst
	return inst
}

// startLocked binds every host, or none: a failed bind closes the ones already open.
func (m *Manager) startLocked(nodeID string, inst *instance, port int, hosts []string) error {
	var lns []net.Listener
	for _, host := range hosts {
		ln, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(port)))
		if err != nil {
			for _, l := range lns {
				_ = l.Close()
			}
			return fmt.Errorf("Could not listen on %s: %w", net.JoinHostPort(host, strconv.Itoa(port)), err)
		}
		if port == 0 { // tests only, one host: the kernel picks the port free on this host, not on the next
			port = ln.Addr().(*net.TCPAddr).Port
		}
		lns = append(lns, ln)
	}
	connCtx, connCancel := context.WithCancel(m.base)
	rn := &run{listeners: lns, srv: &http.Server{
		Handler:           m.handler(nodeID),
		BaseContext:       func(net.Listener) context.Context { return connCtx },
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}}
	for _, ln := range lns {
		m.wg.Add(1)
		rn.serving.Add(1)
		go func() {
			defer m.wg.Done()
			defer rn.serving.Done()
			err := rn.srv.Serve(ln)
			if errors.Is(err, http.ErrServerClosed) {
				return
			}
			// Never take m.mu here: stopRun waits for this goroutine while holding it.
			rn.failed.Store(true)
			slog.Warn("llm-api listener stopped", "node", nodeID, "addr", ln.Addr().String(), "err", err)
			if e := m.engine.Load(); e != nil {
				e.Emit(nodeID, statusResult(resolve.StateError, "The listener on "+ln.Addr().String()+" stopped: "+err.Error()))
			}
		}()
	}
	inst.run, inst.port, inst.connCtx, inst.connCancel = rn, port, connCtx, connCancel
	return nil
}

// stopRun closes the listeners and every open connection. It waits only for the Serve
// loops, which return as soon as their listener closes, never for handlers.
func (inst *instance) stopRun() {
	if inst.connCancel != nil {
		inst.connCancel()
	}
	rn := inst.run
	inst.run, inst.bound, inst.connCtx, inst.connCancel = nil, "", nil, nil
	if rn == nil {
		return
	}
	_ = rn.srv.Close()
	for _, ln := range rn.listeners {
		_ = ln.Close()
	}
	rn.serving.Wait()
}

// stopAll ends everything of a node that is going away.
func (inst *instance) stopAll() {
	inst.stopRun()
	inst.keyCancel()
	for _, w := range inst.wires {
		w.cancel()
	}
}

func listenAddrs(rn *run) []string {
	if rn == nil {
		return []string{}
	}
	out := make([]string, len(rn.listeners))
	for i, ln := range rn.listeners {
		out[i] = ln.Addr().String()
	}
	return out
}

// llmOffer is an llm offer after tunnel delivery:
// {"apiBase": "<url>", "apiRoot": "<url>", "model": "<name>", "contextLength": <n>}.
type llmOffer struct {
	apiBase, apiRoot, model string // apiRoot is "" when missing or not allowed
	contextLength           int
	ok                      bool
}

func parseOffer(raw json.RawMessage, remote bool, tunnelPort int) llmOffer {
	if len(raw) == 0 {
		return llmOffer{}
	}
	var o struct {
		APIBase       any    `json:"apiBase"`
		APIRoot       any    `json:"apiRoot"`
		Model         string `json:"model"`
		ContextLength any    `json:"contextLength"` // a template expands it to text
	}
	if json.Unmarshal(raw, &o) != nil {
		return llmOffer{}
	}
	out := llmOffer{model: o.Model}
	out.apiBase, _ = o.APIBase.(string) // an undelivered {"$tunnel": ...} is not reachable from here
	if root, _ := o.APIRoot.(string); validAPIBase(root, remote, tunnelPort) != nil {
		out.apiRoot = root
	}
	switch v := o.ContextLength.(type) {
	case float64:
		out.contextLength = int(v)
	case string:
		out.contextLength, _ = strconv.Atoi(strings.TrimSpace(v))
	}
	out.contextLength = max(out.contextLength, 0)
	// A backend outside loopback, on the daemon's control API, or (remote) outside a tunnel
	// route counts as offline (SSRF).
	out.ok = validAPIBase(out.apiBase, remote, tunnelPort) != nil
	return out
}

// reconcileWires keeps the context of every unchanged online wire and cancels the rest (B3).
func (inst *instance) reconcileWires(base context.Context, self string, tunnelPort int, inputs []resolve.Input) {
	next := make(map[graph.Ref]*wiredBackend, len(inputs))
	order := make([]graph.Ref, 0, len(inputs))
	for _, in := range inputs {
		if _, dup := next[in.Ref]; dup {
			continue
		}
		w := inst.wires[in.Ref]
		if w == nil {
			w = &wiredBackend{ref: in.Ref}
			w.ctx, w.cancel = context.WithCancel(base)
			w.cancel() // offline until it publishes
		}
		o := parseOffer(in.Offer, in.Ref.Machine != self, tunnelPort)
		apiBase, apiRoot, model, ok := o.apiBase, o.apiRoot, o.model, o.ok
		w.contextLength = o.contextLength
		switch {
		case ok && (!w.online || w.apiBase != apiBase):
			w.cancel()
			w.ctx, w.cancel = context.WithCancel(base)
		case !ok:
			w.cancel()
		}
		w.online = ok
		if !ok || w.apiRoot != apiRoot {
			w.apiRoot, w.catalog, w.catalogAt = apiRoot, lmCatalog{}, time.Time{}
		}
		if ok {
			w.apiBase, w.upstreamModel = apiBase, model
		} else if model != "" { // a refused apiBase still names its model
			w.upstreamModel = model
		}
		next[in.Ref] = w
		order = append(order, in.Ref)
	}
	for ref, w := range inst.wires {
		if next[ref] == nil {
			w.cancel()
		}
	}
	inst.wires, inst.order = next, order
	assignModelIDs(order, next)
}

func short(s string) string { return s[:min(6, len(s))] }

// assignModelIDs names every wire, online or not, in wire order: the first wire publishing a
// model gets its bare name, later ones "<model>@<first 6 of node ID>", widened with the machine
// (and then full IDs and port) only when that still collides. Offline wires keep their slot
// so the IDs of the others never drift (R3, R5).
func assignModelIDs(order []graph.Ref, wires map[graph.Ref]*wiredBackend) {
	taken := map[string]bool{defaultAlias: true}
	for _, ref := range order {
		w := wires[ref]
		name := w.upstreamModel
		if name == "" {
			name = fallbackModel
		}
		for _, id := range []string{
			name,
			name + "@" + short(ref.Node),
			name + "@" + short(ref.Node) + "." + short(ref.Machine),
			name + "@" + ref.Node + "." + ref.Machine + "." + ref.Port,
		} {
			if !taken[id] {
				w.exposedID = id
				break
			}
		}
		taken[w.exposedID] = true
	}
}

// defaultWire is what model "default" means: the online wire named by defaultModel, else
// (no defaultModel set) the first online wire. Nil when that wire is offline or missing, so
// a chosen default never silently switches to another model.
func (inst *instance) defaultWire() *wiredBackend {
	want := inst.cfg.defaultModel
	for _, ref := range inst.order {
		w := inst.wires[ref]
		if w.online && (want == "" || want == defaultAlias || w.exposedID == want) {
			return w
		}
	}
	return nil
}

// Remove stops a deleted node and forgets its key.
func (m *Manager) Remove(nodeID string) {
	m.mu.Lock()
	if inst, ok := m.instances[nodeID]; ok {
		delete(m.instances, nodeID)
		inst.stopAll()
	}
	m.mu.Unlock()
	if err := m.keys.Delete(nodeID); err != nil {
		slog.Warn("llm-api key not deleted", "node", nodeID, "err", err)
	}
}

// NotifyNetworkChange refreshes every node, so the next Resolve rebinds listeners whose
// address moved or whose Serve loop died (run.failed).
func (m *Manager) NotifyNetworkChange() {
	m.mu.Lock()
	ids := make([]string, 0, len(m.instances))
	for id := range m.instances {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	if e := m.engine.Load(); e != nil && len(ids) > 0 {
		e.Refresh(ids...)
	}
}

// Shutdown closes every listener and connection and waits for the Serve loops.
func (m *Manager) Shutdown() {
	m.mu.Lock()
	m.closed = true
	for id, inst := range m.instances {
		inst.stopAll()
		delete(m.instances, id)
	}
	m.mu.Unlock()
	m.stopBase()
	m.wg.Wait()
}

// Call answers "info" and "regenerate". Only this computer's own canvas sees or rotates the key (S1).
func (m *Manager) Call(ctx context.Context, node graph.Node, name string, _ json.RawMessage) (json.RawMessage, error) {
	switch name {
	case "info":
		ni, err := m.info(ctx, node)
		if err != nil {
			return nil, err
		}
		return json.Marshal(ni)
	case "regenerate":
		if !auth.IsLoopbackContext(ctx) {
			return nil, errors.New("only this computer's own canvas can regenerate the API key")
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		key, err := m.keys.Regenerate(node.ID)
		if err != nil {
			return nil, err
		}
		if inst, ok := m.instances[node.ID]; ok {
			inst.keyCancel() // ends streams authorized by the old key (B3)
			inst.keyCtx, inst.keyCancel = context.WithCancel(m.base)
		}
		return json.Marshal(map[string]string{"apiKey": key})
	}
	return nil, resolve.ErrNoCall
}

func (m *Manager) info(ctx context.Context, node graph.Node) (NodeInfo, error) {
	cfg, cfgErr := parseConfig(node.Fields, m.reserved, m.allowEphemeralPort)
	tailIP, tailDNS := m.tailnetIP(), strings.TrimSuffix(m.tailnetDNS(), ".")
	var lan []string
	if cfg.access == accessLAN {
		lan = lanIPv4s(tailIP)
	}
	ni := NodeInfo{Enabled: cfg.enabled, Access: cfg.access, Port: cfg.port, ListenAddrs: []string{}, Models: []ModelInfo{}}
	if loopback := auth.IsLoopbackContext(ctx); loopback {
		key, err := m.keys.Ensure(node.ID)
		if err != nil {
			return NodeInfo{}, err
		}
		ni.APIKey = key
	} else {
		ni.APIKeyRestricted = true
	}

	m.mu.Lock()
	if inst, ok := m.instances[node.ID]; ok {
		ni.Error = inst.err
		if inst.run != nil {
			ni.Running, ni.Port, ni.ListenAddrs = true, inst.port, listenAddrs(inst.run)
		}
		def := inst.defaultWire()
		for _, ref := range inst.order {
			w := inst.wires[ref]
			ni.Models = append(ni.Models, ModelInfo{ID: w.exposedID, UpstreamModel: w.upstreamModel, Source: ref.Machine + "/" + ref.Node, Online: w.online, Default: w == def})
		}
	}
	m.mu.Unlock()
	if cfgErr != nil {
		ni.Error = cfgErr.Error()
	}

	if cfg.access != accessTailnet && cfg.access != accessLAN {
		tailIP, tailDNS = "", ""
	}
	ni.Endpoints, ni.PrimaryURL = buildEndpoints(cfg, ni.Port, tailIP, tailDNS, lan)
	loop := "http://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(ni.Port))
	switch cfg.access {
	case accessCloudflare:
		ni.CloudflaredCmd = "cloudflared tunnel --url " + loop
	case accessTailnet:
		ni.TailscaleServeCmd = fmt.Sprintf("tailscale serve --bg --https=%d %s", tailscaleServePort, loop)
	}
	return ni, nil
}

// parseConfig reads the node's fields over the type defaults. On error the returned
// config still holds every field that parsed.
func parseConfig(fields map[string]any, reserved []int, allowEphemeral bool) (config, error) {
	c := config{access: accessTailnet, port: defaultPort}
	var errs []error
	boolField := func(name string, dst *bool) {
		if v, ok := fields[name]; ok && v != nil {
			if b, ok := v.(bool); ok {
				*dst = b
			} else {
				errs = append(errs, fmt.Errorf("%s must be true or false", name))
			}
		}
	}
	stringField := func(name string) (string, bool) {
		v, ok := fields[name]
		if !ok || v == nil {
			return "", false
		}
		s, ok := v.(string)
		if !ok {
			errs = append(errs, fmt.Errorf("%s must be text", name))
		}
		return s, ok
	}
	boolField("enabled", &c.enabled)
	boolField("allowCors", &c.allowCors)
	if s, ok := stringField("access"); ok {
		switch s {
		case accessTailnet, accessLAN, accessCloudflare, accessLocal:
			c.access = s
		default:
			errs = append(errs, fmt.Errorf("access %q is not one of tailnet, lan, cloudflare, local", s))
		}
	}
	if s, ok := stringField("publicUrl"); ok {
		if u, err := normalizePublicURL(s); err != nil {
			errs = append(errs, err)
		} else {
			c.publicURL = u
		}
	}
	if s, ok := stringField("defaultModel"); ok {
		c.defaultModel = strings.TrimSpace(s)
	}
	if v, ok := fields["port"]; ok && v != nil {
		if p, err := parsePort(v, reserved, allowEphemeral); err != nil {
			errs = append(errs, err)
		} else {
			c.port = p
		}
	}
	return c, errors.Join(errs...)
}

func parsePort(v any, reserved []int, allowEphemeral bool) (int, error) {
	var p int
	switch n := v.(type) {
	case float64:
		if n != math.Trunc(n) || n < 0 || n > maxPort {
			return 0, fmt.Errorf("port must be a whole number from %d to %d", minPort, maxPort)
		}
		p = int(n)
	case int:
		p = n
	default:
		return 0, fmt.Errorf("port must be a number from %d to %d", minPort, maxPort)
	}
	switch {
	case p == 0 && allowEphemeral:
		return 0, nil
	case p < minPort || p > maxPort:
		return 0, fmt.Errorf("port must be from %d to %d", minPort, maxPort)
	case slices.Contains(reserved, p):
		return 0, fmt.Errorf("port %d is used by AgentTree itself; choose another", p)
	}
	return p, nil
}

// hostPolicy returns what the node's listener accepts in the Host header.
func (m *Manager) hostPolicy(nodeID string) hostPolicy {
	m.mu.Lock()
	var cfg config
	port := -1
	if inst, ok := m.instances[nodeID]; ok {
		cfg, port = inst.cfg, inst.port
	}
	m.mu.Unlock()
	p := hostPolicy{access: cfg.access, port: port, publicHost: publicHostname(cfg.publicURL)}
	if cfg.access == accessTailnet || cfg.access == accessLAN {
		p.tailnetIP, p.tailnetDNS = m.tailnetIP(), m.tailnetDNS()
	}
	return p
}
