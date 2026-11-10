package main

import (
	"context"

	"github.com/ShiQu1218/AgentTree/internal/daemon"
)

// setup registers every node type provider with the daemon core. Each
// provider (plugin host, terminal sessions, access, screen) adds one call
// here. A provider that fails stops the daemon from starting, so a provider
// should log and carry on when only one of its node types is broken.
func setup(ctx context.Context, c daemon.Core) error {
	_, _ = ctx, c
	return nil
}
