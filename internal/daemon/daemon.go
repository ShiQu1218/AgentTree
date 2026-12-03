// Package daemon wires the store, mesh and HTTP servers into one running program.
package daemon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"encoding/json"
	"github.com/ShiQu1218/AgentTree/internal/access"
	"github.com/ShiQu1218/AgentTree/internal/auth"
	"github.com/ShiQu1218/AgentTree/internal/cloudflare"
	"github.com/ShiQu1218/AgentTree/internal/event"
	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/install"
	"github.com/ShiQu1218/AgentTree/internal/llmapi"
	"github.com/ShiQu1218/AgentTree/internal/mesh"
	"github.com/ShiQu1218/AgentTree/internal/metrics"
	"github.com/ShiQu1218/AgentTree/internal/plugin"
	"github.com/ShiQu1218/AgentTree/internal/resolve"
	"github.com/ShiQu1218/AgentTree/internal/screen"
	"github.com/ShiQu1218/AgentTree/internal/server"
	"github.com/ShiQu1218/AgentTree/internal/session"
	"github.com/ShiQu1218/AgentTree/internal/store"
	"github.com/ShiQu1218/AgentTree/internal/tailnet"
	"github.com/ShiQu1218/AgentTree/internal/tunnel"
)

const (
	DefaultPort = 7717

	defaultRetry      = 5 * time.Second
	tailnetFailLimit  = 3 // failed Tailscale polls in a row before the tailnet listener and address are dropped
	metricsInterval   = time.Second
	readHeaderTimeout = 10 * time.Second
)

type Options struct {
	DataDir      string
	Port         int            // default 7717
	LoopbackAddr string         // default "127.0.0.1:<Port>"
	Source       tailnet.Source // required
	// Cloudflare links peers through Cloudflare Tunnel; nil reads cloudflare.json in DataDir.
	Cloudflare *cloudflare.Config
	PeerClient *http.Client // optional transport for peer connections
	Web        fs.FS
	Version    string
	Retry      time.Duration // how often Tailscale is asked; default 5s
	Poll       time.Duration // mesh poll; default 5s
	Idle       time.Duration // peer stream idle limit; default 45s
	Ping       time.Duration // event stream ping; default 15s
	Ready      func(loopbackURL string)
	// Setup runs once before the daemon serves. Node type providers (plugins,
	// engines, terminals) register their types here. ctx ends when the daemon stops.
	Setup           func(ctx context.Context, c Core) error
	Plugins         func() []plugin.Info // plugin inventory supplied by Setup's provider
	NodeLog         func(string) []string
	TestShell       bool // tests only: register test.shell; never exposed by the CLI
	InstallPlugin   func(context.Context, string, string, bool) (plugin.Info, error)
	UninstallPlugin func(string) error
	Elevation       func() install.ElevationStatus // nil: no administrator-mode setting
	SetElevation    func(enabled bool) error
}

// Core is what node type providers build on.
type Core struct {
	Self     string // this machine's ID
	DataDir  string
	Store    *store.Store
	Registry *resolve.Registry
	Engine   *resolve.Engine
	Sessions *session.Manager // terminal sessions; agents open theirs here so Terminal nodes can attach
	// ReleaseEngine unloads what llm-api nodes loaded on an engine node before it stops.
	ReleaseEngine func(nodeID string)
}

// quietPeers gives the engine peer events without load readings.
type quietPeers struct{ m *mesh.Mesh }

func (q quietPeers) Subscribe() (<-chan event.Event, func()) { return q.m.SubscribeQuiet() }

type daemon struct {
	o      Options
	source *latest

	mu       sync.Mutex
	id       identity
	ip       string // current Tailscale address, "" while unknown
	llmIP    string // ip as llm-api sees it: kept through short blips, moved only by watch
	tailnet  *http.Server
	loopPort string

	link       *cloudflare.Link // nil: Cloudflare is not used
	cloudflare *http.Server
}

