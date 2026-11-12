// Package screen shares view-only JPEG capture while viewers are attached.
package screen

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/resolve"
)

var ErrUnavailable = errors.New("screen view is disabled or not supported on this system")

type Capturer func(context.Context) <-chan []byte

type Manager struct {
	mu                 sync.Mutex
	ctx                context.Context
	capture            Capturer
	supported, allowed bool
	path               string
	viewers            map[chan []byte]struct{}
	cancel             context.CancelFunc
	done               chan struct{}
	changed            func()
	latest             []byte
	// AccessOffer is set before Register; Computer keeps a single runtime for all its ports.
	AccessOffer json.RawMessage
}

func New(ctx context.Context, dir string, supported bool, capture Capturer) (*Manager, error) {
	m := &Manager{ctx: ctx, capture: capture, supported: supported, allowed: true, path: filepath.Join(dir, "screen-settings.json"), viewers: map[chan []byte]struct{}{}}
	raw, err := os.ReadFile(m.path)
	if err == nil {
		var settings struct {
			Allow *bool `json:"allowScreenView"`
		}
		if err := json.Unmarshal(raw, &settings); err != nil || settings.Allow == nil {
			return nil, fmt.Errorf("read screen settings: invalid settings")
		}
		m.allowed = *settings.Allow
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read screen settings: %w", err)
	}
	go func() { <-ctx.Done(); m.mu.Lock(); defer m.mu.Unlock(); m.stop() }()
	return m, nil
}

func (m *Manager) Allowed() bool { m.mu.Lock(); defer m.mu.Unlock(); return m.allowed }

// SetAllowed persists before publishing the change; disabling also disconnects current viewers.
func (m *Manager) SetAllowed(allowed bool) error {
	m.mu.Lock()
	if m.allowed == allowed {
		m.mu.Unlock()
		return nil
	}
	raw, _ := json.Marshal(map[string]bool{"allowScreenView": allowed})
	err := os.WriteFile(m.path+".tmp", raw, 0600)
	if err == nil {
		err = os.Rename(m.path+".tmp", m.path)
	}
	if err != nil {
		m.mu.Unlock()
		return fmt.Errorf("save screen settings: %w", err)
	}
	m.allowed = allowed
	if !allowed {
		m.stop()
	}
	if m.changed != nil {
		m.changed()
	}
	m.mu.Unlock()
	return nil
}

func (m *Manager) stop() {
	m.latest = nil
	if m.cancel != nil {
		m.cancel()
		m.cancel = nil
	}
	for ch := range m.viewers {
		select {
		case <-ch:
		default:
		}
		close(ch)
		delete(m.viewers, ch)
	}
}

// Subscribe keeps a single latest frame for each viewer; capture is never blocked by a viewer.
func (m *Manager) Subscribe() (<-chan []byte, func(), error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.allowed || !m.supported || m.ctx.Err() != nil {
		return nil, nil, ErrUnavailable
	}
	ch := make(chan []byte, 1)
	m.viewers[ch] = struct{}{}
	if m.cancel != nil && m.latest != nil {
		ch <- m.latest
	}
	if m.cancel == nil {
		m.latest = nil
		ctx, cancel := context.WithCancel(m.ctx)
		m.cancel = cancel
		previous := m.done
		m.done = make(chan struct{})
		go m.run(ctx, previous, m.done)
	}
	return ch, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if _, ok := m.viewers[ch]; !ok {
			return
		}
		delete(m.viewers, ch)
		close(ch)
		if len(m.viewers) == 0 && m.cancel != nil {
			m.cancel()
			m.cancel = nil
			m.latest = nil
		}
	}, nil
}

func (m *Manager) run(ctx context.Context, previous <-chan struct{}, done chan struct{}) {
	defer close(done)
	if previous != nil {
		<-previous
	}
	if ctx.Err() != nil {
		return
	}
	frames := m.capture(ctx)
	var last []byte
	for {
		select {
		case <-ctx.Done():
			// Wait for OS capture to release resources before a replacement starts.
			for range frames {
			}
			return
		case frame, ok := <-frames:
			if !ok {
				m.mu.Lock()
				if m.done == done {
					m.stop()
				}
				m.mu.Unlock()
				return
			}
			if ctx.Err() != nil || bytes.Equal(last, frame) {
				continue
			}
			last = bytes.Clone(frame)
			m.mu.Lock()
			if m.done == done {
				m.latest = last
				for ch := range m.viewers {
					select {
					case <-ch:
					default:
					}
					ch <- last
				}
			}
			m.mu.Unlock()
		}
	}
}

// Register extends Computer's existing host offer without changing resolver contracts.
func (m *Manager) Register(reg *resolve.Registry, engine *resolve.Engine, self string) error {
	computer := func(context.Context, resolve.Request) (resolve.Result, error) { return m.computer(self), nil }
	m.mu.Lock()
	m.changed = func() { engine.Emit(graph.ComputerID, m.computerLocked(self)) }
	m.mu.Unlock()
	typ, _ := reg.Type(graph.TypeComputer)
	return reg.Register(typ, resolve.RuntimeFunc(computer))
}

func (m *Manager) computer(self string) resolve.Result {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.computerLocked(self)
}

func (m *Manager) computerLocked(self string) resolve.Result {
	host, _ := json.Marshal(map[string]string{"machine": self})
	out := map[string]json.RawMessage{graph.PortHost: host}
	if m.AccessOffer != nil {
		out["access"] = m.AccessOffer
	}
	if m.allowed {
		out["screen"], _ = json.Marshal(map[string]any{"machine": self, "supported": m.supported})
	}
	return resolve.Result{Outputs: out}
}
