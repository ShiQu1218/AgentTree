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
		{"wired to itself", func(n *Node) { n.ID = "computer" }, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			n := load()
			c.edit(&n)
			err := Validate(n, self, Builtins())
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

func testTypes() TypeSet {
	set := Builtins()
	set["engine"] = Type{Name: "engine", Title: "Engine",
		Inputs:  []Port{{Name: "host", Type: "host"}},
		Outputs: []Port{{Name: "llm", Type: "llm"}},
		Fields:  []Field{{Name: "enabled", Widget: WidgetToggle}, {Name: "context", Widget: WidgetNumber, Default: 64000}, {Name: "model", Widget: WidgetSelect}}}
	set["agent"] = Type{Name: "agent", Title: "Agent",
		Inputs:  []Port{{Name: "host", Type: "host"}, {Name: "llm", Type: "llm", Many: true}, {Name: "one", Type: "llm"}},
		Outputs: []Port{{Name: "session", Type: "session"}, {Name: "llm", Type: "llm"}}}
	return set
}

func hosted(id, typ string) Node {
	return Node{ID: id, Type: typ, Title: typ, Inputs: map[string][]Ref{"host": {{Machine: self, Node: ComputerID, Port: "host"}}}}
}

func TestValidateFieldsAndWires(t *testing.T) {
	types := testTypes()
	llm := func(node string) Ref { return Ref{Machine: self, Node: node, Port: "llm"} }
	cases := []struct {
		name string
		edit func(*Node)
		ok   bool
	}{
		{"plain", func(*Node) {}, true},
		{"fields fit", func(n *Node) {
			n.Type = "engine"
			n.Fields = map[string]any{"enabled": true, "context": 8000.0, "model": "m"}
		}, true},
		{"toggle given text", func(n *Node) { n.Type = "engine"; n.Fields = map[string]any{"enabled": "yes"} }, false},
		{"undeclared field", func(n *Node) { n.Type = "engine"; n.Fields = map[string]any{"nope": 1.0} }, false},
		{"many wires", func(n *Node) { n.Inputs["llm"] = []Ref{llm("aa"), llm("bb")} }, true},
		{"two wires on a single port", func(n *Node) { n.Inputs["one"] = []Ref{llm("aa"), llm("bb")} }, false},
		{"repeated wire", func(n *Node) { n.Inputs["llm"] = []Ref{llm("aa"), llm("aa")} }, false},
		{"bad node id", func(n *Node) { n.Inputs["llm"] = []Ref{llm("../x")} }, false},
		{"remote wire", func(n *Node) { n.Inputs["llm"] = []Ref{{Machine: "nB", Node: "aa", Port: "llm"}} }, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			n := hosted("zz", "agent")
			c.edit(&n)
			if err := Validate(n, self, types); (err == nil) != c.ok {
				t.Fatalf("err = %v, want ok = %v", err, c.ok)
			}
		})
	}
}

func TestCheckWires(t *testing.T) {
	types := testTypes()
	nodes := map[string]Node{ComputerID: {ID: ComputerID, Type: TypeComputer, Title: "c"}, "e1": hosted("e1", "engine"), "a1": hosted("a1", "agent"), "a2": hosted("a2", "agent")}
	nodes["a2"].Inputs["llm"] = []Ref{{Machine: self, Node: "a1", Port: "llm"}}
	local := func(id string) (Node, bool) { n, ok := nodes[id]; return n, ok }
	wire := func(node, port string) Node {
		n := hosted("a1", "agent")
		n.Inputs["llm"] = []Ref{{Machine: self, Node: node, Port: port}}
		return n
	}
	if err := CheckWires(wire("e1", "llm"), self, types, local); err != nil {
		t.Fatalf("valid wire rejected: %v", err)
	}
	for name, n := range map[string]Node{
		"missing source": wire("gone", "llm"),
		"wrong type":     wire("a2", "session"),
		"missing port":   wire("e1", "nope"),
		"loop":           wire("a2", "llm"),
	} {
		if err := CheckWires(n, self, types, local); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}
	remote := hosted("a1", "agent")
	remote.Inputs["llm"] = []Ref{{Machine: "nB", Node: "whatever", Port: "x"}}
	if err := CheckWires(remote, self, types, local); err != nil {
		t.Fatalf("remote wires are checked later, got %v", err)
	}
}

func TestValidateType(t *testing.T) {
	for name, typ := range testTypes() {
		if err := ValidateType(typ); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	bad := map[string]Type{
		"bad name":       {Name: "Bad Name", Title: "x"},
		"no title":       {Name: "x"},
		"repeated port":  {Name: "x", Title: "x", Outputs: []Port{{Name: "a", Type: "llm"}, {Name: "a", Type: "llm"}}},
		"renamed host":   {Name: "x", Title: "x", Inputs: []Port{{Name: "machine", Type: "host"}}},
		"wrong default":  {Name: "x", Title: "x", Fields: []Field{{Name: "a", Widget: WidgetToggle, Default: "on"}}},
		"missing widget": {Name: "x", Title: "x", Fields: []Field{{Name: "a"}}},
	}
	for name, typ := range bad {
		if err := ValidateType(typ); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}
}