// Run serves until ctx ends. It returns an error only when it cannot start.
func Run(ctx context.Context, o Options) error {
	if o.Source == nil {
		return errors.New("daemon: a Tailscale source is required")
	}
	if o.Port == 0 {
		o.Port = DefaultPort
	}
	if o.LoopbackAddr == "" {
		o.LoopbackAddr = net.JoinHostPort("127.0.0.1", strconv.Itoa(o.Port))
	}
	if o.Retry <= 0 {
		o.Retry = defaultRetry
	}
	if err := os.MkdirAll(o.DataDir, 0o700); err != nil {
		return fmt.Errorf("create data folder: %w", err)
	}
	token, err := auth.LoadOrCreateToken(o.DataDir)
	if err != nil {
		return err
	}
	d := &daemon{o: o, source: newLatest(o.Source), link: loadCloudflare(o)}
	standalone := d.link != nil && d.link.WithoutTailscale()
	if standalone {
		d.source = newLatest(noTailscale{})
	}
	listener, err := net.Listen("tcp", o.LoopbackAddr)
	if err != nil {
		return fmt.Errorf("AgentTree is already running or port %d is in use: %w", o.Port, err)
	}
	cleanupPID, err := writePID(o.DataDir)
	if err != nil {
		listener.Close()
		return fmt.Errorf("write daemon PID: %w", err)
	}
	defer cleanupPID()
	removeStaleMCPConfigs(o.DataDir)
	_, d.loopPort, _ = net.SplitHostPort(listener.Addr().String())
	standaloneCh := make(chan struct{}, 1)
	var handlerMu sync.RWMutex
	var handler http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/v1/local/standalone" {
			if _, ok := loadIdentity(o.DataDir); !ok {
				id, err := newIdentity("localhost")
				if err != nil {
					auth.Error(w, http.StatusInternalServerError, "identity", err.Error())
					return
				}
				if err := saveIdentity(o.DataDir, id); err != nil {
					auth.Error(w, http.StatusInternalServerError, "identity", err.Error())
					return
				}
			}
			select {
			case standaloneCh <- struct{}{}:
			default:
			}
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		_, err := d.source.Status(r.Context())
		reason := ""
		if err != nil {
			reason = err.Error()
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Refresh", "2")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", waitingCSP)
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(w, waitingPage(reason, tailnet.Cause(err)))
	})
	// Tunnel consumers (/t/) authorize by their random ID, not the canvas token; until tunnels exist they are not found.
	var consumer http.Handler = http.NotFoundHandler()
	loopAuth := auth.Middleware(auth.Config{Mode: auth.Loopback, Hosts: d.loopbackHosts, Token: token})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handlerMu.RLock()
		current := handler
		handlerMu.RUnlock()
		current.ServeHTTP(w, r)
	}))
	loopback := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !strings.HasPrefix(r.URL.Path, "/t/") {
				loopAuth.ServeHTTP(w, r)
				return
			}
			if !slices.Contains(d.loopbackHosts(), r.Host) || (r.Header.Get("Origin") != "" && r.Header.Get("Origin") != "http://"+r.Host) || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
				auth.Error(w, http.StatusForbidden, "host", "This address or origin is not accepted.")
				return
			}
			if r.Header.Get("Authorization") == "Bearer "+token {
				r = r.Clone(r.Context())
				r.Header.Del("Authorization")
			}
			handlerMu.RLock()
			current := consumer
			handlerMu.RUnlock()
			current.ServeHTTP(w, r)
		}),
		ReadHeaderTimeout: readHeaderTimeout,
	}
	served := make(chan struct{})
	go func() {
		defer close(served)
		if err := loopback.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
			log.Printf("daemon: loopback server stopped: %v", err)
		}
	}()
	defer func() { _ = loopback.Close(); <-served }()

	if standalone {
		if err := d.standaloneIdentity(ctx); err != nil {
			return err
		}
	} else if !d.bootstrap(ctx, standaloneCh) {
		return nil // stopped while waiting for Tailscale
	}

	registry := resolve.NewRegistry()
	if err := resolve.RegisterBuiltins(registry, d.id.Machine); err != nil {
		return err
	}
	st, err := store.Open(o.DataDir, d.id.Machine, d.id.Name, registry)
	if err != nil {
		return err
	}
	meshConfig := mesh.Config{Source: d.source, Port: o.Port, Protocol: server.Protocol, CacheDir: o.DataDir, Poll: o.Poll, Idle: o.Idle, Client: o.PeerClient}
	if d.link != nil {
		meshConfig.RemoteClient = d.link.Client()
		for _, p := range d.link.Peers() {
			if p.Machine == d.id.Machine {
				log.Printf("daemon: %s lists this computer as its own peer; the entry is ignored", cloudflare.FileName)
				continue
			}
			meshConfig.Remotes = append(meshConfig.Remotes, mesh.Remote{ID: p.Machine, Name: p.Name, URL: "https://" + p.Hostname})
		}
	}
	peers := mesh.New(meshConfig)
	tunnels := tunnel.New(d.id.Machine, st, "http://127.0.0.1:"+d.loopPort, peers.Forward)
	if tunnels.ProviderKey, err = tunnel.LoadKey(o.DataDir); err != nil {
		return err
	}
	accessTools, err := access.New(o.DataDir, d.id.Machine)
	if err != nil {
		return err
	}
	tunnels.LocalMCP = loopAuth
	engine := resolve.New(resolve.Options{Self: d.id.Machine, Store: st, Registry: registry, Peers: quietPeers{peers}, Publish: tunnels.Publish, Deliver: tunnels.Deliver})
	screens, err := screen.New(ctx, o.DataDir, screen.Supported(), screen.Capture)
	if err != nil {
		return err
	}
	screens.EnableNative()
	accessTools.SetScreen(screens)
	screens.AccessOffer, _ = json.Marshal(map[string]any{"machine": d.id.Machine, "name": d.id.Name, "mcpUrl": map[string]string{"$tunnel": "http://127.0.0.1:" + d.loopPort + "/api/v1/local/mcp"}})
	if err := screens.Register(registry, engine, d.id.Machine); err != nil {
		return err
	}
	d.mu.Lock()
	d.llmIP = d.ip
	d.mu.Unlock()
	llmAPI, err := llmapi.New(ctx, o.DataDir, d.reservedPorts(), d.llmTailnetIP, d.selfDNS)
	if err != nil {
		return err
	}
	defer llmAPI.Shutdown() // early returns; the normal path shuts it down before wg.Wait
	llmAPI.SetTunnelPort(d.loopPortNumber())
	if err := llmAPI.Register(registry, engine, d.id.Machine); err != nil {
		return err
	}
	sessions := session.New(ctx)
	defer sessions.Shutdown()
	if o.TestShell {
		if err := session.RegisterTestShell(registry, sessions, d.id.Machine); err != nil {
			return err
		}
	}
	if o.Setup != nil {
		if err := o.Setup(ctx, Core{Self: d.id.Machine, DataDir: o.DataDir, Store: st, Registry: registry, Engine: engine, Sessions: sessions, ReleaseEngine: llmAPI.ReleaseEngine}); err != nil {
			return fmt.Errorf("set up node types: %w", err)
		}
	}
	tailnetStatus := func() server.TailnetStatus {
		_, err := d.source.Status(context.Background())
		if err != nil {
			return server.TailnetStatus{Reason: err.Error(), Cause: tailnet.Cause(err)}
		}
		return server.TailnetStatus{Available: true}
	}
	if standalone {
		tailnetStatus = nil // this computer is not waiting for Tailscale
	}
	api := server.New(server.Options{
		Store:   st,
		Tailnet: tailnetStatus,
		Types:   registry,
		Engine:  engine,
		Info:    d.info,
		Metrics: metrics.NewBroker(metrics.Collect, metricsInterval),
		Peers:   peers,
		PeerMachine: func(r *http.Request) string {
			// Cloudflare names its caller in a signed token; an address means nothing there.
			if machine, viaCloudflare := auth.CloudflarePeer(r); viaCloudflare {
				return machine
			}
			return peers.CallerMachine(r.RemoteAddr)
		},
		Web:             o.Web,
		Ping:            o.Ping,
		Plugins:         o.Plugins,
		NodeLog:         o.NodeLog,
		Screen:          screens,
		Access:          accessTools,
		Sessions:        sessions,
		DataDir:         o.DataDir,
		InstallPlugin:   o.InstallPlugin,
		UninstallPlugin: o.UninstallPlugin,
		Elevation:       o.Elevation,
		SetElevation:    o.SetElevation,
		MobileURL:       d.mobileURL,
	})

	protected := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, tunnel.ProviderPrefix) {
			tunnels.Provider(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/t/") {
			http.NotFound(w, r)
			return
		}
		api.ServeHTTP(w, r)
	})
	handlerMu.Lock()
	handler = protected
	consumer = http.HandlerFunc(tunnels.Consumer)
	handlerMu.Unlock()
	tailnetHandler := auth.Middleware(auth.Config{Mode: auth.Tailnet, Hosts: d.tailnetHosts, Source: d.source, SelfUser: d.user, SelfIP: d.selfIP})(protected)

	var wg sync.WaitGroup
	wg.Add(5)
	go func() {
		defer wg.Done()
		changes, stop := st.Subscribe()
		defer func() { stop() }()
		remote, stopRemote := peers.SubscribeAuthoritative()
		defer func() { stopRemote() }()
		machines := map[string]map[string]graph.Node{}
		for {
			if err := accessTools.Sweep(d.id.Machine, st.List()); err != nil {
				log.Print("access: could not save grant revocations")
			}
			select {
			case <-ctx.Done():
				return
			case change, ok := <-changes:
				if !ok {
					stop()
					changes, stop = st.Subscribe()
				} else if err := accessTools.Removed(d.id.Machine, change.Node); err != nil {
					log.Print("access: could not save local grant revocations")
				}
			case e, ok := <-remote:
				if !ok {
					stopRemote()
					remote, stopRemote = peers.SubscribeAuthoritative()
					machines = map[string]map[string]graph.Node{}
					continue
				}
				if err := accessTools.Observe(e, machines); err != nil {
					log.Print("access: could not save peer grant revocations")
				}
			}
		}
	}()
	go func() { defer wg.Done(); tunnels.Run(ctx) }()
	go func() { defer wg.Done(); peers.Run(ctx) }()
	go func() { defer wg.Done(); engine.Run(ctx) }()
	go func() { defer wg.Done(); d.watch(ctx, tailnetHandler, llmAPI.NotifyNetworkChange) }()
	d.bind(tailnetHandler)
	d.serveCloudflare(protected)
	if o.Ready != nil {
		o.Ready("http://" + listener.Addr().String())
	}

	<-ctx.Done()
	_ = loopback.Close() // event streams never finish on their own
	d.mu.Lock()
	if d.tailnet != nil {
		_ = d.tailnet.Close()
	}
	if d.cloudflare != nil {
		_ = d.cloudflare.Close()
	}
	d.mu.Unlock()
	llmAPI.Shutdown() // never waits on the engine, so wg.Wait below cannot deadlock on it
	wg.Wait()
	return nil
}

