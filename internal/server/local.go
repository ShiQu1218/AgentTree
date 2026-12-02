package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sort"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/auth"
	"github.com/ShiQu1218/AgentTree/internal/resolve"

	"github.com/ShiQu1218/AgentTree/internal/event"
	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/metrics"
	"github.com/ShiQu1218/AgentTree/internal/store"
)

// MetricsSource supplies load snapshots; nil means no metrics events.
type MetricsSource interface {
	Subscribe() (<-chan metrics.Snapshot, func())
}

// TypeSource supplies the node types installed on this machine.
type TypeSource interface {
	List() []graph.Type
	Subscribe() (<-chan struct{}, func()) // signals after the set changes
}

// Resolver supplies the live state of this machine's nodes.
type Resolver interface {
	Subscribe() (map[string]resolve.State, <-chan resolve.Update, func())
	Call(ctx context.Context, nodeID, action string, args json.RawMessage) (json.RawMessage, error)
}

const callTimeout = 30 * time.Second

type fixedTypes []graph.Type

func (f fixedTypes) List() []graph.Type                   { return f }
func (f fixedTypes) Subscribe() (<-chan struct{}, func()) { return nil, func() {} }

// callNode runs a named action of a node, such as listing the options of a select field.
func (s *server) callNode(w http.ResponseWriter, r *http.Request) {
	if s.o.Engine == nil {
		auth.Error(w, http.StatusNotFound, "no_action", "This node has no such action.")
		return
	}
	args, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil || (len(args) > 0 && !json.Valid(args)) {
		auth.Error(w, http.StatusBadRequest, "invalid", "The request body is not valid.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), callTimeout)
	defer cancel()
	result, err := s.o.Engine.Call(ctx, r.PathValue("id"), r.PathValue("action"), args)
	switch {
	case errors.Is(err, resolve.ErrNotFound):
		auth.Error(w, http.StatusNotFound, "not_found", "The node does not exist.")
	case errors.Is(err, resolve.ErrNoCall):
		auth.Error(w, http.StatusNotFound, "no_action", "This node has no such action.")
	case err != nil:
		// The message comes from the node's own plugin and is meant for the person at the canvas.
		// Not 502: Cloudflare replaces 502 bodies from the origin, hiding this message.
		auth.Error(w, http.StatusUnprocessableEntity, "action_failed", err.Error())
	default:
		if len(result) == 0 || !json.Valid(result) {
			result = json.RawMessage("null")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(result)
	}
}

func (s *server) listNodes(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.publicNodes(s.o.Store.List()))
}

// mayRunPrograms grants the trust needed to set a Local field: the same as installing a plugin.
func (s *server) mayRunPrograms(r *http.Request) bool {
	return auth.IsLoopback(r) || s.o.Access != nil && s.o.Access.Settings().AllowRemotePluginInstall
}

// refuseLocalFields answers 403 when r may not set a Local field of typeName that fields sets.
func (s *server) refuseLocalFields(w http.ResponseWriter, r *http.Request, typeName string, fields map[string]any) bool {
	if len(fields) == 0 || s.mayRunPrograms(r) {
		return false
	}
	for _, typ := range s.o.Types.List() {
		if typ.Name != typeName {
			continue
		}
		for _, f := range typ.Fields {
			if _, set := fields[f.Name]; f.Local && set {
				auth.Error(w, http.StatusForbidden, "local_only", "Set program paths on that computer's own canvas, or allow remote plugin install there.")
				return true
			}
		}
	}
	return false
}

// refuseLoopbackOnlyFields answers 403 when a remote r sets a LoopbackOnly field of typeName.
// Unlike Local fields, no setting of this computer lifts it.
func (s *server) refuseLoopbackOnlyFields(w http.ResponseWriter, r *http.Request, typeName string, fields map[string]any) bool {
	if len(fields) == 0 || auth.IsLoopback(r) {
		return false
	}
	for _, typ := range s.o.Types.List() {
		if typ.Name != typeName {
			continue
		}
		for _, f := range typ.Fields {
			if _, set := fields[f.Name]; f.LoopbackOnly && set {
				auth.Error(w, http.StatusForbidden, "loopback_only", "Change that setting on that computer's own canvas.")
				return true
			}
		}
	}
	return false
}

func (s *server) createNode(w http.ResponseWriter, r *http.Request) {
	var n graph.Node
	if !decode(w, r, &n) {
		return
	}
	if s.refuseLocalFields(w, r, n.Type, n.Fields) || s.refuseLoopbackOnlyFields(w, r, n.Type, n.Fields) {
		return
	}
	created, err := s.o.Store.Create(n)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, s.publicNode(created))
}

func (s *server) patchNode(w http.ResponseWriter, r *http.Request) {
	var p store.Patch
	if !decode(w, r, &p) {
		return
	}
	if current, ok := s.o.Store.Get(r.PathValue("id")); ok && (s.refuseLocalFields(w, r, current.Type, p.Fields) || s.refuseLoopbackOnlyFields(w, r, current.Type, p.Fields)) {
		return
	}
	updated, err := s.o.Store.Update(r.PathValue("id"), p)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.publicNode(updated))
}

