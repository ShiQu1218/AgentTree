package server

import (
	"context"
	"net/http"

	"github.com/ShiQu1218/AgentTree/internal/event"
	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/metrics"
	"github.com/ShiQu1218/AgentTree/internal/store"
)

// MetricsSource supplies load snapshots; nil means no metrics events.
type MetricsSource interface {
	Subscribe() (<-chan metrics.Snapshot, func())
}

// Peers is added in a later change; nil means this daemon knows no peers.
type Peers interface{}

func (s *server) listNodes(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.o.Store.List())
}

func (s *server) createNode(w http.ResponseWriter, r *http.Request) {
	var n graph.Node
	if !decode(w, r, &n) {
		return
	}
	created, err := s.o.Store.Create(n)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

func (s *server) patchNode(w http.ResponseWriter, r *http.Request) {
	var p store.Patch
	if !decode(w, r, &p) {
		return
	}
	updated, err := s.o.Store.Update(r.PathValue("id"), p)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *server) deleteNode(w http.ResponseWriter, r *http.Request) {
	if err := s.o.Store.Delete(r.PathValue("id")); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// localFeed emits a snapshot of this machine's nodes, then every change. It
// closes when ctx ends or when the consumer falls too far behind.
func (s *server) localFeed(ctx context.Context) <-chan event.Event {
	// Subscribe before the snapshot so no change is lost between the two.
	changes, cancel := s.o.Store.Subscribe()
	nodes := s.o.Store.List()
	// A nil channel never delivers, so the loop below needs no special case.
	var snapshots <-chan metrics.Snapshot
	stopMetrics := func() {}
	if s.o.Metrics != nil {
		snapshots, stopMetrics = s.o.Metrics.Subscribe()
	}
	out := make(chan event.Event)
	go func() {
		defer close(out)
		defer cancel()
		defer stopMetrics()
		send := func(e event.Event) bool {
			select {
			case out <- e:
				return true
			case <-ctx.Done():
				return false
			}
		}
		if !send(event.New("snapshot", map[string]any{"nodes": nodes})) {
			return
		}
		for {
			select {
			case <-ctx.Done():
				return
			case m, ok := <-snapshots:
				if !ok {
					return
				}
				if !send(event.New("metrics", m)) {
					return
				}
			case c, ok := <-changes:
				if !ok {
					return
				}
				e := event.New("node", map[string]any{"node": c.Node})
				if c.Deleted {
					e = event.New("node.deleted", map[string]string{"id": c.Node.ID})
				}
				if !send(e) {
					return
				}
			}
		}
	}()
	return out
}

func (s *server) localEvents(w http.ResponseWriter, r *http.Request) {
	s.serveEvents(w, r, s.localFeed(r.Context()), nil)
}
