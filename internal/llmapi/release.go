package llmapi

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/resolve"
)

// releaseTimeout bounds an unload a canvas change waits on, so a slow or stopped LM Studio
// never holds up turning an engine off or deleting it.
const releaseTimeout = 10 * time.Second

// ReleaseEngine unloads the model this computer's llm-api nodes loaded on the LM Studio of
// engine node nodeID, before that engine stops (turned off or deleted). A model loaded by
// anyone else stays loaded. Failures are logged only: the engine stops either way.
func (m *Manager) ReleaseEngine(nodeID string) {
	m.mu.Lock()
	engine := m.self + "/" + nodeID
	root := m.roots[engine]
	if root == nil {
		root = m.wireRootLocked(engine)
	}
	m.mu.Unlock()
	if root == nil || m.loaded.get(engine) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(m.base, releaseTimeout)
	defer cancel()
	if err := m.unloadOwn(ctx, engine, root, ""); err != nil {
		slog.Warn("llm-api could not unload the model it loaded", "engine", engine, "err", err)
	}
}

// wireRootLocked is the apiRoot of any wire from engine; nil when none names one. The
// caller holds m.mu.
func (m *Manager) wireRootLocked(engine string) *url.URL {
	for _, inst := range m.instances {
		for ref, wb := range inst.wires {
			if wb.apiRoot != "" && ref.Machine+"/"+ref.Node == engine {
				if u := validAPIBase(wb.apiRoot, ref.Machine != m.self, m.tunnelPort); u != nil {
					return u
				}
			}
		}
	}
	return nil
}

// unloadOwn unloads the instance AgentTree loaded on engine and forgets it. With only set,
// it does so only while that instance is of model only. A model no longer loaded is just
// forgotten.
func (m *Manager) unloadOwn(ctx context.Context, engine string, root *url.URL, only string) error {
	unlock, err := m.engineLock(ctx, engine)
	if err != nil {
		return err
	}
	defer unlock()
	own := m.loaded.get(engine)
	if own == "" {
		return nil
	}
	c, err := fetchCatalog(ctx, root)
	if err != nil {
		return fmt.Errorf("list models: %w", err)
	}
	if !c.rest {
		return nil // no REST API to unload with; AgentTree never loads there either
	}
	if !c.hasInstance(own) {
		return m.loaded.Delete(engine) // unloaded already, by hand or by LM Studio
	}
	if mo, _ := c.find(own); only != "" && mo.id != only {
		return nil
	}
	slog.Info("llm-api unloading the model it loaded", "engine", engine, "model", own)
	if err := postJSON(ctx, root, "/api/v1/models/unload", map[string]string{"instance_id": own}, nil); err != nil {
		return fmt.Errorf("unload %s: %w", own, err)
	}
	m.mu.Lock()
	for _, inst := range m.instances {
		for ref, wb := range inst.wires {
			if ref.Machine+"/"+ref.Node == engine {
				wb.catalogAt = time.Time{} // the next request lists it as unloaded
			}
		}
	}
	m.mu.Unlock()
	return m.loaded.Delete(engine)
}

// unloadSwitchedLocked unloads, in the background, the model AgentTree loaded on an engine whose
// wire now publishes another model, so a model switch on the canvas frees the old one
// right away instead of at the next request. The caller holds m.mu.
func (m *Manager) unloadSwitchedLocked(inst *instance, inputs []resolve.Input) {
	for _, in := range inputs {
		wb := inst.wires[in.Ref]
		if wb == nil || !wb.online || wb.apiRoot == "" || wb.upstreamModel == "" {
			continue
		}
		o := parseOffer(in.Offer, in.Ref.Machine != m.self, m.tunnelPort)
		if !o.ok || o.model == wb.upstreamModel {
			continue
		}
		root := validAPIBase(wb.apiRoot, in.Ref.Machine != m.self, m.tunnelPort)
		engine, old := in.Ref.Machine+"/"+in.Ref.Node, wb.upstreamModel
		if root == nil || m.loaded.get(engine) == "" {
			continue
		}
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			ctx, cancel := context.WithTimeout(m.base, releaseTimeout)
			defer cancel()
			if err := m.unloadOwn(ctx, engine, root, old); err != nil {
				slog.Warn("llm-api could not unload the model it loaded before a switch", "engine", engine, "model", old, "err", err)
			}
		}()
	}
}
