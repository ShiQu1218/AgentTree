// Package graph defines canvas nodes and the rules a node must satisfy.
package graph

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"math"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	ComputerID   = "computer"
	TypeComputer = "computer"
	TypeLoad     = "load"
	PortHost     = "host"

	maxTitleRunes   = 80
	maxFieldBytes   = 4096
	maxWiresPerPort = 32
	maxCoordinate   = 1e6
)

var ErrInvalid = errors.New("invalid node")

type Position struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

type Ref struct {
	Machine string `json:"machine"`
	Node    string `json:"node"`
	Port    string `json:"port"`
}

type Node struct {
	ID       string           `json:"id"`
	Type     string           `json:"type"`
	Title    string           `json:"title"`
	Fields   map[string]any   `json:"fields"`
	Inputs   map[string][]Ref `json:"inputs"`
	Position Position         `json:"position"`
}

// NewID returns 16 lowercase hex characters.
func NewID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err) // crypto/rand does not fail on supported systems
	}
	return hex.EncodeToString(b[:])
}

// Clone returns a deep copy with non-nil maps, so a node always encodes {} rather than null.
func (n Node) Clone() Node {
	c := n
	c.Fields = maps.Clone(n.Fields)
	if c.Fields == nil {
		c.Fields = map[string]any{}
	}
	c.Inputs = make(map[string][]Ref, len(n.Inputs))
	for port, refs := range n.Inputs {
		c.Inputs[port] = append([]Ref(nil), refs...)
	}
	return c
}

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

// ValidateBase checks what every node must satisfy, whether or not its type is installed.
func ValidateBase(n Node) error {
	if err := validateTitle(n.Title); err != nil {
		return err
	}
	for _, v := range []float64{n.Position.X, n.Position.Y} {
		if math.IsNaN(v) || math.Abs(v) > maxCoordinate {
			return invalid("position is out of range")
		}
	}
	return nil
}

// Validate checks a node owned by the machine self against its type. It does
// not look at other nodes; see CheckWires for that.
func Validate(n Node, self string, types Types) error {
	if err := ValidateBase(n); err != nil {
		return err
	}
	t, ok := types.Type(n.Type)
	if !ok {
		return invalid("unknown type %q", n.Type)
	}
	for name, value := range n.Fields {
		f, ok := t.field(name)
		if !ok {
			return invalid("type %q has no field %q", n.Type, name)
		}
		if !fieldValueFits(f, value) {
			return invalid("field %q does not fit its %s widget", name, f.Widget)
		}
	}
	for name, refs := range n.Inputs {
		port, ok := t.Input(name)
		if !ok {
			return invalid("type %q has no input %q", n.Type, name)
		}
		if len(refs) > maxWiresPerPort || (len(refs) > 1 && !port.Many) {
			return invalid("input %q accepts fewer wires", name)
		}
		seen := map[Ref]bool{}
		for _, r := range refs {
			if r.Machine == "" || len(r.Machine) > 64 || !nodeIDPattern.MatchString(r.Node) || !portNamePattern.MatchString(r.Port) || seen[r] {
				return invalid("input %q has a wire that is not valid or is repeated", name)
			}
			if r.Machine == self && r.Node == n.ID {
				return invalid("a node cannot be wired to itself")
			}
			seen[r] = true
		}
	}
	// A hosted node runs on the machine that stores it, so its host wire is fixed.
	if _, hosted := t.Input(PortHost); hosted {
		host := n.Inputs[PortHost]
		if len(host) != 1 || host[0] != (Ref{Machine: self, Node: ComputerID, Port: PortHost}) {
			return invalid("a %s node needs exactly one host wire from this computer", n.Type)
		}
	}
	return nil
}

// CheckWires checks the wires of n that start on this machine: the source must
// exist, offer a port of the same type, and not depend on n. Wires from other
// machines are checked when their offers arrive, because this machine cannot
// see those nodes while their owner is offline.
func CheckWires(n Node, self string, types Types, local func(id string) (Node, bool)) error {
	t, ok := types.Type(n.Type)
	if !ok {
		return invalid("unknown type %q", n.Type)
	}
	for name, refs := range n.Inputs {
		port, _ := t.Input(name)
		for _, r := range refs {
			if r.Machine != self {
				continue
			}
			source, ok := local(r.Node)
			if !ok {
				return invalid("input %q is wired to a node that does not exist", name)
			}
			if st, ok := types.Type(source.Type); ok {
				out, ok := st.Output(r.Port)
				if !ok || out.Type != port.Type {
					return invalid("input %q takes %s wires", name, port.Type)
				}
			}
			if dependsOn(source, n.ID, self, local, map[string]bool{}) {
				return invalid("that wire would make a loop")
			}
		}
	}
	return nil
}

func dependsOn(n Node, target, self string, local func(string) (Node, bool), seen map[string]bool) bool {
	if n.ID == target {
		return true
	}
	if seen[n.ID] {
		return false
	}
	seen[n.ID] = true
	for _, refs := range n.Inputs {
		for _, r := range refs {
			if r.Machine != self {
				continue
			}
			if up, ok := local(r.Node); ok && dependsOn(up, target, self, local, seen) {
				return true
			}
		}
	}
	return false
}

func validateTitle(title string) error {
	if strings.TrimSpace(title) == "" {
		return invalid("title is required")
	}
	if !utf8.ValidString(title) || utf8.RuneCountInString(title) > maxTitleRunes {
		return invalid("title must be at most %d characters", maxTitleRunes)
	}
	if strings.ContainsFunc(title, unicode.IsControl) {
		return invalid("title contains a control character")
	}
	return nil
}
