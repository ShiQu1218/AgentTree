// Package server exposes a daemon's nodes over HTTP.
package server

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"net/http"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/auth"
	"github.com/ShiQu1218/AgentTree/internal/event"
	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/store"
)

const (
	Protocol = 1

	defaultPing  = 15 * time.Second
	maxBodyBytes = 64 << 10
)

type Info struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	DNSName  string `json:"dnsName"`
	OS       string `json:"os"`
	Version  string `json:"version"`
	Protocol int    `json:"protocol"`
}

type Options struct {
	Store   *store.Store
	Info    func() Info
	Metrics MetricsSource
	Peers   Peers
	Web     fs.FS
	Ping    time.Duration // default 15s
}

type server struct{ o Options }

func New(o Options) http.Handler {
	if o.Ping <= 0 {
		o.Ping = defaultPing
	}
	s := &server{o: o}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/local/info", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, http.StatusOK, o.Info()) })
	mux.HandleFunc("GET /api/v1/local/nodes", s.listNodes)
	mux.HandleFunc("POST /api/v1/local/nodes", s.createNode)
	mux.HandleFunc("PATCH /api/v1/local/nodes/{id}", s.patchNode)
	mux.HandleFunc("DELETE /api/v1/local/nodes/{id}", s.deleteNode)
	mux.HandleFunc("GET /api/v1/local/events", s.localEvents)
	s.canvasRoutes(mux)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) {
		auth.Error(w, http.StatusNotFound, "not_found", "No such API route.")
	})
	return mux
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
