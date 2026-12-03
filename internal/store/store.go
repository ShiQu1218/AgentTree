// Package store keeps the nodes this machine owns in nodes.json.
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"log"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/graph"
)

const (
	fileName         = "nodes.json"
	subscriberBuffer = 64
	computerSpacing  = 160
	computerSlots    = 8
)

// MaxNodes caps the nodes on one machine. Every peer receives this machine's
// nodes as one snapshot event, and a snapshot over the event size limit leaves
// the machine shown offline everywhere.
const MaxNodes = 1000

// MaxNodesBytes caps the encoded size of this machine's nodes for the same
// reason: a node can hold several text fields of up to 4 KiB, so the count
// alone does not keep the snapshot under the 4 MiB event limit. The other
// half of the event is left for node types and runtime states, capped by
// resolve.MaxTypesBytes and resolve.MaxStatesBytes.
const MaxNodesBytes = 2 << 20

var (
	ErrNotFound  = errors.New("node not found")
	ErrProtected = errors.New("node is protected")
	ErrNodeLimit = errors.New("node limit reached")
	ErrSizeLimit = errors.New("node size limit reached")
)

// Patch changes part of a node. Fields are merged by name, and a null value
// returns that field to its default. Inputs are replaced port by port, and an
// empty list removes every wire of that port.
type Patch struct {
	Title    *string                `json:"title"`
	Position *graph.Position        `json:"position"`
	Fields   map[string]any         `json:"fields"`
	Inputs   map[string][]graph.Ref `json:"inputs"`
}

type Change struct {
	Deleted bool
	Node    graph.Node // for a delete only ID is set
}

type document struct {
	Machine string       `json:"machine"`
	Nodes   []graph.Node `json:"nodes"`
}

type Store struct {
	dir, self string
	types     graph.Types

	mu       sync.Mutex
	nodes    map[string]graph.Node
	size     int // encoded size of nodes, kept under MaxNodesBytes by commit
	subs     map[chan Change]struct{}
	warnings []string
}

// Open loads nodes.json from dir, creating the directory and the Computer node when missing.
// An unreadable file is kept under a new name and replaced by a fresh graph.
// A stored node whose type is not installed is kept as it is.
func Open(dir, self, computerTitle string, types graph.Types) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create data folder: %w", err)
	}
	s := &Store{dir: dir, self: self, types: types, subs: map[chan Change]struct{}{}}
	nodes, dirty, err := s.load()
	if err != nil {
		return nil, err
	}
	if _, ok := nodes[graph.ComputerID]; !ok {
		// Spread computers out so several do not stack on first view.
		y := float64(crc32.ChecksumIEEE([]byte(self))%computerSlots) * computerSpacing
		computer := graph.Node{ID: graph.ComputerID, Type: graph.TypeComputer, Title: computerTitle, Position: graph.Position{Y: y}}
		if graph.ValidateBase(computer) != nil {
			computer.Title = "Computer"
		}
		nodes[graph.ComputerID] = computer.Clone()
		dirty = true
	}
	if dirty {
		if err := s.write(nodes); err != nil {
			return nil, err
		}
	}
	if s.size, err = encodedSize(nodes); err != nil {
		return nil, err
	}
	s.nodes = nodes
	return s, nil
}

// encodedSize is the size of nodes as a snapshot sends them, before secrets are hidden.
func encodedSize(nodes map[string]graph.Node) (int, error) {
	raw, err := json.Marshal(sorted(nodes))
	if err != nil {
		return 0, fmt.Errorf("encode nodes: %w", err)
	}
	return len(raw), nil
}

func (s *Store) path() string { return filepath.Join(s.dir, fileName) }

