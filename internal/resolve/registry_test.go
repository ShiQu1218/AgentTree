package resolve

import (
	"context"
	"testing"

	"github.com/ShiQu1218/AgentTree/internal/graph"
)

func TestRegisterAllRegistersNoneWhenOneIsRefused(t *testing.T) {
	reg := NewRegistry()
	rt := RuntimeFunc(func(context.Context, Request) (Result, error) { return Result{}, nil })
	must(t, reg.Register(graph.Type{Name: "taken", Title: "Taken", Plugin: "other"}, rt))
	err := reg.RegisterAll(
		[]graph.Type{{Name: "fresh", Title: "Fresh", Plugin: "mine"}, {Name: "taken", Title: "Taken", Plugin: "mine"}},
		[]Runtime{rt, rt},
	)
	if err == nil {
		t.Fatal("a type of another plugin was replaced")
	}
	if _, ok := reg.Type("fresh"); ok {
		t.Fatal("a refused batch left an earlier type registered")
	}
	if typ, _ := reg.Type("taken"); typ.Plugin != "other" {
		t.Fatalf("taken now belongs to %q", typ.Plugin)
	}
}
