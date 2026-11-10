package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/ShiQu1218/AgentTree/internal/tailnet"
)

const settingsFile = "settings.json"

// identity is who this machine is on the tailnet, as last reported by Tailscale.
type identity struct {
	Machine string `json:"machine"`
	User    int64  `json:"user"`
	Name    string `json:"name"`
	DNSName string `json:"dnsName"`
}

func identityOf(m tailnet.Machine) identity {
	return identity{Machine: m.ID, User: m.UserID, Name: m.Name, DNSName: m.DNSName}
}

func loadIdentity(dir string) (identity, bool) {
	raw, err := os.ReadFile(filepath.Join(dir, settingsFile))
	if err != nil {
		return identity{}, false
	}
	var id identity
	if json.Unmarshal(raw, &id) != nil || id.Machine == "" || id.User == 0 {
		return identity{}, false
	}
	return id, true
}

func saveIdentity(dir string, id identity) error {
	raw, err := json.MarshalIndent(id, "", "  ")
	if err != nil {
		return fmt.Errorf("encode %s: %w", settingsFile, err)
	}
	path := filepath.Join(dir, settingsFile)
	if err := os.WriteFile(path+".tmp", raw, 0o600); err != nil {
		return fmt.Errorf("write %s: %w", settingsFile, err)
	}
	if err := os.Rename(path+".tmp", path); err != nil {
		return fmt.Errorf("replace %s: %w", settingsFile, err)
	}
	return nil
}

// latest is a tailnet.Source that answers Status from the daemon's own poll,
// so the tailscale command runs once per interval no matter who asks.
type latest struct {
	source tailnet.Source

	mu     sync.Mutex
	status tailnet.Status
	err    error
}

func newLatest(source tailnet.Source) *latest {
	return &latest{source: source, err: errors.Join(tailnet.ErrUnavailable, errors.New("not polled yet"))}
}

// refresh asks Tailscale and remembers the answer.
func (l *latest) refresh(ctx context.Context) (tailnet.Status, error) {
	st, err := l.source.Status(ctx)
	l.mu.Lock()
	l.status, l.err = st, err
	l.mu.Unlock()
	return st, err
}

func (l *latest) Status(context.Context) (tailnet.Status, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.status, l.err
}

func (l *latest) WhoIs(ctx context.Context, ip string) (int64, error) {
	return l.source.WhoIs(ctx, ip)
}
