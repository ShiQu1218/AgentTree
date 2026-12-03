// Package resolve turns the stored graph into live offers. Every node type has
// a Runtime; the Engine asks it for the node's output offers whenever the
// node's fields or the offers on its inputs change, and passes the result on
// to the nodes wired after it.
package resolve

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"sort"
	"sync"

	"github.com/ShiQu1218/AgentTree/internal/graph"
)

const (
	StateOK            = "ok"
	StateStarting      = "starting"
	StateError         = "error"
	StateOfflineInput  = "offline-input"
	StatePluginMissing = "plugin-missing"
)

// Status is what a node shows about itself on the canvas.
type Status struct {
	State   string `json:"state"`
	Message string `json:"message,omitempty"`
}

// Input is one wire arriving at a node.
type Input struct {
	Ref graph.Ref
	// Offer is what the source publishes on that port; nil when it publishes nothing.
	Offer json.RawMessage
	// Offline is true when the source's machine cannot be reached.
	Offline bool
}

// Request is everything a Runtime may base its answer on.
type Request struct {
	Node   graph.Node
	Type   graph.Type
	Inputs map[string][]Input // by input port name, in wire order
}

// Result is a node's answer. Outputs holds one JSON value per output port; a
// missing port publishes nothing. A zero Status means ok.
type Result struct {
	Outputs map[string]json.RawMessage
	Status  Status
}

// Runtime implements a node type. Resolve must return quickly: work that
// takes time (starting a server, loading a model) runs in the background,
// answers "starting", and reports the outcome later through Engine.Emit.
// Resolve is called from one goroutine at a time.
type Runtime interface {
	Resolve(ctx context.Context, r Request) (Result, error)
}

// Caller is an optional part of a Runtime: named actions from the canvas,
// such as listing the options of a select field.
type Caller interface {
	Call(ctx context.Context, node graph.Node, name string, args json.RawMessage) (json.RawMessage, error)
}

// Remover is an optional part of a Runtime: it stops everything belonging to
// a node that was deleted.
type Remover interface {
	Remove(nodeID string)
}

// RuntimeFunc adapts a function to Runtime.
type RuntimeFunc func(ctx context.Context, r Request) (Result, error)

func (f RuntimeFunc) Resolve(ctx context.Context, r Request) (Result, error) { return f(ctx, r) }

type entry struct {
	typ     graph.Type
	runtime Runtime
}

// Registry holds the node types installed on this machine. Types may be added
// and removed while the daemon runs, for example when a plugin is installed.
type Registry struct {
	mu      sync.Mutex
	entries map[string]entry
	subs    map[chan struct{}]struct{}
}

func NewRegistry() *Registry {
	return &Registry{entries: map[string]entry{}, subs: map[chan struct{}]struct{}{}}
}

// Register adds a type, or replaces a type of the same plugin.
func (r *Registry) Register(t graph.Type, rt Runtime) error {
	return r.RegisterAll([]graph.Type{t}, []Runtime{rt})
}

// RegisterAll registers every type or none, so a refused type never leaves the
// others of the same plugin pointing at runtimes the caller then discards.
func (r *Registry) RegisterAll(types []graph.Type, runtimes []Runtime) error {
	if len(types) != len(runtimes) {
		return fmt.Errorf("%d types but %d runtimes", len(types), len(runtimes))
	}
	for i, t := range types {
		if err := graph.ValidateType(t); err != nil {
			return err
		}
		if runtimes[i] == nil {
			return fmt.Errorf("type %q has no runtime", t.Name)
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, t := range types {
		if old, ok := r.entries[t.Name]; ok && old.typ.Plugin != t.Plugin {
			return fmt.Errorf("type %q is already provided by %s", t.Name, pluginName(old.typ.Plugin))
		}
	}
	next := maps.Clone(r.entries)
	for i, t := range types {
		next[t.Name] = entry{typ: t, runtime: runtimes[i]}
	}
	if size := typesSize(next); size > MaxTypesBytes && size > typesSize(r.entries) {
		return ErrTypesLimit
	}
	r.entries = next
	if len(types) > 0 {
		r.notify()
	}
	return nil
}

func pluginName(plugin string) string {
	if plugin == "" {
		return "AgentTree itself"
	}
	return "plugin " + plugin
}

// Unregister removes a type. Its nodes stay stored and show "plugin missing".
func (r *Registry) Unregister(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.entries[name]; ok {
		delete(r.entries, name)
		r.notify()
	}
}

func (r *Registry) notify() {
	for ch := range r.subs {
		select {
		case ch <- struct{}{}:
		default: // a notice is already waiting
		}
	}
}

// Type implements graph.Types.
func (r *Registry) Type(name string) (graph.Type, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.entries[name]
	return e.typ, ok
}

func (r *Registry) runtime(name string) (graph.Type, Runtime, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.entries[name]
	return e.typ, e.runtime, ok
}

// List returns every type, ordered by name.
func (r *Registry) List() []graph.Type {
	r.mu.Lock()
	defer r.mu.Unlock()
	return sortedTypes(r.entries)
}

// typesSize is the size of the types as a snapshot sends them, before secret defaults are hidden.
func typesSize(entries map[string]entry) int {
	raw, err := json.Marshal(sortedTypes(entries))
	if err != nil {
		return MaxTypesBytes + 1
	}
	return len(raw)
}

func sortedTypes(entries map[string]entry) []graph.Type {
	out := make([]graph.Type, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.typ)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Subscribe signals after the set of types changes. Several changes may arrive as one signal.
func (r *Registry) Subscribe() (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	r.mu.Lock()
	r.subs[ch] = struct{}{}
	r.mu.Unlock()
	return ch, func() {
		r.mu.Lock()
		delete(r.subs, ch)
		r.mu.Unlock()
	}
}

// RegisterBuiltins adds the types that need no plugin.
func RegisterBuiltins(r *Registry, self string) error {
	host, err := json.Marshal(map[string]string{"machine": self})
	if err != nil {
		return err
	}
	runtimes := map[string]Runtime{
		graph.TypeComputer: RuntimeFunc(func(context.Context, Request) (Result, error) {
			return Result{Outputs: map[string]json.RawMessage{graph.PortHost: host}}, nil
		}),
		// Load readings are a once-a-second stream, sent as "metrics" events rather than offers.
		graph.TypeLoad: RuntimeFunc(func(context.Context, Request) (Result, error) { return Result{}, nil }),
		"screen-view":  RuntimeFunc(func(context.Context, Request) (Result, error) { return Result{}, nil }),
		"workspace":    &workspaceRuntime{Self: self},
		"terminal":     RuntimeFunc(func(context.Context, Request) (Result, error) { return Result{}, nil }),
		// Placeholder: the llmapi manager replaces this runtime when it registers.
		"llm-api": RuntimeFunc(func(context.Context, Request) (Result, error) { return Result{}, nil }),
		"status":  RuntimeFunc(func(context.Context, Request) (Result, error) { return Result{Status: Status{State: StateOK}}, nil }),
	}
	for _, t := range graph.SortedTypes(graph.Builtins()) {
		if err := r.Register(t, runtimes[t.Name]); err != nil {
			return err
		}
	}
	return nil
}
