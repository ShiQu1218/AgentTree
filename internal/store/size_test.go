package store

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ShiQu1218/AgentTree/internal/graph"
)

func workspaceNode(path string) graph.Node {
	return graph.Node{
		Type:   "workspace",
		Title:  "Workspace",
		Fields: map[string]any{"path": path},
		Inputs: map[string][]graph.Ref{"host": {{Machine: self, Node: graph.ComputerID, Port: "host"}}},
	}
}

// seedBytes writes nodes.json with workspace nodes until their encoding
// reaches total bytes, counting the computer node Open will add.
func seedBytes(t *testing.T, dir string, total int) {
	t.Helper()
	doc := document{Machine: self}
	computer, err := json.Marshal(graph.Node{ID: graph.ComputerID, Type: graph.TypeComputer, Title: "alpha"})
	if err != nil {
		t.Fatal(err)
	}
	size := 2 + len(computer) // the list brackets and the computer node
	for {
		n := workspaceNode(strings.Repeat("a", 4096))
		n.ID = graph.NewID()
		one, err := json.Marshal(n)
		if err != nil {
			t.Fatal(err)
		}
		if size+1+len(one) > total {
			// Pad with one shorter node so the seed ends close to total.
			if short := total - size - 1 - (len(one) - 4096); short > 0 {
				n.Fields["path"] = strings.Repeat("a", short)
				doc.Nodes = append(doc.Nodes, n)
			}
			break
		}
		size += 1 + len(one)
		doc.Nodes = append(doc.Nodes, n)
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, fileName), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCreateStopsAtSizeLimit(t *testing.T) {
	dir := t.TempDir()
	seedBytes(t, dir, MaxNodesBytes-512) // room for a small node, not a full one
	s := open(t, dir, self)
	if got := len(s.List()); got >= MaxNodes {
		t.Fatalf("seeded %d nodes; the size limit must bite before the count limit", got)
	}
	if _, err := s.Create(workspaceNode(strings.Repeat("b", 4096))); !errors.Is(err, ErrSizeLimit) {
		t.Fatalf("err = %v, want ErrSizeLimit", err)
	}
	if _, err := s.Create(loadNode(self)); err != nil {
		t.Fatalf("a node that still fits must be created: %v", err)
	}
	if got := len(open(t, dir, self).List()); got != len(s.List()) {
		t.Fatalf("a rejected create must not be persisted")
	}
}

func TestUpdateCannotGrowPastSizeLimit(t *testing.T) {
	dir := t.TempDir()
	seedBytes(t, dir, MaxNodesBytes+8192) // e.g. written before the limit existed
	s := open(t, dir, self)
	var id string
	for _, n := range s.List() {
		if n.Type == "workspace" {
			id = n.ID
			break
		}
	}
	if _, err := s.Update(id, Patch{Fields: map[string]any{"path": nil}}); err != nil {
		t.Fatalf("a shrinking update must pass: %v", err)
	}
	if _, err := s.Update(id, Patch{Fields: map[string]any{"path": strings.Repeat("c", 4096)}}); !errors.Is(err, ErrSizeLimit) {
		t.Fatalf("err = %v, want ErrSizeLimit", err)
	}
	moved := graph.Position{X: 5, Y: 5} // encodes as long as the old one
	if _, err := s.Update(id, Patch{Position: &moved}); err != nil {
		t.Fatalf("an update that does not grow the store must pass: %v", err)
	}
	if err := s.Delete(id); err != nil {
		t.Fatalf("a delete must pass over the limit: %v", err)
	}
}
