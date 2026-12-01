// Package tailnet reads this machine's Tailscale identity and peers.
package tailnet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"sort"
	"strings"
)

// ErrUnavailable means Tailscale is missing, stopped or signed out.
var ErrUnavailable = errors.New("tailscale unavailable")

type Machine struct {
	ID, Name, DNSName, OS, IP string
	UserID                    int64
	Online                    bool
}

type Status struct {
	Self  Machine
	Peers []Machine // sorted by ID
}

type Source interface {
	Status(ctx context.Context) (Status, error)
	WhoIs(ctx context.Context, ip string) (userID int64, err error)
}

type rawMachine struct {
	ID           string
	UserID       int64
	HostName     string
	DNSName      string
	OS           string
	TailscaleIPs []string
	Online       bool
}

func (r rawMachine) machine() Machine {
	m := Machine{ID: r.ID, Name: r.HostName, DNSName: strings.TrimSuffix(r.DNSName, "."), OS: r.OS, UserID: r.UserID, Online: r.Online}
	for _, ip := range r.TailscaleIPs {
		if addr, err := netip.ParseAddr(ip); err == nil && addr.Is4() {
			m.IP = ip
			break
		}
	}
	return m
}

func parseStatus(raw []byte) (Status, error) {
	var doc struct {
		BackendState string
		Self         *rawMachine
		Peer         map[string]rawMachine
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return Status{}, fmt.Errorf("%w: parse status: %v", ErrUnavailable, err)
	}
	if doc.BackendState != "Running" || doc.Self == nil || doc.Self.ID == "" {
		return Status{}, fmt.Errorf("%w: %w", ErrUnavailable, backendState(doc.BackendState))
	}
	st := Status{Self: doc.Self.machine()}
	if st.Self.IP == "" {
		return Status{}, fmt.Errorf("%w: no IPv4 address", ErrUnavailable)
	}
	for _, p := range doc.Peer {
		if p.ID != "" {
			st.Peers = append(st.Peers, p.machine())
		}
	}
	sort.Slice(st.Peers, func(i, j int) bool { return st.Peers[i].ID < st.Peers[j].ID })
	return st, nil
}

func parseWhoIs(raw []byte) (int64, error) {
	var doc struct {
		UserProfile *struct{ ID int64 }
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return 0, fmt.Errorf("parse whois: %w", err)
	}
	if doc.UserProfile == nil || doc.UserProfile.ID == 0 {
		return 0, errors.New("whois: no user profile")
	}
	return doc.UserProfile.ID, nil
}