// loadCloudflare returns nil when Cloudflare is not set up. A broken setup is
// logged and left unused, so the canvas of this computer still opens.
func loadCloudflare(o Options) *cloudflare.Link {
	cfg := o.Cloudflare
	if cfg == nil {
		loaded, err := cloudflare.Load(o.DataDir)
		if err != nil {
			log.Printf("daemon: Cloudflare is not used: %v", err)
			return nil
		}
		cfg = loaded
	}
	if cfg == nil {
		return nil
	}
	link, err := cloudflare.New(*cfg)
	if err != nil {
		log.Printf("daemon: Cloudflare is not used: %s: %v", cloudflare.FileName, err)
		return nil
	}
	return link
}

// serveCloudflare accepts listed peers on the loopback address cloudflared forwards to.
func (d *daemon) serveCloudflare(next http.Handler) {
	if d.link == nil {
		return
	}
	link := d.link
	handler := auth.Middleware(auth.Config{Mode: auth.Cloudflare, Hosts: func() []string { return []string{link.Hostname()} }, Peer: link.Caller})(next)
	listener, err := net.Listen("tcp", link.Listen())
	if err != nil {
		log.Printf("daemon: Cloudflare peers cannot connect: cannot listen on %s: %v", link.Listen(), err)
		return
	}
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: readHeaderTimeout}
	d.mu.Lock()
	d.cloudflare = srv
	d.mu.Unlock()
	log.Printf("daemon: accepting Cloudflare peers for %s on %s", link.Hostname(), link.Listen())
	go func() {
		if err := srv.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
			log.Printf("daemon: Cloudflare server stopped: %v", err)
		}
	}()
}

