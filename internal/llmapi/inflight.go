package llmapi

import (
	"errors"
)

// errModelBusy means the model AgentTree must unload for a switch kept serving other
// requests for longer than busyTimeout.
var errModelBusy = errors.New("Another model on this LM Studio is still answering other requests, so it cannot be swapped out yet. Try again when they finish.")

// busyTimeout bounds how long a switch waits for requests on the model it unloads; a var for tests.
var busyTimeout = loadTimeout

// useLocked counts a request on model of engine until the returned func runs. The caller
// holds m.mu; the returned func takes it.
func (m *Manager) useLocked(engine, model string) func() {
	use := m.inflight[engine]
	if use == nil {
		use = map[string]int{}
		m.inflight[engine] = use
	}
	use[model]++
	return func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if use[model]--; use[model] <= 0 {
			delete(use, model)
		}
		if len(use) == 0 { // no other release holds this map
			delete(m.inflight, engine)
		}
		close(m.idle)
		m.idle = make(chan struct{})
	}
}

// use counts a request on be's model; see useLocked.
func (m *Manager) use(be backend) func() {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.useLocked(be.engine, be.upstreamModel)
}

// busyLocked reports whether a request in progress on engine uses the model of instance
// own, under c's names. The caller holds m.mu.
func (m *Manager) busyLocked(engine string, c lmCatalog, own string) bool {
	ownModel, ownKnown := c.find(own)
	for model, n := range m.inflight[engine] {
		if n <= 0 {
			continue
		}
		if model == own {
			return true
		}
		if mo, ok := c.find(model); ok && ownKnown && mo.id == ownModel.id {
			return true
		}
	}
	return false
}

// claimIdle marks engine as unloading when no request uses own, so no new request starts
// on own without the engine lock, and returns nil; the caller holds that lock and clears
// the mark when the switch ends. Otherwise it returns a channel that closes when a request
// ends. While requests on own keep coming, a switch waits up to busyTimeout.
func (m *Manager) claimIdle(engine string, c lmCatalog, own string) <-chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.busyLocked(engine, c, own) {
		return m.idle
	}
	m.unloading[engine] = true
	return nil
}
