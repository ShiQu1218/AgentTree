package server

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/ShiQu1218/AgentTree/internal/auth"
	"github.com/ShiQu1218/AgentTree/internal/event"
)

const (
	StateOnline       = "online"
	StateOffline      = "offline"
	StateIncompatible = "incompatible"
)

// Machine is one computer as the canvas sees it.
type Machine struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	DNSName  string `json:"dnsName"`
	OS       string `json:"os"`
	State    string `json:"state"`
	Self     bool   `json:"self"`
	Version  string `json:"version"`
	Protocol int    `json:"protocol"`
	// LastSeen is when an offline peer was last online, in RFC 3339; empty when unknown.
	LastSeen string `json:"lastSeen,omitempty"`
}

// Peers is the other daemons of the same Tailscale user; nil means none are known.
type Peers interface {
	Machines() []Machine                         // sorted by ID, never including this machine
	Subscribe() (<-chan event.Event, func())     // peer events with Machine set
	Forward(machine string) (http.Handler, bool) // false unless that peer is online
}

var nodeIDPattern = regexp.MustCompile(`^[a-z0-9]{1,64}$`)

func (s *server) canvasRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/machines", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, http.StatusOK, s.machines()) })
	mux.HandleFunc("POST /api/v1/m/{machine}/access/grants", s.onMachine(s.accessGrant))
	mux.HandleFunc("DELETE /api/v1/m/{machine}/access/grants/{token}", s.onMachine(s.accessGrant))
	mux.HandleFunc("GET /api/v1/m/{machine}/access/settings", s.onMachine(s.accessSettings))
	mux.HandleFunc("PATCH /api/v1/m/{machine}/access/settings", s.accessSettings)
	mux.HandleFunc("GET /api/v1/events", s.canvasEvents)
	mux.HandleFunc("GET /api/v1/m/{machine}/plugins", s.onMachine(s.listPlugins))
	mux.HandleFunc("GET /api/v1/m/{machine}/screen/ws", func(w http.ResponseWriter, r *http.Request) {
		if auth.CheckOrigin(w, r) {
			s.onMachine(s.screenWS)(w, r)
		}
	})
	mux.HandleFunc("GET /api/v1/m/{machine}/screen/stream/ws", func(w http.ResponseWriter, r *http.Request) {
		if auth.CheckOrigin(w, r) {
			s.onMachine(s.screenStreamWS)(w, r)
		}
	})
	mux.HandleFunc("GET /api/v1/m/{machine}/screen/video/ws", func(w http.ResponseWriter, r *http.Request) {
		if auth.CheckOrigin(w, r) {
			s.onMachine(s.screenVideoWS)(w, r)
		}
	})
	mux.HandleFunc("GET /api/v1/m/{machine}/screen/control/ws", func(w http.ResponseWriter, r *http.Request) {
		if auth.CheckOrigin(w, r) {
			s.onMachine(s.screenControlWS)(w, r)
		}
	})
	mux.HandleFunc("GET /api/v1/m/{machine}/plugins/{plugin}/ui/{path...}", s.onMachine(s.pluginUI))
	mux.HandleFunc("POST /api/v1/m/{machine}/plugins", s.onMachine(s.installPlugin))
	mux.HandleFunc("DELETE /api/v1/m/{machine}/plugins/{name}", s.onMachine(s.uninstallPlugin))
	mux.HandleFunc("GET /api/v1/m/{machine}/nodes", s.onMachine(s.listNodes))
	mux.HandleFunc("GET /api/v1/m/{machine}/nodes/{id}/log", s.onMachine(s.nodeLog))
	mux.HandleFunc("POST /api/v1/m/{machine}/nodes", s.onMachine(s.createNode))
	mux.HandleFunc("PATCH /api/v1/m/{machine}/nodes/{id}", s.onMachine(s.patchNode))
	mux.HandleFunc("DELETE /api/v1/m/{machine}/nodes/{id}", s.onMachine(s.deleteNode))
	mux.HandleFunc("POST /api/v1/m/{machine}/nodes/{id}/call/{action}", s.onMachine(s.callNode))
	mux.HandleFunc("GET /api/v1/m/{machine}/sessions/{id}/ws", func(w http.ResponseWriter, r *http.Request) {
		// Validate before forwarding strips the browser's Origin.
		if auth.CheckOrigin(w, r) {
			s.onMachine(s.sessionWS)(w, r)
		}
	})
}

func (s *server) machines() []Machine {
	info := s.o.Info()
	list := []Machine{{ID: info.ID, Name: info.Name, DNSName: info.DNSName, OS: info.OS, State: StateOnline, Self: true, Version: info.Version, Protocol: info.Protocol}}
	if s.o.Peers != nil {
		list = append(list, s.o.Peers.Machines()...)
	}
	return list
}

