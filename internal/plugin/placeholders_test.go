package plugin

import (
	"reflect"
	"strings"
	"testing"

	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/resolve"
)

func TestPlaceholders(t *testing.T) {
	typ := graph.Type{Fields: []graph.Field{{Name: "model"}}, Inputs: []graph.Port{{Name: "llm"}}}
	for _, tc := range []struct {
		value string
		valid bool
	}{
		{"{field.model}", true}, {"{input.llm.apiBase}", true}, {"{field.missing}", false}, {"{input.missing.key}", false}, {"{model}", false},
	} {
		err := ValidatePlaceholders(tc.value, typ)
		if (err == nil) != tc.valid || err != nil && !strings.Contains(err.Error(), tc.value) {
			t.Fatalf("%s: %v", tc.value, err)
		}
	}
	for _, value := range []string{"model", "a; rm -rf /", `a "quoted" model`, "two words", "{field.other}", ""} {
		command, err := SplitCommand(`tool --model={field.model} "fixed argument" '{field.model}'`)
		if err != nil {
			t.Fatal(err)
		}
		got, err := ExpandCommand(command, resolve.Request{Node: graph.Node{Fields: map[string]any{"model": value}}})
		if err != nil || !reflect.DeepEqual(got, []string{"tool", "--model=" + value, "fixed argument", value}) {
			t.Fatalf("%q: %q %v", value, got, err)
		}
	}
	for _, command := range []string{`tool "unclosed`, "", "bad\x00arg"} {
		if _, err := SplitCommand(command); err == nil {
			t.Fatalf("accepted %q", command)
		}
	}
	got, err := SplitCommand(`"C:\Program Files\tool.exe" "" C:\models\one`)
	if err != nil || !reflect.DeepEqual(got, []string{`C:\Program Files\tool.exe`, "", `C:\models\one`}) {
		t.Fatalf("%q %v", got, err)
	}
	r := resolve.Request{Type: graph.Type{Fields: []graph.Field{{Name: "context", Default: 64000}, {Name: "enabled", Default: true}}}, Inputs: map[string][]resolve.Input{"llm": {{Offer: []byte(`{"nested":{"model":"two words"}}`)}}}}
	expanded, err := ExpandPlaceholders("{input.llm.nested.model}/{field.context}/{field.enabled}", r)
	if err != nil || expanded != "two words/64000/true" {
		t.Fatalf("input/default: %q %v", expanded, err)
	}
	for _, value := range []string{"{input.llm.missing}", "{input.llm.nested}", "{input.unwired.model}"} {
		if _, err := ExpandPlaceholders(value, r); err == nil {
			t.Fatalf("expanded %s", value)
		}
	}
}

func TestExpandCommandUnquotesAPastedProgramPath(t *testing.T) {
	command := []string{"{field.cli}", "server", "start"}
	pasted := `"C:\Program Files\LM Studio\lms.exe"`
	got, err := ExpandCommand(command, resolve.Request{Node: graph.Node{Fields: map[string]any{"cli": pasted}}, Type: graph.Type{Fields: []graph.Field{{Name: "cli"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if got[0] != `C:\Program Files\LM Studio\lms.exe` || got[1] != "server" {
		t.Fatalf("got %q", got)
	}
}
