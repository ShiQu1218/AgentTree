package daemon

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/ShiQu1218/AgentTree/internal/settings"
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
	// User is 0 for a generated identity; Tailscale access then refuses everyone.
	if json.Unmarshal(raw, &id) != nil || id.Machine == "" {
		return identity{}, false
	}
	return id, true
}

// newIdentity makes up the identity of a computer that Tailscale does not name.
func newIdentity(dnsName string) (identity, error) {
	raw := make([]byte, 8)
	if _, err := rand.Read(raw); err != nil {
		return identity{}, fmt.Errorf("generate a machine ID: %w", err)
	}
	name, err := os.Hostname()
	if err != nil || name == "" {
		name = dnsName
	}
	return identity{Machine: "cf" + hex.EncodeToString(raw), Name: name, DNSName: dnsName}, nil
}

// noTailscale is the Source of a computer that uses Cloudflare only: a tailnet
// with nobody on it.
type noTailscale struct{}

func (noTailscale) Status(context.Context) (tailnet.Status, error) { return tailnet.Status{}, nil }
func (noTailscale) WhoIs(context.Context, string) (int64, error) {
	return 0, tailnet.ErrUnavailable
}

func saveIdentity(dir string, id identity) error {
	raw, err := json.MarshalIndent(id, "", "  ")
	if err != nil {
		return fmt.Errorf("encode %s: %w", settingsFile, err)
	}
	var values map[string]json.RawMessage
	if err := json.Unmarshal(raw, &values); err != nil {
		return err
	}
	return settings.Update(dir, values)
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
