package store

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/graph"
)

const self = "nSELF"

func loadNode(machine string) graph.Node {
	return graph.Node{Type: "load", Title: "Load", Inputs: map[string][]graph.Ref{"host": {{Machine: machine, Node: graph.ComputerID, Port: "host"}}}}
}

func open(t *testing.T, dir, machine string) *Store {
	t.Helper()
	s, err := Open(dir, machine, "alpha")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestOpenCreatesComputer(t *testing.T) {
	s := open(t, t.TempDir(), self)
	nodes := s.List()
	if len(nodes) != 1 || nodes[0].ID != graph.ComputerID || nodes[0].Type != "computer" || nodes[0].Title != "alpha" {
		t.Fatalf("nodes = %+v", nodes)
	}
	if nodes[0].Fields == nil || nodes[0].Inputs == nil {
		t.Fatal("maps must not be nil so they encode as {}")
	}
}

func TestCreateUpdateDeletePersist(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, self)
	created, err := s.Create(loadNode(self))
	if err != nil || len(created.ID) != 16 {
		t.Fatalf("created = %+v, err = %v", created, err)
	}
	if got := open(t, dir, self).List(); len(got) != 2 {
		t.Fatalf("after reopen: %d nodes", len(got))
	}
	title, pos := "GPU box", graph.Position{X: 10, Y: 20}
	if _, err := s.Update(created.ID, Patch{Title: &title, Position: &pos}); err != nil {
		t.Fatal(err)
	}
	for _, n := range open(t, dir, self).List() {
		if n.ID == created.ID && (n.Title != title || n.Position != pos) {
			t.Fatalf("update not persisted: %+v", n)
		}
	}
	if err := s.Delete(created.ID); err != nil {
		t.Fatal(err)
	}
	if got := open(t, dir, self).List(); len(got) != 1 {
		t.Fatalf("after delete: %d nodes", len(got))
	}
	if err := s.Delete(created.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
	if _, err := s.Update(created.ID, Patch{Title: &title}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestInvalidRejected(t *testing.T) {
	s := open(t, t.TempDir(), self)
	if _, err := s.Create(loadNode("nOTHER")); !errors.Is(err, graph.ErrInvalid) {
		t.Fatalf("err = %v", err)
	}
	created, _ := s.Create(loadNode(self))
	empty := ""
	if _, err := s.Update(created.ID, Patch{Title: &empty}); !errors.Is(err, graph.ErrInvalid) {
		t.Fatalf("err = %v", err)
	}
}

func TestComputerProtected(t *testing.T) {
	s := open(t, t.TempDir(), self)
	if err := s.Delete(graph.ComputerID); !errors.Is(err, ErrProtected) {
		t.Fatalf("err = %v", err)
	}
	if _, err := s.Create(graph.Node{Type: "computer", Title: "x"}); !errors.Is(err, ErrProtected) {
		t.Fatalf("err = %v", err)
	}
	title := "desk"
	if n, err := s.Update(graph.ComputerID, Patch{Title: &title}); err != nil || n.Title != "desk" {
		t.Fatalf("n = %+v, err = %v", n, err)
	}
}

func next(t *testing.T, ch <-chan Change) Change {
	t.Helper()
	select {
	case c, ok := <-ch:
		if !ok {
			t.Fatal("channel closed")
		}
		return c
	case <-time.After(time.Second):
		t.Fatal("no change received")
	}
	return Change{}
}

func TestSubscribe(t *testing.T) {
	s := open(t, t.TempDir(), self)
	ch, cancel := s.Subscribe()
	created, _ := s.Create(loadNode(self))
	if c := next(t, ch); c.Deleted || c.Node.ID != created.ID {
		t.Fatalf("change = %+v", c)
	}
	_ = s.Delete(created.ID)
	if c := next(t, ch); !c.Deleted || c.Node.ID != created.ID {
		t.Fatalf("change = %+v", c)
	}
	cancel()
	if _, ok := <-ch; ok {
		t.Fatal("channel should be closed after cancel")
	}
	cancel() // a second cancel must not panic
}

func TestSlowSubscriberDropped(t *testing.T) {
	s := open(t, t.TempDir(), self)
	ch, cancel := s.Subscribe()
	defer cancel()
	title := "t"
	for i := 0; i < 200; i++ {
		if _, err := s.Update(graph.ComputerID, Patch{Title: &title}); err != nil {
			t.Fatal(err)
		}
	}
	n := 0
	for range ch {
		n++
	}
	if n == 0 || n >= 200 {
		t.Fatalf("received %d changes; expected a closed channel after the buffer filled", n)
	}
}

func TestCorruptFileIsKept(t *testing.T) {
	dir := t.TempDir()
	bad := []byte(`{"machine":"nSELF","nodes":[`)
	if err := os.WriteFile(filepath.Join(dir, "nodes.json"), bad, 0o600); err != nil {
		t.Fatal(err)
	}
	s := open(t, dir, self)
	if got := s.List(); len(got) != 1 || got[0].ID != graph.ComputerID {
		t.Fatalf("nodes = %+v", got)
	}
	kept, _ := filepath.Glob(filepath.Join(dir, "nodes.corrupt-*.json"))
	if len(kept) != 1 {
		t.Fatalf("kept files = %v", kept)
	}
	if raw, _ := os.ReadFile(kept[0]); string(raw) != string(bad) {
		t.Fatalf("kept content = %q", raw)
	}
}

func TestInvalidStoredNodeIsCorrupt(t *testing.T) {
	dir := t.TempDir()
	bad := []byte(`{"machine":"nSELF","nodes":[{"id":"x","type":"engine","title":"t"}]}`)
	if err := os.WriteFile(filepath.Join(dir, "nodes.json"), bad, 0o600); err != nil {
		t.Fatal(err)
	}
	s := open(t, dir, self)
	if got := s.List(); len(got) != 1 {
		t.Fatalf("nodes = %+v", got)
	}
	if kept, _ := filepath.Glob(filepath.Join(dir, "nodes.corrupt-*.json")); len(kept) != 1 {
		t.Fatalf("kept files = %v", kept)
	}
}

func TestMachineIDChange(t *testing.T) {
	dir := t.TempDir()
	created, err := open(t, dir, "nOLD").Create(loadNode("nOLD"))
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range open(t, dir, "nNEW").List() {
		if n.ID == created.ID && n.Inputs["host"][0].Machine != "nNEW" {
			t.Fatalf("host ref = %+v", n.Inputs["host"][0])
		}
	}
	// The rewrite must be persisted, not only applied in memory.
	if got := open(t, dir, "nNEW").List(); len(got) != 2 {
		t.Fatalf("nodes = %+v", got)
	}
}

func TestFailedWriteKeepsState(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	s := open(t, dir, self)
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(loadNode(self)); err == nil {
		t.Fatal("expected a write error")
	}
	if got := s.List(); len(got) != 1 {
		t.Fatalf("state changed after a failed write: %+v", got)
	}
}

func TestListReturnsCopies(t *testing.T) {
	s := open(t, t.TempDir(), self)
	created, _ := s.Create(loadNode(self))
	for _, n := range s.List() {
		if n.ID == created.ID {
			n.Inputs["host"][0].Machine = "tampered"
		}
	}
	for _, n := range s.List() {
		if n.ID == created.ID && n.Inputs["host"][0].Machine != self {
			t.Fatal("List exposed internal state")
		}
	}
}
