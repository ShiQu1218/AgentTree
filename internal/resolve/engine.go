package resolve

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"reflect"
	"sort"
	"sync"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/event"
	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/store"
)

const (
	defaultTimeout   = 10 * time.Second
	subscriberBuffer = 256
)

var (
	ErrNotFound = errors.New("node not found")
	ErrNoCall   = errors.New("this node has no such action")
)

// Output is one published offer, tagged with its port type so the receiving
// machine can check a wire without knowing the sender's node types.
type Output struct {
	Type  string          `json:"type"`
	Value json.RawMessage `json:"value"`
}

// State is the live side of a node: what it offers and how it is doing.
type State struct {
	Outputs map[string]Output `json:"outputs"`
	Status  Status            `json:"status"`
}

// Update is one change of a node's state.
type Update struct {
	ID      string
	State   State
	Deleted bool
}

// Delivery describes one offer on its way into a node.
type Delivery struct {
	Ref   graph.Ref  // where the offer comes from
	To    string     // the receiving node on this machine
	Port  graph.Port // the receiving input port
	Value json.RawMessage
}

// Peers is the event stream of the other machines: "machines", "snapshot",
// "state" and "node.deleted" events with Machine set.
type Peers interface {
	Subscribe() (<-chan event.Event, func())
}

type Options struct {
	Self     string
	Store    *store.Store
	Registry *Registry
	Peers    Peers // nil: offers from other machines are never available
	// Deliver may rewrite an offer before a node sees it; tunnels hook in here.
	// Returning nil withholds the offer.
	Deliver func(d Delivery) json.RawMessage
	// Publish rewrites outputs before they are stored or sent to subscribers.
	Publish func(nodeID string, outputs map[string]Output) map[string]Output
	Timeout time.Duration                    // per Resolve call; default 10s
	Log     func(format string, args ...any) // default log.Printf
}

type Engine struct {
	o Options

	mu      sync.Mutex
	states  map[string]State
	sizes   map[string]int // stateSize of each state; their sum stays under MaxStatesBytes
	total   int
	tooBig  map[string]bool // nodes whose state was replaced by tooLarge
	subs    map[chan Update]struct{}
	pending []Update // results pushed by runtimes, waiting for the loop
	refresh []string
	kick    chan struct{}

	// Owned by the Run goroutine.
	nodes  map[string]graph.Node
	remote map[string]map[string]map[string]Output // machine → node → port; a missing machine is offline
}

func New(o Options) *Engine {
	if o.Timeout <= 0 {
		o.Timeout = defaultTimeout
	}
	if o.Log == nil {
		o.Log = log.Printf
	}
	return &Engine{
		o:      o,
		states: map[string]State{},
		sizes:  map[string]int{},
		tooBig: map[string]bool{},
		subs:   map[chan Update]struct{}{},
		kick:   make(chan struct{}, 1),
		nodes:  map[string]graph.Node{},
		remote: map[string]map[string]map[string]Output{},
	}
}

// SetDeliver replaces Options.Deliver. Call it before Run.
func (e *Engine) SetDeliver(f func(d Delivery) json.RawMessage) { e.o.Deliver = f }

// Refresh schedules another resolution of the named nodes. Safe from any goroutine.
func (e *Engine) Refresh(nodeIDs ...string) {
	e.mu.Lock()
	e.refresh = append(e.refresh, nodeIDs...)
	e.mu.Unlock()
	select {
	case e.kick <- struct{}{}:
	default:
	}
}

// Emit lets a runtime publish a new result for a node without being asked,
// for example when a model finishes loading. It is safe to call from any
// goroutine, including from inside Resolve.
func (e *Engine) Emit(nodeID string, r Result) {
	e.mu.Lock()
	e.pending = append(e.pending, Update{ID: nodeID, State: State{Outputs: rawOutputs(r.Outputs), Status: r.Status}})
	e.mu.Unlock()
	select {
	case e.kick <- struct{}{}:
	default:
	}
}

// rawOutputs carries a Result through the pending queue; port types are filled in by the loop.
func rawOutputs(values map[string]json.RawMessage) map[string]Output {
	out := make(map[string]Output, len(values))
	for port, v := range values {
		out[port] = Output{Value: v}
	}
	return out
}

// Subscribe returns every node's current state, then each change. The channel
// is closed by cancel, or when the subscriber falls more than its buffer behind.
func (e *Engine) Subscribe() (map[string]State, <-chan Update, func()) {
	ch := make(chan Update, subscriberBuffer)
	e.mu.Lock()
	defer e.mu.Unlock()
	e.subs[ch] = struct{}{}
	return maps.Clone(e.states), ch, func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		if _, ok := e.subs[ch]; ok {
			delete(e.subs, ch)
			close(ch)
		}
	}
}

