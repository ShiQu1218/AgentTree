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

var (
	ErrNotFound  = errors.New("node not found")
	ErrProtected = errors.New("node is protected")
)

type Patch struct {
	Title    *string         `json:"title"`
	Position *graph.Position `json:"position"`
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

	mu    sync.Mutex
	nodes map[string]graph.Node
	subs  map[chan Change]struct{}
}

// Open loads nodes.json from dir, creating the directory and the Computer node when missing.
// An unreadable file is kept under a new name and replaced by a fresh graph.
func Open(dir, self, computerTitle string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create data folder: %w", err)
	}
	s := &Store{dir: dir, self: self, subs: map[chan Change]struct{}{}}
	nodes, dirty, err := s.load()
	if err != nil {
		return nil, err
	}
	if _, ok := nodes[graph.ComputerID]; !ok {
		// Spread computers out so several do not stack on first view.
		y := float64(crc32.ChecksumIEEE([]byte(self))%computerSlots) * computerSpacing
		computer := graph.Node{ID: graph.ComputerID, Type: graph.TypeComputer, Title: computerTitle, Position: graph.Position{Y: y}}
		if graph.Validate(computer, self) != nil {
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
	s.nodes = nodes
	return s, nil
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
	log.Printf("store: %s is unreadable (%v); kept it as %s and started a fresh graph", fileName, parseErr, filepath.Base(kept))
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
		if err := graph.Validate(n, s.self); err != nil {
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
func (s *Store) commit(next map[string]graph.Node, c Change) error {
	if err := s.write(next); err != nil {
		return err
	}
	s.nodes = next
	for ch := range s.subs {
		select {
		case ch <- c:
		default:
			// A subscriber that cannot keep up is dropped; it reconnects and takes a new snapshot.
			delete(s.subs, ch)
			close(ch)
		}
	}
	return nil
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
	if err := graph.Validate(n, s.self); err != nil {
		return graph.Node{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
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
	if err := graph.Validate(n, s.self); err != nil {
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
	return s.commit(s.with(id, nil), Change{Deleted: true, Node: graph.Node{ID: id}})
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
