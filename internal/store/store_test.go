package store

import (
	"encoding/json"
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
	s, err := Open(dir, machine, "alpha", graph.Builtins())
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

func TestScreenViewEnabledPersists(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, self)
	n, err := s.Create(graph.Node{Type: "screen-view", Title: "Screen view"})
	if err != nil {
		t.Fatal(err)
	}
	for _, enabled := range []bool{false, true} {
		if _, err = s.Update(n.ID, Patch{Fields: map[string]any{"enabled": enabled}}); err != nil {
			t.Fatal(err)
		}
		got, ok := open(t, dir, self).Get(n.ID)
		if !ok || got.Fields["enabled"] != enabled {
			t.Fatalf("enabled was not persisted: %+v", got)
		}
	}
	if _, err = s.Update(n.ID, Patch{Fields: map[string]any{"enabled": "false"}}); !errors.Is(err, graph.ErrInvalid) {
		t.Fatalf("expected boolean validation, got %v", err)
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

func TestCreateStopsAtNodeLimit(t *testing.T) {
	dir := t.TempDir()
	doc := document{Machine: self}
	for range MaxNodes - 1 { // Open adds the computer node
		n := loadNode(self)
		n.ID = graph.NewID()
		doc.Nodes = append(doc.Nodes, n)
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, fileName), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	s := open(t, dir, self)
	if got := len(s.List()); got != MaxNodes {
		t.Fatalf("loaded %d nodes, want %d", got, MaxNodes)
	}
	if _, err := s.Create(loadNode(self)); !errors.Is(err, ErrNodeLimit) {
		t.Fatalf("err = %v, want ErrNodeLimit", err)
	}
	if got := len(open(t, dir, self).List()); got != MaxNodes {
		t.Fatalf("after rejected create: %d nodes", got)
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
	bad := []byte(`{"machine":"nSELF","nodes":[{"id":"x","type":"engine","title":""}]}`)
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

func wiringTypes() graph.TypeSet {
	set := graph.Builtins()
	set["engine"] = graph.Type{Name: "engine", Title: "Engine",
		Inputs:  []graph.Port{{Name: "host", Type: "host"}},
		Outputs: []graph.Port{{Name: "llm", Type: "llm"}},
		Fields:  []graph.Field{{Name: "model", Widget: graph.WidgetSelect}, {Name: "enabled", Widget: graph.WidgetToggle}}}
	set["agent"] = graph.Type{Name: "agent", Title: "Agent",
		Inputs: []graph.Port{{Name: "host", Type: "host"}, {Name: "llm", Type: "llm", Many: true}}}
	return set
}

func hosted(typ string) graph.Node {
	n := loadNode(self)
	n.Type, n.Title = typ, typ
	return n
}

func TestPatchFieldsAndWires(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, self, "alpha", wiringTypes())
	if err != nil {
		t.Fatal(err)
	}
	engine, _ := s.Create(hosted("engine"))
	agent, _ := s.Create(hosted("agent"))

	if _, err := s.Update(engine.ID, Patch{Fields: map[string]any{"model": "m1", "enabled": true}}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Update(engine.ID, Patch{Fields: map[string]any{"enabled": nil}})
	if err != nil || got.Fields["model"] != "m1" || len(got.Fields) != 1 {
		t.Fatalf("fields = %+v, err = %v", got.Fields, err)
	}
	if _, err := s.Update(engine.ID, Patch{Fields: map[string]any{"enabled": "yes"}}); !errors.Is(err, graph.ErrInvalid) {
		t.Fatalf("bad field: err = %v", err)
	}

	wire := graph.Ref{Machine: self, Node: engine.ID, Port: "llm"}
	got, err = s.Update(agent.ID, Patch{Inputs: map[string][]graph.Ref{"llm": {wire}}})
	if err != nil || len(got.Inputs["llm"]) != 1 || len(got.Inputs["host"]) != 1 {
		t.Fatalf("inputs = %+v, err = %v", got.Inputs, err)
	}
	if _, err := s.Update(agent.ID, Patch{Inputs: map[string][]graph.Ref{"llm": {{Machine: self, Node: "missing", Port: "llm"}}}}); !errors.Is(err, graph.ErrInvalid) {
		t.Fatalf("wire to a missing node: err = %v", err)
	}
	if _, err := s.Update(agent.ID, Patch{Inputs: map[string][]graph.Ref{"host": {}}}); !errors.Is(err, graph.ErrInvalid) {
		t.Fatalf("removing the host wire: err = %v", err)
	}

	// Deleting the engine removes the wire that started there.
	changes, cancel := s.Subscribe()
	defer cancel()
	if err := s.Delete(engine.ID); err != nil {
		t.Fatal(err)
	}
	if first := <-changes; !first.Deleted || first.Node.ID != engine.ID {
		t.Fatalf("first change = %+v", first)
	}
	if second := <-changes; second.Node.ID != agent.ID || len(second.Node.Inputs["llm"]) != 0 {
		t.Fatalf("second change = %+v", second)
	}
	if after, _ := s.Get(agent.ID); len(after.Inputs["llm"]) != 0 || len(after.Inputs["host"]) != 1 {
		t.Fatalf("agent after delete = %+v", after)
	}
}

func TestNodeOfMissingPluginIsKept(t *testing.T) {
	dir := t.TempDir()
	s, _ := Open(dir, self, "alpha", wiringTypes())
	engine, err := s.Create(hosted("engine"))
	if err != nil {
		t.Fatal(err)
	}
	s = open(t, dir, self) // the engine plugin is gone
	if _, ok := s.Get(engine.ID); !ok {
		t.Fatal("node was dropped")
	}
	title := "renamed"
	if _, err := s.Update(engine.ID, Patch{Title: &title}); err != nil {
		t.Fatalf("rename: %v", err)
	}
	if _, err := s.Update(engine.ID, Patch{Fields: map[string]any{"model": "x"}}); !errors.Is(err, graph.ErrInvalid) {
		t.Fatalf("editing fields without the plugin: err = %v", err)
	}
	if err := s.Delete(engine.ID); err != nil {
		t.Fatal(err)
	}
}
