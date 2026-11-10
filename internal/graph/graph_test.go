package graph

import (
	"errors"
	"math"
	"strings"
	"testing"
)

const self = "nSELF"

func load() Node {
	return Node{Type: "load", Title: "Load", Inputs: map[string][]Ref{"host": {{Machine: self, Node: ComputerID, Port: "host"}}}}
}

func TestValidate(t *testing.T) {
	cases := []struct {
		name string
		edit func(*Node)
		ok   bool
	}{
		{"load ok", func(*Node) {}, true},
		{"computer ok", func(n *Node) { *n = Node{Type: "computer", Title: "alpha"} }, true},
		{"unicode title ok", func(n *Node) { n.Title = "負載 GPU" }, true},
		{"unknown type", func(n *Node) { n.Type = "engine" }, false},
		{"empty title", func(n *Node) { n.Title = "" }, false},
		{"blank title", func(n *Node) { n.Title = "   " }, false},
		{"long title", func(n *Node) { n.Title = strings.Repeat("字", 81) }, false},
		{"control character", func(n *Node) { n.Title = "a\x00b" }, false},
		{"nan position", func(n *Node) { n.Position.X = math.NaN() }, false},
		{"infinite position", func(n *Node) { n.Position.Y = math.Inf(1) }, false},
		{"huge position", func(n *Node) { n.Position.X = 2e6 }, false},
		{"load without host", func(n *Node) { n.Inputs = nil }, false},
		{"load on another machine", func(n *Node) { n.Inputs["host"][0].Machine = "nOTHER" }, false},
		{"load with two hosts", func(n *Node) { n.Inputs["host"] = append(n.Inputs["host"], n.Inputs["host"][0]) }, false},
		{"load with extra port", func(n *Node) { n.Inputs["llm"] = []Ref{{Machine: self, Node: "x", Port: "llm"}} }, false},
		{"load with fields", func(n *Node) { n.Fields = map[string]any{"a": 1} }, false},
		{"computer with input", func(n *Node) { n.Type = "computer" }, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			n := load()
			c.edit(&n)
			err := Validate(n, self)
			if c.ok && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !c.ok && !errors.Is(err, ErrInvalid) {
				t.Fatalf("err = %v, want ErrInvalid", err)
			}
		})
	}
}

func TestNewID(t *testing.T) {
	a, b := NewID(), NewID()
	if len(a) != 16 || a == b || strings.ToLower(a) != a {
		t.Fatalf("ids = %q, %q", a, b)
	}
}