// standaloneIdentity settles the identity of a computer that uses Cloudflare
// only. Its machine ID is generated once, because wires and grants name it.
func (d *daemon) standaloneIdentity(ctx context.Context) error {
	_, _ = d.source.refresh(ctx) // noTailscale always answers
	id, ok := loadIdentity(d.o.DataDir)
	if !ok {
		generated, err := newIdentity(d.link.Hostname())
		if err != nil {
			return err
		}
		if err := saveIdentity(d.o.DataDir, generated); err != nil {
			return fmt.Errorf("save this computer's identity: %w", err)
		}
		id = generated
	}
	log.Printf("daemon: this computer uses Cloudflare only; its machine ID is %s", id.Machine)
	d.mu.Lock()
	d.id = id
	d.mu.Unlock()
	return nil
}

// bootstrap settles this machine's identity. Without a cached identity it
// waits for Tailscale or a local-only confirmation; it returns false if ctx ends first.
func (d *daemon) bootstrap(ctx context.Context, standaloneCh <-chan struct{}) bool {
	cached, haveCache := loadIdentity(d.o.DataDir)
	waiting := false
	for {
		st, err := d.source.refresh(ctx)
		if err == nil {
			if next := identityOf(st.Self).Machine; haveCache && cached.Machine != next {
				log.Printf("daemon: machine ID changes from %s to Tailscale's %s; update computers that list the old ID", cached.Machine, next)
			}
			d.adopt(st.Self)
			return true
		}
		if haveCache {
			log.Printf("daemon: Tailscale is unavailable (%v); serving this computer's nodes on loopback only", err)
			d.mu.Lock()
			d.id = cached
			d.mu.Unlock()
			return true
		}
		if !waiting {
			waiting = true
			log.Printf("daemon: waiting for Tailscale: %v", err)
		}
		select {
		case <-ctx.Done():
			return false
		case <-standaloneCh:
			if id, ok := loadIdentity(d.o.DataDir); ok {
				log.Printf("daemon: starting in local mode without Tailscale (machine ID %s)", id.Machine)
				d.mu.Lock()
				d.id = id
				d.mu.Unlock()
				return true
			}
		case <-time.After(d.o.Retry):
		}
	}
}

