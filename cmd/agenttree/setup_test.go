package main

import (
	"context"
	"errors"
	"testing"

	"github.com/ShiQu1218/AgentTree/internal/daemon"
	"github.com/ShiQu1218/AgentTree/internal/resolve"
	"github.com/ShiQu1218/AgentTree/internal/store"
)

func TestSetupLoadsBundledEngines(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	registry := resolve.NewRegistry()
	dir := t.TempDir()
	st, err := store.Open(dir, "A", "Computer", registry)
	if err != nil {
		t.Fatal(err)
	}
	p := &providers{elevated: func() bool { return false }} // an elevated test run must not touch Program Files
	if err := p.setup(ctx, daemon.Core{DataDir: dir, Self: "A", Store: st, Registry: registry, Engine: resolve.New(resolve.Options{})}); err != nil {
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

func TestPluginRootUsesAdminFolderWhenElevated(t *testing.T) {
	admin := func() (string, error) { return `C:\Program Files\AgentTree`, nil }
	if got, err := pluginRoot(`C:\Data`, false, admin); err != nil || got != `C:\Data` {
		t.Fatalf("standard daemon: %q, %v", got, err)
	}
	if got, err := pluginRoot(`C:\Data`, true, admin); err != nil || got != `C:\Program Files\AgentTree` {
		t.Fatalf("elevated daemon: %q, %v", got, err)
	}
	failing := func() (string, error) { return "", errors.New("no Program Files") }
	if _, err := pluginRoot(`C:\Data`, true, failing); err == nil {
		t.Fatal("an elevated daemon must not fall back to the user's data folder")
	}
}
