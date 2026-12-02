package main

import (
	"context"
	"fmt"
	"log"

	"github.com/ShiQu1218/AgentTree/internal/access"
	"github.com/ShiQu1218/AgentTree/internal/daemon"
	"github.com/ShiQu1218/AgentTree/internal/plugin"
	"github.com/ShiQu1218/AgentTree/internal/proc"
	"github.com/ShiQu1218/AgentTree/plugins"
)

type providers struct {
	// elevated reports whether the daemon runs with administrator rights; nil: proc.Elevated.
	elevated func() bool
	ready    func(string)
	host     *plugin.Host
	backends *plugin.Backends
}

// setup registers every node type provider with the daemon core. Each
// provider (plugin host, terminal sessions, access, screen) adds one call
// here. A provider that fails stops the daemon from starting, so a provider
// should log and carry on when only one of its node types is broken.
func (p *providers) setup(ctx context.Context, c daemon.Core) error {
	elevated := proc.Elevated
	if p.elevated != nil {
		elevated = p.elevated
	}
	root, err := pluginRoot(c.DataDir, elevated(), proc.AdminDir)
	if err != nil {
		return fmt.Errorf("find the plugins folder: %w", err)
	}
	if err := plugins.Install(root); err != nil {
		log.Printf("plugin: %v", err)
	}
	p.backends = plugin.NewBackends(ctx, c.Engine)
	p.backends.Sessions = c.Sessions
	processes := plugin.NewProcesses(ctx, c.Engine, p.backends.Logs)
	processes.Release = c.ReleaseEngine
	pty := plugin.NewPTYs(c.Sessions, c.Engine, c.Self)
	pty.DataDir = root // its MCP configs name commands that agent CLIs run, elevated in elevated mode
	pty.Access = access.NewConsumer(c.DataDir, c.Self, c.Store)
	p.ready = func(origin string) {
		pty.Access.SetOrigin(origin)
		for _, node := range c.Store.List() {
			c.Engine.Refresh(node.ID)
		}
	}
	go pty.Access.Run(ctx)
	p.host = plugin.NewHost(c.Registry, root, map[string]plugin.Kind{"backend": p.backends, "process": processes, "pty": pty})
	for _, err := range p.host.LoadAll() {
		log.Printf("plugin: %v", err)
	}
	return nil
}

// pluginRoot is the folder whose "plugins" folder holds the plugins. A daemon with administrator
// rights uses the administrator-only folder: any program running as the user could change or
// replace the plugins in the user's data folder, and the daemon would run that code elevated.
func pluginRoot(dataDir string, elevated bool, adminDir func() (string, error)) (string, error) {
	if elevated {
		return adminDir()
	}
	return dataDir, nil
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
