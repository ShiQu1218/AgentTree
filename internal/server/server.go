// Package server exposes a daemon's nodes over HTTP.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/access"
	"github.com/ShiQu1218/AgentTree/internal/auth"
	"github.com/ShiQu1218/AgentTree/internal/event"
	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/install"
	"github.com/ShiQu1218/AgentTree/internal/plugin"
	"github.com/ShiQu1218/AgentTree/internal/screen"
	"github.com/ShiQu1218/AgentTree/internal/session"
	"github.com/ShiQu1218/AgentTree/internal/store"
)

const (
	// Protocol 2: snapshots carry node types and states; "state" and "types" events.
	Protocol = 2

	defaultPing  = 15 * time.Second
	maxBodyBytes = 64 << 10
)

type Info struct {
	Warnings []string `json:"warnings,omitempty"`
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	DNSName  string   `json:"dnsName"`
	OS       string   `json:"os"`
	Version  string   `json:"version"`
	Protocol int      `json:"protocol"`
}

type TailnetStatus struct {
	Available bool   `json:"available"`
	Reason    string `json:"reason"`
	// Cause is one of the tailnet.Cause values, for a message the canvas can translate.
	Cause string `json:"cause,omitempty"`
}

type Options struct {
	Tailnet         func() TailnetStatus // nil: no availability events
	Store           *store.Store
	Types           TypeSource // nil: the built-in types
	Engine          Resolver   // nil: nodes have no state and no actions
	Info            func() Info
	Metrics         MetricsSource
	Peers           Peers
	PeerMachine     func(*http.Request) string // the peer ID an authenticated remote request comes from
	Web             fs.FS
	Ping            time.Duration         // default 15s
	Plugins         func() []plugin.Info  // nil: no plugins installed
	NodeLog         func(string) []string // nil: no log lines
	Screen          *screen.Manager
	Access          *access.Manager
	Sessions        *session.Manager // nil: no terminal sessions
	DataDir         string           // plugin assets; empty disables UI serving
	InstallPlugin   func(context.Context, string, string, bool) (plugin.Info, error)
	UninstallPlugin func(string) error
	// Elevation reports the Windows elevated mode; nil: unavailable.
	Elevation func() install.ElevationStatus
	// SetElevation starts turning elevated mode on or off behind a UAC prompt on this computer.
	SetElevation func(enabled bool) error
	// MobileURL is the Tailscale address a phone of the same user opens; "" or nil: none.
	MobileURL func() string
}

type server struct{ o Options }

