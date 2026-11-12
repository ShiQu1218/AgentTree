package main

import (
	"context"
	"testing"

	"github.com/ShiQu1218/AgentTree/internal/daemon"
	"github.com/ShiQu1218/AgentTree/internal/resolve"
)

func TestSetupLoadsBundledEngines(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	registry := resolve.NewRegistry()
	p := &providers{}
	if err := p.setup(ctx, daemon.Core{DataDir: t.TempDir(), Registry: registry, Engine: resolve.New(resolve.Options{})}); err != nil {
		t.Fatal(err)
	}
	defer p.backends.Close()
	for _, name := range []string{"lmstudio.engine", "strata.engine"} {
		typ, ok := registry.Type(name)
		if !ok {
			t.Fatalf("%s was not registered at startup: %+v", name, p.plugins())
		}
		if typ.Fields[0].Name != "enabled" || typ.Fields[0].Default != false {
			t.Fatalf("%s must stay off until enabled", name)
		}
	}
}