// adopt records what Tailscale says about this machine. The machine ID is
// fixed for the life of the process because the store is keyed by it.
func (d *daemon) adopt(self tailnet.Machine) {
	d.mu.Lock()
	defer d.mu.Unlock()
	next := identityOf(self)
	if d.id.Machine != "" && next.Machine != d.id.Machine {
		log.Printf("daemon: the Tailscale node ID changed; restart AgentTree to apply it")
		return
	}
	d.ip = self.IP
	if next != d.id {
		d.id = next
		if err := saveIdentity(d.o.DataDir, next); err != nil {
			log.Printf("daemon: %v", err)
		}
	}
}

// watch keeps the identity and the tailnet listener in step with Tailscale. The listener and
// the address stay up until tailnetFailLimit polls in a row fail. networkChanged
// runs when the address moves to a new one, once after tailnetFailLimit failed polls in a
// row, and once when polls succeed again after failing (so a listener that died is rebuilt).
// During a brief flap llm-api keeps its address, so it is not told the address went away.
func (d *daemon) watch(ctx context.Context, handler http.Handler, networkChanged func()) {
	if d.link != nil && d.link.WithoutTailscale() {
		return
	}
	ticker := time.NewTicker(d.o.Retry)
	defer ticker.Stop()
	failures := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if st, err := d.source.refresh(ctx); err == nil {
			d.adopt(st.Self)
			d.bind(handler)
			// After failed polls the llm-api listener may have died even if the address is unchanged.
			recovered := failures > 0
			failures = 0
			if ip := d.selfIP(); ip != "" && (d.setLLMIP(ip) || recovered) {
				networkChanged()
			}
		} else if failures++; failures == tailnetFailLimit {
			// Only a sustained outage drops the address; a brief flap keeps the tailnet
			// listener and the address its auth checks, so live phone and peer connections survive.
			d.mu.Lock()
			d.ip = ""
			if d.tailnet != nil {
				_ = d.tailnet.Close()
				d.tailnet = nil
			}
			d.mu.Unlock()
			if d.setLLMIP("") {
				networkChanged()
			}
		}
	}
}