func (s *server) deleteNode(w http.ResponseWriter, r *http.Request) {
	if err := s.o.Store.Delete(r.PathValue("id")); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// localFeed emits a snapshot of this machine's nodes, types and states, then
// every change. It closes when ctx ends or when the consumer falls too far
// behind. Load readings are included only when withMetrics is set, because
// collecting them costs this machine work every second.
func (s *server) localFeed(ctx context.Context, withMetrics bool) <-chan event.Event {
	// Subscribe before the snapshot so no change is lost between the two.
	changes, cancel := s.o.Store.Subscribe()
	nodes := s.o.Store.List()
	typesChanged, stopTypes := s.o.Types.Subscribe()
	// A nil channel never delivers, so the loop below needs no special case.
	states := map[string]resolve.State{}
	var updates <-chan resolve.Update
	stopStates := func() {}
	if s.o.Engine != nil {
		states, updates, stopStates = s.o.Engine.Subscribe()
	}
	var snapshots <-chan metrics.Snapshot
	stopMetrics := func() {}
	if s.o.Metrics != nil && withMetrics {
		snapshots, stopMetrics = s.o.Metrics.Subscribe()
	}
	out := make(chan event.Event)
	go func() {
		defer close(out)
		defer cancel()
		defer stopMetrics()
		defer stopStates()
		defer stopTypes()
		send := func(e event.Event) bool {
			select {
			case out <- e:
				return true
			case <-ctx.Done():
				return false
			}
		}
		if !send(event.New("snapshot", map[string]any{"nodes": s.publicNodes(nodes), "types": s.publicTypes(), "states": states})) {
			return
		}
		ticker := time.NewTicker(min(s.o.Ping, time.Second))
		defer ticker.Stop()
		var tailnet TailnetStatus
		if s.o.Tailnet != nil {
			tailnet = s.o.Tailnet()
			if !send(event.New("tailnet", tailnet)) {
				return
			}
		}
		for {
			select {
			case <-ticker.C:
				if s.o.Tailnet != nil {
					next := s.o.Tailnet()
					if next != tailnet {
						tailnet = next
						if !send(event.New("tailnet", next)) {
							return
						}
					}
				}
			case <-ctx.Done():
				return
			case m, ok := <-snapshots:
				if !ok {
					return
				}
				if !send(event.New("metrics", m)) {
					return
				}
			case <-typesChanged:
				if !send(event.New("types", map[string]any{"types": s.publicTypes()})) {
					return
				}
			case u, ok := <-updates:
				if !ok {
					return
				}
				// A deleted node's state goes with its "node.deleted" event.
				if !u.Deleted && !send(event.New("state", map[string]any{"id": u.ID, "state": u.State})) {
					return
				}
			case c, ok := <-changes:
				if !ok {
					return
				}
				e := event.New("node", map[string]any{"node": s.publicNode(c.Node)})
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
	s.serveEvents(w, r, s.localFeed(r.Context(), r.URL.Query().Get("metrics") != "0"), nil)
}

// publicNode keeps secrets on the owner; only their presence reaches browsers and peers.
type publicNode struct {
	graph.Node
	SecretSet []string `json:"secretSet"`
}

func (s *server) publicNode(n graph.Node) publicNode {
	n = n.Clone()
	fields := map[string]graph.Field{}
	for _, typ := range s.o.Types.List() {
		if typ.Name != n.Type {
			continue
		}
		for _, field := range typ.Fields {
			fields[field.Name] = field
			if _, set := n.Fields[field.Name]; field.Secret && !set {
				n.Fields[field.Name] = field.Default
			}
		}
	}
	out := publicNode{Node: n, SecretSet: []string{}}
	for name, value := range n.Fields {
		field, declared := fields[name]
		// Missing plugins and removed fields cannot tell us what is safe to publish.
		if !declared || field.Secret {
			if value != nil && value != "" {
				out.SecretSet = append(out.SecretSet, name)
			}
			n.Fields[name] = ""
		}
	}
	sort.Strings(out.SecretSet)
	return out
}

func (s *server) publicNodes(nodes []graph.Node) []publicNode {
	out := make([]publicNode, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, s.publicNode(n))
	}
	return out
}

func (s *server) publicTypes() []graph.Type {
	types := append([]graph.Type(nil), s.o.Types.List()...)
	for i := range types {
		types[i].Fields = append([]graph.Field(nil), types[i].Fields...)
		for j := range types[i].Fields {
			if types[i].Fields[j].Secret {
				types[i].Fields[j].Default = ""
			}
		}
	}
	return types
}
