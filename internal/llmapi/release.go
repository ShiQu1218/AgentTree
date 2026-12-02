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

// releaseGrace is how long an engine being turned off or deleted lets requests in progress
// on the model it unloads finish. It is short: the release blocks the canvas, and stopping
// the engine cuts those requests anyway. A var for tests.
var releaseGrace = 2 * time.Second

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
	ctx, cancel := context.WithTimeout(m.base, releaseGrace+releaseTimeout)
	defer cancel()
	if err := m.unloadOwn(ctx, engine, root, "", releaseGrace, true); err != nil {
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
// forgotten. It first waits up to wait for requests in progress on that instance to end,
// without the engine lock; past that it unloads anyway when force is set and otherwise
// gives up with errModelBusy, keeping the record.
func (m *Manager) unloadOwn(ctx context.Context, engine string, root *url.URL, only string, wait time.Duration, force bool) error {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	evenBusy := false
	for {
		idle, err := m.unloadOwnLocked(ctx, engine, root, only, evenBusy)
		if idle == nil || err != nil {
			return err
		}
		select {
		case <-idle:
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			if !force {
				return errModelBusy
			}
			evenBusy = true
		}
	}
}

// unloadOwnLocked is one try of unloadOwn under the engine lock. A non-nil channel means
// the instance is still in use (unless evenBusy): nothing was done, and the channel closes
// when a request ends.
func (m *Manager) unloadOwnLocked(ctx context.Context, engine string, root *url.URL, only string, evenBusy bool) (<-chan struct{}, error) {
	unlock, err := m.engineLock(ctx, engine)
	if err != nil {
		return nil, err
	}
	defer unlock()
	own := m.loaded.get(engine)
	if own == "" {
		return nil, nil
	}
	c, err := fetchCatalog(ctx, root)
	if err != nil {
		return nil, fmt.Errorf("list models: %w", err)
	}
	if !c.rest {
		return nil, nil // no REST API to unload with; AgentTree never loads there either
	}
	if !c.hasInstance(own) {
		return nil, m.forget(engine) // unloaded already, by hand or by LM Studio
	}
	if mo, _ := c.find(own); only != "" && (mo.id != only || m.publishes(engine, only)) {
		return nil, nil // not the switched-away model, or the engine switched back to it
	}
	if evenBusy {
		m.mu.Lock()
		m.unloading[engine] = true
		m.mu.Unlock()
	} else if idle := m.claimIdle(engine, c, own); idle != nil {
		return idle, nil
	}
	defer func() {
		m.mu.Lock()
		delete(m.unloading, engine)
		m.mu.Unlock()
	}()
	return nil, m.unloadInstance(ctx, engine, root, own)
}

// publishes reports whether an online wire from engine publishes model as its own.
func (m *Manager) publishes(engine, model string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, inst := range m.instances {
		for ref, wb := range inst.wires {
			if ref.Machine+"/"+ref.Node == engine && wb.online && wb.upstreamModel == model {
				return true
			}
		}
	}
	return false
}

// unloadInstance unloads own from engine's LM Studio and forgets it.
func (m *Manager) unloadInstance(ctx context.Context, engine string, root *url.URL, own string) error {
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
		if !o.ok || o.model == at.Model || root == nil || m.switching[engine] {
			continue // one switch unload per engine at a time; it may wait for busyTimeout
		}
		m.switching[engine] = true
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			defer func() {
				m.mu.Lock()
				delete(m.switching, engine)
				m.mu.Unlock()
			}()
			ctx, cancel := context.WithTimeout(m.base, busyTimeout+releaseTimeout)
			defer cancel()
			if err := m.unloadOwn(ctx, engine, root, at.Model, busyTimeout, false); err != nil {
				slog.Warn("llm-api could not unload the model it loaded before a switch", "engine", engine, "model", at.Model, "err", err)
			}
		}()
	}
}
