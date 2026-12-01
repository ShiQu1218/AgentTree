package mesh

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/server"
)

const cacheFile = "peers.json"

type cachedPeer struct {
	Machine server.Machine `json:"machine"`
	Nodes   []peerNode     `json:"nodes"`
	// Types lets an offline peer's nodes be drawn with their ports.
	Types json.RawMessage `json:"types,omitempty"`
}

type cacheDocument struct {
	Peers []cachedPeer `json:"peers"`
}

// loadCache restores the last known nodes of each peer, all marked offline.
// A missing or unreadable cache is not an error: it only holds copies.
func (m *Mesh) loadCache() {
	raw, err := os.ReadFile(filepath.Join(m.cfg.CacheDir, cacheFile))
	if err != nil {
		return
	}
	var doc cacheDocument
	if err := json.Unmarshal(raw, &doc); err != nil {
		m.cfg.Log("mesh: ignoring unreadable %s: %v", cacheFile, err)
		return
	}
	for _, c := range doc.Peers {
		if c.Machine.ID == "" {
			continue
		}
		p := &peer{machine: c.Machine, nodes: make(map[string]peerNode, len(c.Nodes)), types: c.Types, hasSnapshot: true}
		p.machine.State = server.StateOffline
		p.machine.Self = false
		for _, n := range c.Nodes {
			p.nodes[n.ID] = n.Clone()
		}
		m.peers[c.Machine.ID] = p
	}
}

// saveCache writes the cache. The caller holds m.mu.
func (m *Mesh) saveCache() {
	m.dirty = false
	m.lastSaved = time.Now()
	doc := cacheDocument{Peers: []cachedPeer{}}
	now := time.Now().UTC().Format(time.RFC3339)
	for _, p := range m.peers {
		if p.hasSnapshot {
			machine := p.machine
			if machine.State != server.StateOffline {
				// Loaded as offline after a restart; it was last seen no earlier than now.
				machine.LastSeen = now
			}
			doc.Peers = append(doc.Peers, cachedPeer{Machine: machine, Nodes: sortedNodes(p.nodes), Types: p.types})
		}
	}
	sort.Slice(doc.Peers, func(i, j int) bool { return doc.Peers[i].Machine.ID < doc.Peers[j].Machine.ID })
	raw, err := json.Marshal(doc)
	if err != nil {
		m.cfg.Log("mesh: encode %s: %v", cacheFile, err)
		return
	}
	path := filepath.Join(m.cfg.CacheDir, cacheFile)
	if err := os.WriteFile(path+".tmp", raw, 0o600); err != nil {
		m.cfg.Log("mesh: write %s: %v", cacheFile, err)
		return
	}
	if err := os.Rename(path+".tmp", path); err != nil {
		m.cfg.Log("mesh: replace %s: %v", cacheFile, err)
	}
}
