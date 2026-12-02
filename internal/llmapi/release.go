package llmapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/resolve"
)

// releaseTimeout bounds an unload a canvas change waits on, so a slow or stopped LM Studio
// never holds up turning an engine off or deleting it.
const releaseTimeout = 10 * time.Second

// loadRecord is where AgentTree loaded the instance it keeps for an engine, persisted so a
// restarted daemon can still free it after the engine's wire went offline: Root is the
// wire's apiRoot, Model the engine's own model it was loaded for ("" for any other model).
type loadRecord struct {
	Root  string `json:"root"`
	Model string `json:"model,omitempty"`
}

func (m *Manager) loadRecord(engine string) loadRecord {
	var at loadRecord
	if raw := m.loadedAt.get(engine); raw != "" {
		_ = json.Unmarshal([]byte(raw), &at) // unreadable: treated as unknown
	}
	return at
}

func (m *Manager) setLoadRecord(engine string, at loadRecord) error {
	raw, err := json.Marshal(at)
	if err != nil {
		return err
	}
	return m.loadedAt.set(engine, string(raw))
}

// forget drops what AgentTree recorded loading on engine.
func (m *Manager) forget(engine string) error {
	return errors.Join(m.loaded.Delete(engine), m.loadedAt.Delete(engine))
}

// ReleaseEngine unloads the model this computer's llm-api nodes loaded on the LM Studio of
// engine node nodeID, before that engine stops (turned off or deleted). A model loaded by
// anyone else stays loaded. Failures are logged only: the engine stops either way.
func (m *Manager) ReleaseEngine(nodeID string) {
	m.mu.Lock()
	engine := m.self + "/" + nodeID
	m.mu.Unlock()
	if m.loaded.get(engine) == "" {
		return
	}
	root := validAPIBase(m.loadRecord(engine).Root, false, 0)
	if root == nil { // recorded before roots were kept: try the live wire
		m.mu.Lock()
		root = m.wireRootLocked(engine)
		m.mu.Unlock()
	}
	if root == nil {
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
		return m.forget(engine) // unloaded already, by hand or by LM Studio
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
	return m.forget(engine)
}

// unloadSwitchedLocked unloads, in the background, the model AgentTree loaded as an
// engine's own model once that engine publishes another one, so a model switch on the
// canvas frees the old one right away instead of at the next request. It goes by the
// persisted record, not the wire, because a switch first takes the engine offline.
// The caller holds m.mu.
func (m *Manager) unloadSwitchedLocked(inputs []resolve.Input) {
	for _, in := range inputs {
		engine, remote := in.Ref.Machine+"/"+in.Ref.Node, in.Ref.Machine != m.self
		at := m.loadRecord(engine)
		if at.Model == "" {
			continue
		}
		o := parseOffer(in.Offer, remote, m.tunnelPort)
		root := validAPIBase(at.Root, remote, m.tunnelPort)
		if !o.ok || o.model == at.Model || root == nil {
			continue
		}
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			ctx, cancel := context.WithTimeout(m.base, releaseTimeout)
			defer cancel()
			if err := m.unloadOwn(ctx, engine, root, at.Model); err != nil {
				slog.Warn("llm-api could not unload the model it loaded before a switch", "engine", engine, "model", at.Model, "err", err)
			}
		}()
	}
}