// onMachine runs local for this machine and forwards to the owner otherwise.
func (s *server) onMachine(local http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if plugin := r.PathValue("plugin"); plugin != "" && (!pluginNamePattern.MatchString(plugin) || !validUIPath(r.PathValue("path"))) {
			uiHeaders(w)
			http.NotFound(w, r)
			return
		}
		id := r.PathValue("id")
		name := r.PathValue("name")
		if name != "" && !pluginNamePattern.MatchString(name) {
			auth.Error(w, http.StatusBadRequest, "invalid", "The plugin name is invalid.")
			return
		}
		if id != "" && !nodeIDPattern.MatchString(id) {
			auth.Error(w, http.StatusBadRequest, "invalid", "The node ID is not valid.")
			return
		}
		machine := r.PathValue("machine")
		if machine == s.o.Info().ID {
			local(w, r)
			return
		}
		if s.o.Peers != nil {
			if forward, ok := s.o.Peers.Forward(machine); ok {
				out := r.Clone(r.Context())
				// Every /m/{machine}/... route has the same shape under /local/.
				resource := "nodes"
				if strings.Contains(r.Pattern, "/plugins") {
					resource = "plugins"
				}
				out.URL.Path = "/api/v1/local/" + resource
				if strings.Contains(r.Pattern, "/access/") {
					out.URL.Path = "/api/v1/local/access/" + strings.TrimPrefix(r.Pattern[strings.Index(r.Pattern, "/access/")+8:], "/")
					if token := r.PathValue("token"); token != "" {
						if len(token) != 64 || strings.Trim(token, "0123456789abcdef") != "" {
							http.NotFound(w, r)
							return
						}
						out.URL.Path = "/api/v1/local/access/grants/" + token
					}
				}
				if r.Pattern == "GET /api/v1/m/{machine}/screen/ws" {
					out.URL.Path = "/api/v1/local/screen/ws"
				} else if r.Pattern == "GET /api/v1/m/{machine}/screen/stream/ws" {
					out.URL.Path = "/api/v1/local/screen/stream/ws"
				} else if r.Pattern == "GET /api/v1/m/{machine}/screen/video/ws" {
					out.URL.Path = "/api/v1/local/screen/video/ws"
				} else if r.Pattern == "GET /api/v1/m/{machine}/screen/control/ws" {
					out.URL.Path = "/api/v1/local/screen/control/ws"
				} else if strings.HasSuffix(r.Pattern, "/sessions/{id}/ws") {
					out.URL.Path = "/api/v1/local/sessions"
				} else if name != "" {
					out.URL.Path += "/" + name
				}
				if id != "" {
					out.URL.Path += "/" + id
				}
				if action := r.PathValue("action"); action != "" {
					out.URL.Path += "/call/" + url.PathEscape(action)
				}
				if strings.HasSuffix(r.Pattern, "/log") {
					out.URL.Path += "/log"
				} else if strings.HasSuffix(r.Pattern, "/sessions/{id}/ws") {
					out.URL.Path += "/ws"
				} else if plugin := r.PathValue("plugin"); plugin != "" {
					out.URL.Path = "/api/v1/local/plugins/" + plugin + "/ui/" + r.PathValue("path")
				}
				out.URL.RawPath = ""
				// The peer trusts this daemon by its Tailscale identity. The browser's
				// credentials for this daemon are not the peer's business.
				for _, h := range []string{"Origin", "Cookie", "Authorization", "Sec-Fetch-Site"} {
					out.Header.Del(h)
				}
				forward.ServeHTTP(w, out)
				return
			}
		}
		auth.Error(w, http.StatusBadGateway, "offline", "That computer is offline.")
	}
}

// canvasEvents merges this machine's events with every peer's.
func (s *server) canvasEvents(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	self := s.o.Info().ID

	var peers <-chan event.Event
	if s.o.Peers != nil {
		ch, stop := s.o.Peers.Subscribe()
		defer stop()
		peers = ch
	}
	local := s.localFeed(ctx, true)

	out := make(chan event.Event)
	go func() {
		defer close(out)
		send := func(e event.Event) bool {
			select {
			case out <- e:
				return true
			case <-ctx.Done():
				return false
			}
		}
		if !send(event.New("machines", s.machines())) {
			return
		}
		for {
			var e event.Event
			var ok bool
			select {
			case <-ctx.Done():
				return
			case e, ok = <-local:
				e.Machine = self
			case e, ok = <-peers:
				if e.Type == "machines" {
					e = event.New("machines", s.machines())
				}
			}
			if !ok || !send(e) {
				return
			}
		}
	}()
	s.serveEvents(w, r, out, nil)
}