// bind serves the tailnet handler on the current Tailscale address, replacing
// a listener on an older address.
func (d *daemon) bind(handler http.Handler) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.ip == "" {
		return
	}
	addr := net.JoinHostPort(d.ip, strconv.Itoa(d.o.Port))
	if d.tailnet != nil {
		if d.tailnet.Addr == addr {
			return
		}
		_ = d.tailnet.Close()
		d.tailnet = nil
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		log.Printf("daemon: cannot listen on %s: %v", addr, err)
		return
	}
	srv := &http.Server{Addr: addr, Handler: handler, ReadHeaderTimeout: readHeaderTimeout}
	d.tailnet = srv
	go func() {
		if err := srv.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
			log.Printf("daemon: tailnet server stopped: %v", err)
		}
	}()
}

func (d *daemon) info() server.Info {
	d.mu.Lock()
	defer d.mu.Unlock()
	return server.Info{ID: d.id.Machine, Name: d.id.Name, DNSName: d.id.DNSName, OS: runtime.GOOS, Version: d.o.Version, Protocol: server.Protocol}
}

func (d *daemon) user() int64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.id.User
}

func (d *daemon) selfIP() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.ip
}

// setLLMIP moves llmIP to ip and reports whether it changed.
func (d *daemon) setLLMIP(ip string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if ip == d.llmIP {
		return false
	}
	d.llmIP = ip
	return true
}

// llmTailnetIP is the Tailscale address llm-api nodes bind, steady across short blips.
func (d *daemon) llmTailnetIP() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.llmIP
}

// selfDNS is this machine's Tailscale name while llm-api nodes have a Tailscale address, else "".
func (d *daemon) selfDNS() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.llmIP == "" || (d.link != nil && d.link.WithoutTailscale()) {
		return ""
	}
	return strings.ToLower(strings.TrimSuffix(d.id.DNSName, "."))
}

func (d *daemon) loopPortNumber() int {
	port, _ := strconv.Atoi(d.loopPort)
	return port
}

// reservedPorts are the ports this daemon listens on, which an llm-api node may not take.
func (d *daemon) reservedPorts() []int {
	ports := []int{d.loopPortNumber()}
	if d.o.Port != ports[0] {
		ports = append(ports, d.o.Port)
	}
	if d.link != nil {
		if _, p, err := net.SplitHostPort(d.link.Listen()); err == nil {
			if n, err := strconv.Atoi(p); err == nil {
				ports = append(ports, n)
			}
		}
	}
	return ports
}

// mobileURL is the canvas address a phone signed in to the same Tailscale user
// opens, or "" while this computer has no Tailscale listener.
func (d *daemon) mobileURL() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.ip == "" || d.tailnet == nil {
		return ""
	}
	host := strings.ToLower(strings.TrimSuffix(d.id.DNSName, "."))
	if host == "" {
		host = d.ip
	}
	return "http://" + net.JoinHostPort(host, strconv.Itoa(d.o.Port)) + "/"
}

func (d *daemon) loopbackHosts() []string {
	return []string{"127.0.0.1:" + d.loopPort, "localhost:" + d.loopPort}
}

func (d *daemon) tailnetHosts() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	port := strconv.Itoa(d.o.Port)
	hosts := []string{net.JoinHostPort(d.ip, port)}
	for _, name := range []string{d.id.Name, d.id.DNSName} {
		if name != "" {
			hosts = append(hosts, strings.ToLower(name)+":"+port)
		}
	}
	return hosts
}
