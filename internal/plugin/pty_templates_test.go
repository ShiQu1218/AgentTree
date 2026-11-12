package plugin

import (
	"encoding/json"
	"testing"

	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/resolve"
)

func TestPTYOptionalTemplates(t *testing.T) {
	typ := graph.Type{Fields: []graph.Field{{Name: "model"}}, Inputs: []graph.Port{{Name: "llm"}}}
	for _, tc := range []struct {
		template string
		valid    bool
	}{
		{"{field.model}", true}, {"{input.llm.apiBase}", true}, {"{field.missing}", false}, {"{input.unknown.key}", false}, {"{other}", false},
	} {
		if err := ValidatePlaceholders(tc.template, typ); (err == nil) != tc.valid {
			t.Errorf("%s: %v", tc.template, err)
		}
	}
	r := resolve.Request{Node: graph.Node{Fields: map[string]any{"model": "a ; rm 'quoted' model"}}}
	got, missing, err := ExpandOptionalPlaceholders("prefix={field.model}", r)
	if err != nil || missing || got != "prefix=a ; rm 'quoted' model" {
		t.Fatal(got, missing)
	}
	if _, missing, err = ExpandOptionalPlaceholders("prefix={input.llm.model}", r); err != nil || !missing {
		t.Fatal("missing placeholder not reported")
	}

}

func TestJSONTemplateEscaping(t *testing.T) {
	typ := graph.Type{Fields: []graph.Field{{Name: "model"}}}
	template := `{"models":{"{field.model}":{"name":"{field.model}"}},"values":["{field.model}",42]}`
	if err := ValidatePlaceholders(template, typ); err != nil {
		t.Fatal(err)
	}
	model := `qwen\"},"malicious":true,"x":"`
	result, missing, err := ExpandOptionalPlaceholders(template, resolve.Request{Node: graph.Node{Fields: map[string]any{"model": model}}})
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Models map[string]struct{ Name string }
		Values []any
	}
	if err := json.Unmarshal([]byte(result), &parsed); err != nil || missing || len(parsed.Models) != 1 || parsed.Models[model].Name != model || parsed.Values[0] != model {
		t.Fatal(result, missing, err)
	}
	if err := ValidatePlaceholders(`{"nested":{"key":"{field.typo}"}}`, typ); err == nil {
		t.Fatal("unknown JSON placeholder accepted")
	}
}

func TestOptionalPlaceholdersPreserveStrictProcessExpansion(t *testing.T) {
	r := resolve.Request{Type: graph.Type{Fields: []graph.Field{{Name: "default", Default: "fallback"}}}, Node: graph.Node{Fields: map[string]any{"empty": "", "nul": "bad\x00value", "injection": "{field.other}; rm -rf /"}}, Inputs: map[string][]resolve.Input{"llm": {{Offer: []byte(`{"nested":{"key":"value"},"null":null}`)}}}}
	for _, tc := range []struct {
		template, want string
		empty, invalid bool
	}{
		{"{field.default}", "fallback", false, false},
		{"prefix={field.empty}", "prefix=", true, false},
		{"{input.llm.missing}", "", true, false},
		{"{input.llm.null}", "", true, false},
		{"{input.llm.nested.key}", "value", false, false},
		{"{input.llm.nested}", "", false, true},
		{"{field.nul}", "", false, true},
		{"{field.injection}", "{field.other}; rm -rf /", false, false},
	} {
		got, empty, err := ExpandOptionalPlaceholders(tc.template, r)
		if (err != nil) != tc.invalid {
			t.Fatalf("%s: %v", tc.template, err)
		}
		if !tc.invalid && (got != tc.want || empty != tc.empty) {
			t.Fatalf("%s: %q %v", tc.template, got, empty)
		}
	}
	if _, err := ExpandPlaceholders("{input.llm.missing}", r); err == nil {
		t.Fatal("process expansion silently accepted a missing value")
	}
	if value, err := ExpandPlaceholders("prefix={field.empty}", r); err != nil || value != "prefix=" {
		t.Fatal(value, err)
	}
}