func (s *Store) load() (nodes map[string]graph.Node, dirty bool, err error) {
	raw, err := os.ReadFile(s.path())
	if errors.Is(err, os.ErrNotExist) {
		return map[string]graph.Node{}, true, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("read %s: %w", fileName, err)
	}
	nodes, dirty, parseErr := s.parse(raw)
	if parseErr == nil {
		return nodes, dirty, nil
	}
	kept := filepath.Join(s.dir, fmt.Sprintf("nodes.corrupt-%d.json", time.Now().UnixNano()))
	if err := os.Rename(s.path(), kept); err != nil {
		return nil, false, fmt.Errorf("%s is unreadable (%v) and could not be set aside: %w", fileName, parseErr, err)
	}
	warning := fmt.Sprintf("%s is unreadable (%v); kept it as %s and started a fresh graph", fileName, parseErr, filepath.Base(kept))
	s.warnings = append(s.warnings, warning)
	log.Printf("store: %s", warning)
	return map[string]graph.Node{}, true, nil
}

func (s *Store) parse(raw []byte) (map[string]graph.Node, bool, error) {
	var doc document
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, false, err
	}
	moved := doc.Machine != "" && doc.Machine != s.self
	nodes := make(map[string]graph.Node, len(doc.Nodes))
	for _, n := range doc.Nodes {
		n = n.Clone()
		if moved {
			// The Tailscale node ID changed, for example after signing in again.
			for _, refs := range n.Inputs {
				for i := range refs {
					if refs[i].Machine == doc.Machine {
						refs[i].Machine = s.self
					}
				}
			}
		}
		if _, dup := nodes[n.ID]; n.ID == "" || dup {
			return nil, false, fmt.Errorf("missing or duplicate node id %q", n.ID)
		}
		if (n.ID == graph.ComputerID) != (n.Type == graph.TypeComputer) {
			return nil, false, fmt.Errorf("node %q has the wrong type", n.ID)
		}
		// Only the base rules: a plugin may be missing or may have changed its ports.
		if err := graph.ValidateBase(n); err != nil {
			return nil, false, fmt.Errorf("node %q: %w", n.ID, err)
		}
		nodes[n.ID] = n
	}
	return nodes, moved, nil
}

