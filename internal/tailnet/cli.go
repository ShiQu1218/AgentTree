package tailnet

import (
	"context"
	"fmt"
	"net/netip"
	"os/exec"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/proc"
)

const cliTimeout = 5 * time.Second

type cli struct{ bin string }

// NewCLI returns a Source backed by the tailscale command line tool.
func NewCLI() Source { return &cli{bin: "tailscale"} }

func (c *cli) run(ctx context.Context, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, cliTimeout)
	defer cancel()
	bin, err := proc.LookPath(c.bin)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	proc.HideWindow(cmd)
	return cmd.Output()
}

func (c *cli) Status(ctx context.Context) (Status, error) {
	raw, err := c.run(ctx, "status", "--json")
	if err != nil {
		return Status{}, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	return parseStatus(raw)
}

func (c *cli) WhoIs(ctx context.Context, ip string) (int64, error) {
	// The address comes from a socket, but validate it before it reaches a command line.
	if _, err := netip.ParseAddr(ip); err != nil {
		return 0, fmt.Errorf("whois: invalid address %q", ip)
	}
	raw, err := c.run(ctx, "whois", "--json", ip)
	if err != nil {
		return 0, fmt.Errorf("whois %s: %w", ip, err)
	}
	return parseWhoIs(raw)
}