// Call runs a named action of a node's runtime.
func (e *Engine) Call(ctx context.Context, nodeID, name string, args json.RawMessage) (json.RawMessage, error) {
	node, ok := e.o.Store.Get(nodeID)
	if !ok {
		return nil, ErrNotFound
	}
	_, rt, ok := e.o.Registry.runtime(node.Type)
	if !ok {
		return nil, ErrNoCall
	}
	caller, ok := rt.(Caller)
	if !ok {
		return nil, ErrNoCall
	}
	return caller.Call(ctx, node, name, args)
}

// Run resolves until ctx ends.
func (e *Engine) Run(ctx context.Context) {
	changes, stopStore := e.o.Store.Subscribe()
	defer func() { stopStore() }()
	types, stopTypes := e.o.Registry.Subscribe()
	defer stopTypes()
	var peers <-chan event.Event
	stopPeers := func() {}
	defer func() { stopPeers() }()

	dirty := map[string]bool{}
	reload := func() {
		old := e.nodes
		e.nodes = map[string]graph.Node{}
		for _, n := range e.o.Store.List() {
			e.nodes[n.ID] = n
			dirty[n.ID] = true
		}
		for id, n := range old {
			if _, ok := e.nodes[id]; !ok {
				e.forget(n)
			}
		}
	}
	reload()

	for {
		// Peer streams cost the other machines work, so they are open only while a wire needs them.
		switch needed := e.o.Peers != nil && e.hasRemoteWires(); {
		case needed && peers == nil:
			peers, stopPeers = e.o.Peers.Subscribe()
		case !needed && peers != nil:
			stopPeers()
			peers, stopPeers = nil, func() {}
			e.remote = map[string]map[string]map[string]Output{}
		}
		e.settle(ctx, dirty)
		clear(dirty)

		select {
		case <-ctx.Done():
			return
		case c, ok := <-changes:
			if !ok { // fell behind; start again from the stored graph
				stopStore()
				changes, stopStore = e.o.Store.Subscribe()
				reload()
				continue
			}
			e.applyChange(c, dirty)
		case <-types:
			for id := range e.nodes {
				dirty[id] = true
			}
		case ev, ok := <-peers:
			if !ok {
				stopPeers()
				peers, stopPeers = nil, func() {}
				e.markRemote("", dirty)
				e.remote = map[string]map[string]map[string]Output{}
				continue
			}
			e.applyPeerEvent(ev, dirty)
		case <-e.kick:
			e.applyPending(dirty)
		}
	}
}

func (e *Engine) applyChange(c store.Change, dirty map[string]bool) {
	old, existed := e.nodes[c.Node.ID]
	if c.Deleted {
		if existed {
			delete(e.nodes, c.Node.ID)
			e.forget(old)
			e.markDependents(c.Node.ID, dirty)
		}
		return
	}
	e.nodes[c.Node.ID] = c.Node
	// Moving or renaming a node changes nothing a runtime depends on.
	if !existed || old.Type != c.Node.Type || !reflect.DeepEqual(old.Fields, c.Node.Fields) || !reflect.DeepEqual(old.Inputs, c.Node.Inputs) {
		dirty[c.Node.ID] = true
	}
}