func sorted(nodes map[string]graph.Node) []graph.Node {
	out := make([]graph.Node, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, n.Clone())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (s *Store) write(nodes map[string]graph.Node) error {
	raw, err := json.MarshalIndent(document{Machine: s.self, Nodes: sorted(nodes)}, "", "  ")
	if err != nil {
		return fmt.Errorf("encode %s: %w", fileName, err)
	}
	tmp := s.path() + ".tmp"
	if err := writeSynced(tmp, raw); err != nil {
		return fmt.Errorf("write %s: %w", fileName, err)
	}
	if err := os.Rename(tmp, s.path()); err != nil {
		return fmt.Errorf("replace %s: %w", fileName, err)
	}
	return nil
}

// writeSynced flushes to disk before the rename, so a power cut cannot leave an empty nodes.json.
func writeSynced(path string, raw []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(raw); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// commit persists next, then swaps it in and notifies subscribers. The caller holds s.mu.
// A change that grows the nodes past MaxNodesBytes is refused; one that does not
// grow them still passes, so a store saved before the limit can be trimmed.
func (s *Store) commit(next map[string]graph.Node, changes ...Change) error {
	size, err := encodedSize(next)
	if err != nil {
		return err
	}
	if size > MaxNodesBytes && size > s.size {
		return ErrSizeLimit
	}
	if err := s.write(next); err != nil {
		return err
	}
	s.nodes, s.size = next, size
	for ch := range s.subs {
		for _, c := range changes {
			select {
			case ch <- c:
				continue
			default:
			}
			// A subscriber that cannot keep up is dropped; it reconnects and takes a new snapshot.
			delete(s.subs, ch)
			close(ch)
			break
		}
	}
	return nil
}

// check applies every rule to a node about to be stored. The caller holds s.mu.
func (s *Store) check(n graph.Node) error {
	if err := graph.Validate(n, s.self, s.types); err != nil {
		return err
	}
	return graph.CheckWires(n, s.self, s.types, func(id string) (graph.Node, bool) {
		found, ok := s.nodes[id]
		return found, ok
	})
}

func (s *Store) with(id string, n *graph.Node) map[string]graph.Node {
	next := make(map[string]graph.Node, len(s.nodes)+1)
	for k, v := range s.nodes {
		if k != id {
			next[k] = v
		}
	}
	if n != nil {
		next[id] = *n
	}
	return next
}

func (s *Store) List() []graph.Node {
	s.mu.Lock()
	defer s.mu.Unlock()
	return sorted(s.nodes)
}

func (s *Store) Create(n graph.Node) (graph.Node, error) {
	if n.Type == graph.TypeComputer {
		return graph.Node{}, ErrProtected
	}
	n = n.Clone()
	n.ID = graph.NewID()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.nodes) >= MaxNodes {
		return graph.Node{}, ErrNodeLimit
	}
	if err := s.check(n); err != nil {
		return graph.Node{}, err
	}
	if err := s.commit(s.with(n.ID, &n), Change{Node: n.Clone()}); err != nil {
		return graph.Node{}, err
	}
	return n.Clone(), nil
}

func (s *Store) Update(id string, p Patch) (graph.Node, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	current, ok := s.nodes[id]
	if !ok {
		return graph.Node{}, ErrNotFound
	}
	n := current.Clone()
	if p.Title != nil {
		n.Title = *p.Title
	}
	if p.Position != nil {
		n.Position = *p.Position
	}
	for name, value := range p.Fields {
		if value == nil {
			delete(n.Fields, name)
		} else {
			n.Fields[name] = value
		}
	}
	for port, refs := range p.Inputs {
		if len(refs) == 0 {
			delete(n.Inputs, port)
		} else {
			n.Inputs[port] = append([]graph.Ref(nil), refs...)
		}
	}
	if _, installed := s.types.Type(n.Type); !installed && p.Fields == nil && p.Inputs == nil {
		// A node whose plugin is missing can still be renamed and moved.
		if err := graph.ValidateBase(n); err != nil {
			return graph.Node{}, err
		}
	} else if err := s.check(n); err != nil {
		return graph.Node{}, err
	}
	if err := s.commit(s.with(id, &n), Change{Node: n.Clone()}); err != nil {
		return graph.Node{}, err
	}
	return n.Clone(), nil
}

func (s *Store) Delete(id string) error {
	if id == graph.ComputerID {
		return ErrProtected
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.nodes[id]; !ok {
		return ErrNotFound
	}
	next := s.with(id, nil)
	changes := []Change{{Deleted: true, Node: graph.Node{ID: id}}}
	// Wires from the deleted node go with it, or they would hold their ports unseen.
	for otherID, other := range next {
		stripped, changed := withoutWiresFrom(other, s.self, id)
		if changed {
			next[otherID] = stripped
			changes = append(changes, Change{Node: stripped.Clone()})
		}
	}
	return s.commit(next, changes...)
}

func withoutWiresFrom(n graph.Node, machine, source string) (graph.Node, bool) {
	changed := false
	out := n.Clone()
	for port, refs := range out.Inputs {
		kept := refs[:0]
		for _, r := range refs {
			if r.Machine == machine && r.Node == source {
				changed = true
				continue
			}
			kept = append(kept, r)
		}
		if len(kept) == 0 {
			delete(out.Inputs, port)
		} else {
			out.Inputs[port] = kept
		}
	}
	return out, changed
}

// Get returns one node.
func (s *Store) Get(id string) (graph.Node, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, ok := s.nodes[id]
	return n.Clone(), ok
}

// Subscribe returns changes made after the call. The channel is closed by cancel,
// or when the subscriber falls more than its buffer behind.
func (s *Store) Subscribe() (<-chan Change, func()) {
	ch := make(chan Change, subscriberBuffer)
	s.mu.Lock()
	s.subs[ch] = struct{}{}
	s.mu.Unlock()
	return ch, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if _, ok := s.subs[ch]; ok {
			delete(s.subs, ch)
			close(ch)
		}
	}
}

// Warnings returns recovery notices from opening the store.
func (s *Store) Warnings() []string { return append([]string{}, s.warnings...) }
