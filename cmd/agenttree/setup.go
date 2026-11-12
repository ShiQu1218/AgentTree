package main

import (
	"context"
	"log"

	"github.com/ShiQu1218/AgentTree/internal/access"
	"github.com/ShiQu1218/AgentTree/internal/daemon"
	"github.com/ShiQu1218/AgentTree/internal/plugin"
	"github.com/ShiQu1218/AgentTree/plugins"
)

type providers struct {
	ready    func(string)
	host     *plugin.Host
	backends *plugin.Backends
}

// setup registers every node type provider with the daemon core. Each
// provider (plugin host, terminal sessions, access, screen) adds one call
// here. A provider that fails stops the daemon from starting, so a provider
// should log and carry on when only one of its node types is broken.
func (p *providers) setup(ctx context.Context, c daemon.Core) error {
	if err := plugins.Install(c.DataDir); err != nil {
		log.Printf("plugin: %v", err)
	}
	p.backends = plugin.NewBackends(ctx, c.Engine)
	p.backends.Sessions = c.Sessions
	if err := plugins.Install(c.DataDir); err != nil {
		log.Printf("shipped plugins: %v", err)
	}
	processes := plugin.NewProcesses(ctx, c.Engine, p.backends.Logs)
	pty := plugin.NewPTYs(c.Sessions, c.Engine, c.Self)
	pty.DataDir = c.DataDir
	pty.Access = access.NewConsumer(c.DataDir, c.Self, c.Store)
	p.ready = func(origin string) {
		pty.Access.SetOrigin(origin)
		for _, node := range c.Store.List() {
			c.Engine.Refresh(node.ID)
		}
	}
	go pty.Access.Run(ctx)
	p.host = plugin.NewHost(c.Registry, c.DataDir, map[string]plugin.Kind{"backend": p.backends, "process": processes, "pty": pty})
	for _, err := range p.host.LoadAll() {
		log.Printf("plugin: %v", err)
	}
	return nil
}

func (p *providers) plugins() []plugin.Info { return p.host.Plugins() }

func (p *providers) nodeLog(id string) []string { return p.backends.Logs.Lines(id) }

func (p *providers) installPlugin(ctx context.Context, url, commit string, replace bool) (plugin.Info, error) {
	if replace {
		return p.host.Update(ctx, url, commit)
	}
	return p.host.Install(ctx, url, commit)
}

func (p *providers) uninstallPlugin(name string) error { return p.host.Uninstall(name) }