// forget drops the state of a deleted node and tells its runtime.
func (e *Engine) forget(n graph.Node) {
	if e.o.Publish != nil {
		e.o.Publish(n.ID, nil)
	}
	if _, rt, ok := e.o.Registry.runtime(n.Type); ok {
		if remover, ok := rt.(Remover); ok {
			remover.Remove(n.ID)
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, ok := e.states[n.ID]; ok {
		delete(e.states, n.ID)
		e.total -= e.sizes[n.ID]
		delete(e.sizes, n.ID)
		delete(e.tooBig, n.ID)
		e.retryTooBig()
		e.publish(Update{ID: n.ID, Deleted: true})
	}
}

func (e *Engine) applyPending(dirty map[string]bool) {
	e.mu.Lock()
	pending := e.pending
	e.pending = nil
	refresh := e.refresh
	e.refresh = nil
	e.mu.Unlock()
	for _, id := range refresh {
		if _, ok := e.nodes[id]; ok {
			dirty[id] = true
		}
	}
	for _, u := range pending {
		node, ok := e.nodes[u.ID]
		if !ok {
			continue
		}
		t, ok := e.o.Registry.Type(node.Type)
		if !ok {
			continue
		}
		values := make(map[string]json.RawMessage, len(u.State.Outputs))
		for port, out := range u.State.Outputs {
			values[port] = out.Value
		}
		e.store(node.ID, State{Outputs: typedOutputs(t, values), Status: normalize(u.State.Status)}, dirty)
	}
}

func (e *Engine) applyPeerEvent(ev event.Event, dirty map[string]bool) {
	switch ev.Type {
	case "machines":
		var machines []struct{ ID, State string }
		if json.Unmarshal(ev.Data, &machines) != nil {
			return
		}
		online := map[string]bool{}
		for _, m := range machines {
			online[m.ID] = m.State == "online"
		}
		for machine := range e.remote {
			if !online[machine] {
				delete(e.remote, machine)
				e.markRemote(machine, dirty)
			}
		}
	case "snapshot":
		var data struct {
			States map[string]State
			Stale  bool
		}
		if ev.Machine == "" || json.Unmarshal(ev.Data, &data) != nil {
			return
		}
		if data.Stale {
			delete(e.remote, ev.Machine)
		} else {
			nodes := make(map[string]map[string]Output, len(data.States))
			for id, st := range data.States {
				nodes[id] = st.Outputs
			}
			e.remote[ev.Machine] = nodes
		}
		e.markRemote(ev.Machine, dirty)
	case "state":
		var data struct {
			ID    string
			State State
		}
		nodes, ok := e.remote[ev.Machine]
		if !ok || json.Unmarshal(ev.Data, &data) != nil || data.ID == "" {
			return
		}
		if !reflect.DeepEqual(nodes[data.ID], data.State.Outputs) {
			nodes[data.ID] = data.State.Outputs
			e.markRemote(ev.Machine, dirty)
		}
	case "node.deleted":
		var data struct{ ID string }
		nodes, ok := e.remote[ev.Machine]
		if !ok || json.Unmarshal(ev.Data, &data) != nil {
			return
		}
		if _, had := nodes[data.ID]; had {
			delete(nodes, data.ID)
			e.markRemote(ev.Machine, dirty)
		}
	}
}

func (e *Engine) hasRemoteWires() bool {
	for _, n := range e.nodes {
		for _, refs := range n.Inputs {
			for _, r := range refs {
				if r.Machine != e.o.Self {
					return true
				}
			}
		}
	}
	return false
}

// markRemote marks the nodes wired to machine, or to any other machine when machine is "".
func (e *Engine) markRemote(machine string, dirty map[string]bool) {
	for id, n := range e.nodes {
		for _, refs := range n.Inputs {
			for _, r := range refs {
				if r.Machine != e.o.Self && (machine == "" || r.Machine == machine) {
					dirty[id] = true
				}
			}
		}
	}
}

func (e *Engine) markDependents(source string, dirty map[string]bool) {
	for id, n := range e.nodes {
		for _, refs := range n.Inputs {
			for _, r := range refs {
				if r.Machine == e.o.Self && r.Node == source {
					dirty[id] = true
				}
			}
		}
	}
}

// settle resolves the dirty nodes, sources before the nodes that use them, so
// each node is asked once per change.
func (e *Engine) settle(ctx context.Context, dirty map[string]bool) {
	if len(dirty) == 0 {
		return
	}
	for _, id := range e.order() {
		if !dirty[id] || ctx.Err() != nil {
			continue
		}
		e.store(id, e.resolve(ctx, e.nodes[id]), dirty)
	}
}

// order lists the local nodes with every node after the local nodes it is wired from.
func (e *Engine) order() []string {
	ids := make([]string, 0, len(e.nodes))
	for id := range e.nodes {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]string, 0, len(ids))
	done := map[string]bool{}
	var visit func(id string)
	visit = func(id string) {
		if done[id] {
			return
		}
		done[id] = true // also stops a loop that slipped past validation
		for _, refs := range e.nodes[id].Inputs {
			for _, r := range refs {
				if _, ok := e.nodes[r.Node]; ok && r.Machine == e.o.Self {
					visit(r.Node)
				}
			}
		}
		out = append(out, id)
	}
	for _, id := range ids {
		visit(id)
	}
	return out
}

// store records a node's new state and marks the nodes that use its offers.
func (e *Engine) store(id string, next State, dirty map[string]bool) {
	if e.o.Publish != nil {
		next.Outputs = e.o.Publish(id, next.Outputs)
	}
	e.mu.Lock()
	old, had := e.states[id]
	if had && reflect.DeepEqual(old, next) {
		e.mu.Unlock()
		return
	}
	size := stateSize(id, next)
	// A state that grows all states past the budget is replaced, not sent:
	// the snapshot event would exceed the peers' limit.
	replaced := e.total-e.sizes[id]+size > MaxStatesBytes && size > e.sizes[id]
	if replaced {
		next = tooLarge()
		size = stateSize(id, next)
	}
	if had && reflect.DeepEqual(old, next) {
		e.mu.Unlock()
		e.unpublish(id, replaced)
		return
	}
	freed := size < e.sizes[id]
	e.states[id] = next
	e.total += size - e.sizes[id]
	e.sizes[id] = size
	if replaced {
		e.tooBig[id] = true
	} else {
		delete(e.tooBig, id)
		if freed {
			e.retryTooBig()
		}
	}
	e.publish(Update{ID: id, State: next})
	e.mu.Unlock()
	e.unpublish(id, replaced)
	if !reflect.DeepEqual(old.Outputs, next.Outputs) {
		e.markDependents(id, dirty)
	}
}

// unpublish releases what Publish set up for outputs that were then replaced.
func (e *Engine) unpublish(id string, replaced bool) {
	if replaced && e.o.Publish != nil {
		e.o.Publish(id, nil)
	}
}

// retryTooBig resolves again the nodes refused for lack of room, now that
// some is free. The caller holds e.mu.
func (e *Engine) retryTooBig() {
	if len(e.tooBig) == 0 {
		return
	}
	for id := range e.tooBig {
		e.refresh = append(e.refresh, id)
	}
	select {
	case e.kick <- struct{}{}:
	default:
	}
}

// publish delivers without blocking. The caller holds e.mu.
func (e *Engine) publish(u Update) {
	for ch := range e.subs {
		select {
		case ch <- u:
		default:
			delete(e.subs, ch)
			close(ch)
		}
	}
}

func (e *Engine) resolve(ctx context.Context, n graph.Node) State {
	t, rt, ok := e.o.Registry.runtime(n.Type)
	if !ok {
		return State{Outputs: map[string]Output{}, Status: Status{State: StatePluginMissing}}
	}
	req := Request{Node: n.Clone(), Type: t, Inputs: map[string][]Input{}}
	offline, mismatch := false, ""
	for _, port := range t.Inputs {
		for _, ref := range n.Inputs[port.Name] {
			in := Input{Ref: ref}
			out, reachable := e.lookup(ref)
			switch {
			case !reachable:
				in.Offline, offline = true, true
			case out.Type != "" && out.Type != port.Type:
				mismatch = fmt.Sprintf("Input %q takes %s wires, but it is wired to a %s port.", port.Name, port.Type, out.Type)
			case len(out.Value) > 0:
				in.Offer = out.Value
				if e.o.Deliver != nil {
					in.Offer = e.o.Deliver(Delivery{Ref: ref, To: n.ID, Port: port, Value: out.Value})
				}
			}
			req.Inputs[port.Name] = append(req.Inputs[port.Name], in)
		}
	}

	res, err := e.call(ctx, rt, req)
	if err != nil {
		return State{Outputs: map[string]Output{}, Status: Status{State: StateError, Message: err.Error()}}
	}
	status := normalize(res.Status)
	if status.State == StateOK {
		switch {
		case mismatch != "":
			status = Status{State: StateError, Message: mismatch}
		case offline:
			status.State = StateOfflineInput // the runtime's own message stays
		}
	}
	return State{Outputs: typedOutputs(t, res.Outputs), Status: status}
}

func (e *Engine) call(ctx context.Context, rt Runtime, req Request) (res Result, err error) {
	ctx, cancel := context.WithTimeout(ctx, e.o.Timeout)
	defer cancel()
	defer func() {
		if p := recover(); p != nil {
			e.o.Log("resolve: node %s (%s) panicked: %v", req.Node.ID, req.Node.Type, p)
			err = errors.New("the node type failed unexpectedly")
		}
	}()
	return rt.Resolve(ctx, req)
}

// lookup returns what the wire's source publishes. reachable is false when the source's machine is offline.
func (e *Engine) lookup(ref graph.Ref) (out Output, reachable bool) {
	if ref.Machine == e.o.Self {
		e.mu.Lock()
		defer e.mu.Unlock()
		return e.states[ref.Node].Outputs[ref.Port], true
	}
	nodes, ok := e.remote[ref.Machine]
	if !ok {
		return Output{}, false
	}
	return nodes[ref.Node][ref.Port], true
}

func normalize(s Status) Status {
	if s.State == "" {
		s.State = StateOK
	}
	return s
}

// typedOutputs keeps the declared ports that carry a value.
func typedOutputs(t graph.Type, values map[string]json.RawMessage) map[string]Output {
	out := map[string]Output{}
	for _, port := range t.Outputs {
		v := bytes.TrimSpace(values[port.Name])
		if len(v) == 0 || bytes.Equal(v, []byte("null")) || !json.Valid(v) {
			continue
		}
		out[port.Name] = Output{Type: port.Type, Value: json.RawMessage(v)}
	}
	return out
}