func New(o Options) http.Handler {
	if o.Ping <= 0 {
		o.Ping = defaultPing
	}
	if o.Types == nil {
		o.Types = fixedTypes(graph.SortedTypes(graph.Builtins()))
	}
	s := &server{o: o}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/local/info", s.localInfo)
	mux.HandleFunc("GET /api/v1/local/nodes", s.listNodes)
	mux.HandleFunc("GET /api/v1/local/access/settings", s.accessSettings)
	mux.HandleFunc("PATCH /api/v1/local/access/settings", s.accessSettings)
	mux.HandleFunc("POST /api/v1/local/access/grants", s.accessGrant)
	mux.HandleFunc("DELETE /api/v1/local/access/grants/{token}", s.accessGrant)
	mux.HandleFunc("/api/v1/local/mcp", s.accessMCP)
	mux.HandleFunc("/api/v1/local/mcp/", s.accessMCP)
	mux.HandleFunc("GET /api/v1/local/nodes/{id}/log", s.nodeLog)
	mux.HandleFunc("GET /api/v1/local/plugins", s.listPlugins)
	mux.HandleFunc("GET /api/v1/local/plugins/{plugin}/ui/{path...}", s.pluginUI)
	mux.HandleFunc("POST /api/v1/local/plugins", s.installPlugin)
	mux.HandleFunc("DELETE /api/v1/local/plugins/{name}", s.uninstallPlugin)
	mux.HandleFunc("POST /api/v1/local/nodes", s.createNode)
	mux.HandleFunc("PATCH /api/v1/local/nodes/{id}", s.patchNode)
	mux.HandleFunc("DELETE /api/v1/local/nodes/{id}", s.deleteNode)
	mux.HandleFunc("POST /api/v1/local/nodes/{id}/call/{action}", s.callNode)
	mux.HandleFunc("GET /api/v1/local/events", s.localEvents)
	mux.HandleFunc("GET /api/v1/local/screen/ws", s.screenWS)
	mux.HandleFunc("GET /api/v1/local/screen/stream/ws", s.screenStreamWS)
	mux.HandleFunc("GET /api/v1/local/screen/video/ws", s.screenVideoWS)
	mux.HandleFunc("GET /api/v1/local/screen/control/ws", s.screenControlWS)
	// Settings have no /m/ route: only this machine's authenticated loopback canvas may change them.
	mux.HandleFunc("GET /api/v1/local/screen/settings", s.screenSettings)
	mux.HandleFunc("PATCH /api/v1/local/screen/settings", s.screenSettings)
	mux.HandleFunc("POST /api/v1/local/browse", s.localBrowse)
	mux.HandleFunc("GET /api/v1/local/cloudflare", s.cloudflareSettings)
	mux.HandleFunc("PUT /api/v1/local/cloudflare", s.cloudflareSettings)
	mux.HandleFunc("GET /api/v1/local/elevation", s.elevation)
	mux.HandleFunc("POST /api/v1/local/elevation", s.elevation)
	mux.HandleFunc("GET /api/v1/local/sessions/{id}/ws", s.sessionWS)
	s.canvasRoutes(mux)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) {
		auth.Error(w, http.StatusNotFound, "not_found", "No such API route.")
	})
	mux.HandleFunc("/", s.web)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// ServeMux must not redirect a traversal attempt onto a route outside the UI.
		if strings.Contains(r.URL.Path, "/plugins/") && strings.Contains(r.URL.Path, "/ui/") && !validUIPath(strings.TrimPrefix(r.URL.Path, "/")) {
			uiHeaders(w)
			http.NotFound(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// localInfo describes this machine, and tells the canvas whether it is this
// computer's own loopback canvas, which alone may change host-local settings.
func (s *server) localInfo(w http.ResponseWriter, r *http.Request) {
	info := s.o.Info()
	if s.o.Store != nil {
		info.Warnings = s.o.Store.Warnings()
	}
	out := struct {
		Info
		Loopback  bool   `json:"loopback"`
		MobileURL string `json:"mobileUrl,omitempty"`
	}{Info: info, Loopback: auth.IsLoopback(r)}
	if out.Loopback && s.o.MobileURL != nil {
		out.MobileURL = s.o.MobileURL()
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) nodeLog(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.o.Store.Get(r.PathValue("id")); !ok {
		fail(w, store.ErrNotFound)
		return
	}
	lines := []string{}
	if s.o.NodeLog != nil {
		lines = append(lines, s.o.NodeLog(r.PathValue("id"))...)
	}
	writeJSON(w, http.StatusOK, struct {
		Lines []string `json:"lines"`
	}{lines})
}

func (s *server) listPlugins(w http.ResponseWriter, _ *http.Request) {
	list := []plugin.Info{}
	if s.o.Plugins != nil {
		list = s.o.Plugins()
	}
	writeJSON(w, http.StatusOK, list)
}

// web serves the canvas. Paths that are not files get index.html so the
// canvas can own its routes; a missing asset is still a 404.
func (s *server) web(w http.ResponseWriter, r *http.Request) {
	if s.o.Web == nil {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if info, err := fs.Stat(s.o.Web, name); name == "" || err != nil || info.IsDir() {
		if path.Ext(name) != "" {
			http.NotFound(w, r)
			return
		}
		name = "index.html"
	}
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
	// The graph library positions nodes with inline styles.
	h.Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; media-src 'self' blob:; frame-src 'self'; frame-ancestors 'none'")
	if name == "index.html" {
		h.Set("Cache-Control", "no-cache")
		raw, err := fs.ReadFile(s.o.Web, name)
		if err != nil {
			http.Error(w, "The canvas is not built. Run npm run build in the web folder.", http.StatusNotFound)
			return
		}
		h.Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(raw)
		return
	}
	if path.Ext(name) == ".webmanifest" {
		h.Set("Content-Type", "application/manifest+json")
	}
	http.ServeFileFS(w, r, s.o.Web, name)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("server: write response: %v", err)
	}
}

// fail maps a store or validation error to a response without leaking internals.
func fail(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, graph.ErrInvalid):
		auth.Error(w, http.StatusBadRequest, "invalid", err.Error())
	case errors.Is(err, store.ErrNotFound):
		auth.Error(w, http.StatusNotFound, "not_found", "The node does not exist.")
	case errors.Is(err, store.ErrNodeLimit):
		auth.Error(w, http.StatusBadRequest, "node_limit", fmt.Sprintf("This computer already has %d nodes. Delete some before adding more.", store.MaxNodes))
	case errors.Is(err, store.ErrSizeLimit):
		auth.Error(w, http.StatusBadRequest, "node_limit", "The nodes on this computer hold too much text. Shorten or delete some before adding more.")
	case errors.Is(err, store.ErrProtected):
		auth.Error(w, http.StatusConflict, "protected", "This node cannot be created or deleted.")
	default:
		log.Printf("server: %v", err)
		auth.Error(w, http.StatusInternalServerError, "internal", "The change could not be saved.")
	}
}

// decode reads exactly one JSON value with no unknown fields.
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		auth.Error(w, http.StatusBadRequest, "invalid", "The request body is not valid.")
		return false
	}
	if _, err := dec.Token(); err != io.EOF {
		auth.Error(w, http.StatusBadRequest, "invalid", "The request body is not valid.")
		return false
	}
	return true
}

// serveEvents writes every event from the feeds until one closes or the client leaves.
func (s *server) serveEvents(w http.ResponseWriter, r *http.Request, a, b <-chan event.Event) {
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{}) // a stream outlives any server write timeout
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	_ = rc.Flush()

	ping := time.NewTicker(s.o.Ping)
	defer ping.Stop()
	for {
		var err error
		select {
		case <-r.Context().Done():
			return
		case <-ping.C:
			err = event.WritePing(w)
		case e, ok := <-a:
			if !ok {
				return
			}
			err = event.Write(w, e)
		case e, ok := <-b:
			if !ok {
				return
			}
			err = event.Write(w, e)
		}
		if err != nil || rc.Flush() != nil {
			return
		}
	}
}
