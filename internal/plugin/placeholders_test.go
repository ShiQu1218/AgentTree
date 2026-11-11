package plugin

import (
	"encoding/json"
	"testing"

	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/resolve"
)

func TestTemplates(t *testing.T) {
	typ := graph.Type{Fields: []graph.Field{{Name: "model"}}, Inputs: []graph.Port{{Name: "llm"}}}
	for _, tc := range []struct {
		template string
		valid    bool
	}{
		{"{field.model}", true}, {"{input.llm.apiBase}", true}, {"{field.missing}", false}, {"{input.unknown.key}", false}, {"{other}", false},
	} {
		if err := ValidateTemplate(tc.template, typ); (err == nil) != tc.valid {
			t.Errorf("%s: %v", tc.template, err)
		}
	}
	r := resolve.Request{Node: graph.Node{Fields: map[string]any{"model": "a ; rm 'quoted' model"}}}
	got, missing := ExpandTemplate("prefix={field.model}", r)
	if missing || got != "prefix=a ; rm 'quoted' model" {
		t.Fatal(got, missing)
	}
	if _, missing = ExpandTemplate("prefix={input.llm.model}", r); !missing {
		t.Fatal("missing placeholder not reported")
	}

}

func TestJSONTemplateEscaping(t *testing.T) {
	typ := graph.Type{Fields: []graph.Field{{Name: "model"}}}
	template := `{"models":{"{field.model}":{"name":"{field.model}"}},"values":["{field.model}",42]}`
	if err := ValidateTemplate(template, typ); err != nil {
		t.Fatal(err)
	}
	model := `qwen\"},"malicious":true,"x":"`
	result, missing := ExpandTemplate(template, resolve.Request{Node: graph.Node{Fields: map[string]any{"model": model}}})
	var parsed struct {
		Models map[string]struct{ Name string }
		Values []any
	}
	if err := json.Unmarshal([]byte(result), &parsed); err != nil || missing || len(parsed.Models) != 1 || parsed.Models[model].Name != model || parsed.Values[0] != model {
		t.Fatal(result, missing, err)
	}
	if err := ValidateTemplate(`{"nested":{"key":"{field.typo}"}}`, typ); err == nil {
		t.Fatal("unknown JSON placeholder accepted")
	}
}
