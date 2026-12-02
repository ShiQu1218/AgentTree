package graph

import (
	"regexp"
	"sort"
)

const (
	WidgetText   = "text"
	WidgetNumber = "number"
	WidgetToggle = "toggle"
	WidgetSelect = "select"
	WidgetPath   = "path"
)

// Port is one input or output of a node type. A wire joins ports of equal Type.
type Port struct {
	Name string `json:"name"`
	Type string `json:"type"`
	Many bool   `json:"many,omitempty"` // inputs only: accepts more than one wire
}

// Field is one stored setting of a node, edited with Widget on the canvas.
type Field struct {
	Name    string `json:"name"`
	Widget  string `json:"widget"`
	Label   string `json:"label,omitempty"`
	Default any    `json:"default,omitempty"`
	// Options is a list of strings, or {"call": "<name>"} to ask the node's runtime.
	Options any  `json:"options,omitempty"`
	Secret  bool `json:"secret,omitempty"`
	// Help tells the person how to fill the field when the default does not work.
	Help string `json:"help,omitempty"`
	// Local marks a field that names a program to run. Like installing a plugin, only
	// this computer's canvas, or a peer allowed to install plugins, may set it.
	Local bool `json:"local,omitempty"`
	// LoopbackOnly marks a field that controls network exposure. Only this computer's own
	// canvas may set it; no remote trust setting lifts that.
	LoopbackOnly bool `json:"loopbackOnly,omitempty"`
}

// Type describes a kind of node. Built-in types and plugin types use the same shape.
type Type struct {
	Name    string  `json:"name"`
	Title   string  `json:"title"`
	Plugin  string  `json:"plugin,omitempty"` // empty for built-in types
	Inputs  []Port  `json:"inputs"`
	Outputs []Port  `json:"outputs"`
	Fields  []Field `json:"fields"`
	// Face names a canvas component that draws the node body instead of the field form.
	Face string `json:"face,omitempty"`
}

// Types looks up the node types installed on this machine.
type Types interface {
	Type(name string) (Type, bool)
}

// TypeSet is a fixed set of types.
type TypeSet map[string]Type

// Type looks up one type by name. Only tests call it (a test seam).
func (s TypeSet) Type(name string) (Type, bool) {
	t, ok := s[name]
	return t, ok
}

var (
	typeNamePattern = regexp.MustCompile(`^[a-z][a-z0-9]*([.-][a-z0-9]+)*$`)
	portNamePattern = regexp.MustCompile(`^[a-z][a-zA-Z0-9]{0,31}$`)
	nodeIDPattern   = regexp.MustCompile(`^[a-z0-9]{1,64}$`)
)

// Builtins returns the types that need no plugin.
func Builtins() TypeSet {
	return TypeSet{
		TypeComputer:  {Name: TypeComputer, Title: "Computer", Face: TypeComputer, Outputs: []Port{{Name: PortHost, Type: PortHost}, {Name: "access", Type: "access"}, {Name: "screen", Type: "screen"}}},
		TypeLoad:      {Name: TypeLoad, Title: "Load", Face: TypeLoad, Inputs: []Port{{Name: PortHost, Type: PortHost}}},
		"screen-view": {Name: "screen-view", Title: "Screen view", Face: "screen", Inputs: []Port{{Name: "screen", Type: "screen"}}, Fields: []Field{{Name: "enabled", Widget: WidgetToggle, Label: "Enabled", Default: true}}},
		"workspace":   {Name: "workspace", Title: "Workspace", Inputs: []Port{{Name: "host", Type: "host"}}, Outputs: []Port{{Name: "workspace", Type: "workspace"}}, Fields: []Field{{Name: "path", Widget: WidgetPath, Label: "Folder"}}},
		"terminal":    {Name: "terminal", Title: "Terminal", Face: "terminal", Inputs: []Port{{Name: "session", Type: "session"}}},
		"llm-api": {Name: "llm-api", Title: "LLM API", Face: "llm-api", Inputs: []Port{{Name: PortHost, Type: PortHost}, {Name: "llm", Type: "llm", Many: true}}, Fields: []Field{
			{Name: "enabled", Widget: WidgetToggle, Label: "Enabled", Default: false, LoopbackOnly: true},
			{Name: "access", Widget: WidgetSelect, Label: "Access", Default: "tailnet", Options: []string{"tailnet", "lan", "cloudflare", "local"}, LoopbackOnly: true},
			{Name: "port", Widget: WidgetNumber, Label: "Port", Default: 7720, LoopbackOnly: true},
			{Name: "publicUrl", Widget: WidgetText, Label: "Public URL", Default: "", LoopbackOnly: true},
			{Name: "allowCors", Widget: WidgetToggle, Label: "Allow CORS", Default: false, LoopbackOnly: true},
			{Name: "defaultModel", Widget: WidgetText, Label: "Default model", Default: ""},
		}},
		"status": {Name: "status", Title: "Status view", Face: "status", Inputs: []Port{{Name: "status", Type: "status"}}},
	}
}

func (t Type) Input(name string) (Port, bool)  { return findPort(t.Inputs, name) }
func (t Type) Output(name string) (Port, bool) { return findPort(t.Outputs, name) }

func findPort(ports []Port, name string) (Port, bool) {
	for _, p := range ports {
		if p.Name == name {
			return p, true
		}
	}
	return Port{}, false
}

func (t Type) field(name string) (Field, bool) {
	for _, f := range t.Fields {
		if f.Name == name {
			return f, true
		}
	}
	return Field{}, false
}

// ValidateType checks a type definition before it is registered.
func ValidateType(t Type) error {
	if !typeNamePattern.MatchString(t.Name) || len(t.Name) > 64 {
		return invalid("type name %q is not valid", t.Name)
	}
	if err := validateTitle(t.Title); err != nil {
		return err
	}
	for _, ports := range [][]Port{t.Inputs, t.Outputs} {
		seen := map[string]bool{}
		for _, p := range ports {
			if !portNamePattern.MatchString(p.Name) || !portNamePattern.MatchString(p.Type) || seen[p.Name] {
				return invalid("type %q: port %q is not valid or is declared twice", t.Name, p.Name)
			}
			seen[p.Name] = true
		}
	}
	hosts := 0
	for _, p := range t.Inputs {
		if p.Type == PortHost {
			hosts++
			if p.Name != PortHost || p.Many {
				return invalid("type %q: the host input must be a single port named %q", t.Name, PortHost)
			}
		}
	}
	if hosts > 1 {
		return invalid("type %q: more than one host input", t.Name)
	}
	seen := map[string]bool{}
	for _, f := range t.Fields {
		if !portNamePattern.MatchString(f.Name) || f.Widget == "" || seen[f.Name] {
			return invalid("type %q: field %q is not valid or is declared twice", t.Name, f.Name)
		}
		seen[f.Name] = true
		if f.Default != nil && !fieldValueFits(f, f.Default) {
			return invalid("type %q: the default of field %q does not fit its widget", t.Name, f.Name)
		}
	}
	return nil
}

func fieldValueFits(f Field, v any) bool {
	switch f.Widget {
	case WidgetToggle:
		_, ok := v.(bool)
		return ok
	case WidgetNumber:
		switch v.(type) {
		case float64, int:
			return true
		}
		return false
	default:
		s, ok := v.(string)
		return ok && len(s) <= maxFieldBytes
	}
}

// SortedTypes returns the set ordered by name.
func SortedTypes(set TypeSet) []Type {
	out := make([]Type, 0, len(set))
	for _, t := range set {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
