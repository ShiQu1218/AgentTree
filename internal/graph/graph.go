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

	maxTitleRunes = 80
	maxCoordinate = 1e6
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

// Validate checks a node owned by the machine self.
func Validate(n Node, self string) error {
	if err := validateTitle(n.Title); err != nil {
		return err
	}
	for _, v := range []float64{n.Position.X, n.Position.Y} {
		if math.IsNaN(v) || math.Abs(v) > maxCoordinate {
			return invalid("position is out of range")
		}
	}
	if len(n.Fields) != 0 {
		return invalid("type %q has no fields", n.Type)
	}
	switch n.Type {
	case TypeComputer:
		if len(n.Inputs) != 0 {
			return invalid("a computer has no inputs")
		}
	case TypeLoad:
		host := n.Inputs[PortHost]
		want := Ref{Machine: self, Node: ComputerID, Port: PortHost}
		if len(n.Inputs) != 1 || len(host) != 1 || host[0] != want {
			return invalid("a load node needs exactly one host wire from this computer")
		}
	default:
		return invalid("unknown type %q", n.Type)
	}
	return nil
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
