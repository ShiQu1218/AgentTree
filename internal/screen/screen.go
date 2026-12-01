// Package screen coordinates screen capture streaming, permissions, and single-controller input sessions.
package screen

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/jpeg"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/resolve"
)

const (
	ProtocolVersion         = 1
	RemoteDesktopCapability = 1

	defaultFrameWidth  = 1920
	defaultFrameHeight = 1080
)

var ErrUnavailable = errors.New("screen view is disabled or not supported on this system")

type Capturer func(context.Context) <-chan []byte

type FrameCapturer func(context.Context) <-chan Frame

type Settings struct {
	AllowScreenView    bool `json:"allowScreenView"`
	AllowScreenControl bool `json:"allowScreenControl"`
	AllowClipboard     bool `json:"allowClipboard"`
}

type SettingsPatch struct {
	AllowScreenView    *bool `json:"allowScreenView,omitempty"`
	AllowScreenControl *bool `json:"allowScreenControl,omitempty"`
	AllowClipboard     *bool `json:"allowClipboard,omitempty"`
}

// DisplayFrameCapturer captures one monitor by its display index.
type DisplayFrameCapturer func(context.Context, int) <-chan Frame

// feed is one running capture of a single display shared by all of its viewers.
type feed struct {
	viewers      map[chan []byte]struct{}
	frameViewers map[chan Frame]struct{}
	cancel       context.CancelFunc
	done         chan struct{}
	latest       []byte
	latestFrame  Frame
}

type displaySize struct{ width, height int }

type Manager struct {
	videoCancel        context.CancelFunc
	controlMu          sync.Mutex
	mu                 sync.Mutex
	ctx                context.Context
	capture            Capturer
	captureFrames      FrameCapturer
	captureDisplay     DisplayFrameCapturer
	listDisplays       func() []Display
	openDesktop        DesktopFactory
	supported, allowed bool
	settings           Settings
	path               string
	feeds              map[int]*feed
	// sizes holds the latest physical size seen for each display, used to validate pointer events.
	sizes        map[int]displaySize
	sessions     map[*ControlSession]struct{}
	cursorSource cursorBackend
	cursorTicker func(time.Duration) (<-chan time.Time, func())
	cursor       *cursorPoller
	// screenshotFrames captures with the cursor drawn in; live streams use captureFrames, which leaves it out.
	screenshotFrames FrameCapturer
	controller       *ControlSession
	changed          func()
	// shotWidth and shotHeight are the physical desktop size captured by the most recent Screenshot.
	shotWidth, shotHeight int
	// returnedWidth and returnedHeight are the exact pixel size of the image that Screenshot returned.
	returnedWidth, returnedHeight int
	heartbeatTimeout              time.Duration
	clipboardPoll                 time.Duration
	maxPendingEvents              int
	maxEventsPerSec               int
	nowFunc                       func() time.Time
	// AccessOffer is set before Register; Computer keeps a single runtime for all its ports.
	AccessOffer json.RawMessage
}

func New(ctx context.Context, dir string, supported bool, capture Capturer) (*Manager, error) {
	m := &Manager{
		ctx:              ctx,
		capture:          capture,
		supported:        supported,
		allowed:          true,
		settings:         Settings{AllowScreenView: true},
		path:             filepath.Join(dir, "screen-settings.json"),
		feeds:            map[int]*feed{},
		sizes:            map[int]displaySize{},
		sessions:         map[*ControlSession]struct{}{},
		heartbeatTimeout: DefaultHeartbeatTimeout,
		clipboardPoll:    DefaultClipboardPollInterval,
		maxPendingEvents: DefaultMaxPendingEvents,
		maxEventsPerSec:  DefaultMaxEventsPerSecond,
		nowFunc:          time.Now,
	}
	raw, err := os.ReadFile(m.path)
	if err == nil {
		var stored struct {
			Allow              *bool `json:"allowScreenView"`
			AllowScreenControl *bool `json:"allowScreenControl"`
			AllowClipboard     *bool `json:"allowClipboard"`
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&stored); err != nil || stored.Allow == nil {
			return nil, fmt.Errorf("read screen settings: invalid settings")
		}
		if _, err := dec.Token(); err != io.EOF {
			return nil, fmt.Errorf("read screen settings: invalid settings")
		}
		m.settings.AllowScreenView = *stored.Allow
		if stored.AllowScreenControl != nil {
			m.settings.AllowScreenControl = *stored.AllowScreenControl
		}
		if stored.AllowClipboard != nil {
			m.settings.AllowClipboard = *stored.AllowClipboard
		}
		m.allowed = m.settings.AllowScreenView
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read screen settings: %w", err)
	}
	go func() {
		<-ctx.Done()
		m.mu.Lock()
		defer m.mu.Unlock()
		m.stop()
	}()
	return m, nil
}

// SetNative wires the frame capturer and native desktop factory.
func (m *Manager) SetNative(capture FrameCapturer, openDesktop DesktopFactory) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.captureFrames = capture
	m.openDesktop = openDesktop
}

// SetDisplays wires monitor enumeration and per-display capture; without it only display 0 can be captured.
func (m *Manager) SetDisplays(list func() []Display, capture DisplayFrameCapturer) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.listDisplays = list
	m.captureDisplay = capture
}

// EnableNative wires the platform's default CaptureFrames and NewDesktop implementations.
func (m *Manager) EnableNative() {
	m.SetNative(CaptureFrames, func() (DesktopSession, error) {
		return NewDesktop()
	})
	m.mu.Lock()
	m.screenshotFrames = CaptureFramesWithCursor
	m.cursorSource = newCursorBackend()
	m.mu.Unlock()
	m.SetDisplays(ListDisplays, CaptureDisplayFrames)
}

// Displays lists the connected monitors, primary first. It is re-enumerated on every call so a changed layout
// is picked up by the next connection.
func (m *Manager) Displays() []Display {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.displaysLocked()
}

func (m *Manager) displaysLocked() []Display {
	if m.listDisplays == nil {
		return nil
	}
	return m.listDisplays()
}

// ValidDisplay reports whether index names a monitor. The primary monitor (0) is always valid.
func (m *Manager) ValidDisplay(index int) bool {
	if index == 0 {
		return true
	}
	_, ok := displayByIndex(m.Displays(), index)
	return ok
}

func (m *Manager) Supported() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.supported
}

func (m *Manager) Allowed() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.allowed
}

func (m *Manager) ControlAllowed() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.controlAllowedLocked()
}

func (m *Manager) ClipboardAllowed() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.clipboardAllowedLocked()
}

func (m *Manager) controlAllowedLocked() bool {
	return m.supported && m.settings.AllowScreenView && m.settings.AllowScreenControl
}

func (m *Manager) clipboardAllowedLocked() bool {
	return m.supported && m.settings.AllowScreenView && m.settings.AllowScreenControl && m.settings.AllowClipboard
}

func (m *Manager) Settings() Settings {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.settings
}

// SetAllowed persists before publishing the change; disabling also disconnects current viewers and controllers.
func (m *Manager) SetAllowed(allowed bool) error {
	return m.UpdateSettings(SettingsPatch{AllowScreenView: &allowed})
}

// UpdateSettings applies a partial settings update, persisting to disk before updating live permissions.
func (m *Manager) UpdateSettings(patch SettingsPatch) error {
	m.mu.Lock()
	next := m.settings
	if patch.AllowScreenView != nil {
		next.AllowScreenView = *patch.AllowScreenView
	}
	if patch.AllowScreenControl != nil {
		next.AllowScreenControl = *patch.AllowScreenControl
	}
	if patch.AllowClipboard != nil {
		next.AllowClipboard = *patch.AllowClipboard
	}
	if next == m.settings {
		m.mu.Unlock()
		return nil
	}
	raw, _ := json.Marshal(next)
	err := os.WriteFile(m.path+".tmp", raw, 0600)
	if err == nil {
		err = os.Rename(m.path+".tmp", m.path)
	}
	if err != nil {
		m.mu.Unlock()
		return fmt.Errorf("save screen settings: %w", err)
	}
	m.settings = next
	m.allowed = next.AllowScreenView
	if !next.AllowScreenView {
		m.stop()
	} else {
		if !next.AllowScreenControl {
			m.revokeControllerLocked(true)
		} else if !next.AllowClipboard {
			m.disableClipboardLocked()
		} else if m.controller != nil && m.controller.lease != nil {
			m.controller.lease.clipboardAllowed.Store(m.clipboardAllowedLocked())
		}
		m.broadcastHelloLocked()
	}
	if m.changed != nil {
		m.changed()
	}
	m.mu.Unlock()
	return nil
}

func (m *Manager) stop() {
	if m.videoCancel != nil {
		m.videoCancel()
	}
	for _, f := range m.feeds {
		stopFeed(f)
	}
	m.revokeControllerLocked(false)
	for s := range m.sessions {
		s.closeFromManagerLocked()
		delete(m.sessions, s)
	}
	m.syncCursorPollerLocked()
}

// stopFeed cancels a capture and disconnects its viewers.
func stopFeed(f *feed) {
	f.latest = nil
	f.latestFrame = Frame{}
	if f.cancel != nil {
		f.cancel()
		f.cancel = nil
	}
	for ch := range f.viewers {
		select {
		case <-ch:
		default:
		}
		close(ch)
		delete(f.viewers, ch)
	}
	for ch := range f.frameViewers {
		select {
		case <-ch:
		default:
		}
		close(ch)
		delete(f.frameViewers, ch)
	}
}

func (m *Manager) feedLocked(display int) *feed {
	f := m.feeds[display]
	if f == nil {
		f = &feed{viewers: map[chan []byte]struct{}{}, frameViewers: map[chan Frame]struct{}{}}
		m.feeds[display] = f
	}
	return f
}

func (m *Manager) startCaptureLocked(display int) {
	f := m.feedLocked(display)
	if f.cancel != nil {
		return
	}
	f.latest = nil
	f.latestFrame = Frame{}
	ctx, cancel := context.WithCancel(m.ctx)
	f.cancel = cancel
	previous := f.done
	f.done = make(chan struct{})
	captureFrames, capture := m.captureFrames, m.capture
	if display != 0 {
		captureFrames, capture = nil, nil
		if m.captureDisplay != nil {
			captureDisplay := m.captureDisplay
			captureFrames = func(ctx context.Context) <-chan Frame { return captureDisplay(ctx, display) }
		}
	}
	go m.run(ctx, previous, f.done, f, display, captureFrames, capture)
}

func (m *Manager) stopCaptureIfIdleLocked(f *feed) {
	if len(f.viewers) == 0 && len(f.frameViewers) == 0 && f.cancel != nil {
		f.cancel()
		f.cancel = nil
		f.latest = nil
		f.latestFrame = Frame{}
	}
}

// Subscribe keeps a single latest JPEG frame for each legacy viewer; capture is never blocked by a viewer.
func (m *Manager) Subscribe() (<-chan []byte, func(), error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.allowed || !m.supported || m.ctx.Err() != nil {
		return nil, nil, ErrUnavailable
	}
	f := m.feedLocked(0)
	ch := make(chan []byte, 1)
	f.viewers[ch] = struct{}{}
	if f.cancel != nil && f.latest != nil {
		ch <- f.latest
	}
	m.startCaptureLocked(0)
	return ch, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if _, ok := f.viewers[ch]; !ok {
			return
		}
		delete(f.viewers, ch)
		close(ch)
		m.stopCaptureIfIdleLocked(f)
	}, nil
}

// SubscribeFrames keeps a single latest Frame (JPEG + physical dimensions) for each primary-monitor stream viewer.
func (m *Manager) SubscribeFrames() (<-chan Frame, func(), error) {
	return m.SubscribeDisplayFrames(0)
}

// SubscribeDisplayFrames is SubscribeFrames for the monitor at index display.
func (m *Manager) SubscribeDisplayFrames(display int) (<-chan Frame, func(), error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.allowed || !m.supported || m.ctx.Err() != nil {
		return nil, nil, ErrUnavailable
	}
	if display != 0 {
		if _, ok := displayByIndex(m.displaysLocked(), display); !ok {
			return nil, nil, ErrUnknownDisplay
		}
	}
	f := m.feedLocked(display)
	ch := make(chan Frame, 1)
	f.frameViewers[ch] = struct{}{}
	if f.cancel != nil && len(f.latestFrame.JPEG) > 0 {
		ch <- f.latestFrame
	}
	m.startCaptureLocked(display)
	return ch, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if _, ok := f.frameViewers[ch]; !ok {
			return
		}
		delete(f.frameViewers, ch)
		close(ch)
		m.stopCaptureIfIdleLocked(f)
	}, nil
}

func wrapByteCapturer(ctx context.Context, capture Capturer, fallbackW, fallbackH int) <-chan Frame {
	out := make(chan Frame)
	if capture == nil {
		close(out)
		return out
	}
	src := capture(ctx)
	go func() {
		defer close(out)
		for raw := range src {
			w, h := fallbackW, fallbackH
			if cfg, err := jpeg.DecodeConfig(bytes.NewReader(raw)); err == nil && cfg.Width > 0 && cfg.Height > 0 {
				w, h = cfg.Width, cfg.Height
			}
			if w <= 0 || h <= 0 {
				w, h = defaultFrameWidth, defaultFrameHeight
			}
			select {
			case out <- Frame{JPEG: raw, Width: w, Height: h}:
			case <-ctx.Done():
				for range src {
				}
				return
			}
		}
	}()
	return out
}

func (m *Manager) run(ctx context.Context, previous <-chan struct{}, done chan struct{}, f *feed, display int, captureFrames FrameCapturer, capture Capturer) {
	defer close(done)
	if previous != nil {
		<-previous
	}
	if ctx.Err() != nil {
		return
	}
	var frames <-chan Frame
	if captureFrames != nil {
		frames = captureFrames(ctx)
	} else {
		m.mu.Lock()
		fw, fh := m.sizes[display].width, m.sizes[display].height
		m.mu.Unlock()
		frames = wrapByteCapturer(ctx, capture, fw, fh)
	}
	var last Frame
	for {
		select {
		case <-ctx.Done():
			// Wait for OS capture to release resources before a replacement starts.
			for range frames {
			}
			return
		case frame, ok := <-frames:
			if !ok {
				// A capture that ends on its own must not cut off video or remote control.
				m.mu.Lock()
				if f.done == done {
					stopFeed(f)
					if display != 0 {
						// Tell clients the monitor list changed so they fall back instead of reconnecting to it forever.
						m.broadcastHelloLocked()
					}
				}
				m.mu.Unlock()
				return
			}
			w, h := frame.Width, frame.Height
			if w <= 0 || h <= 0 {
				w, h = defaultFrameWidth, defaultFrameHeight
			}
			if ctx.Err() != nil || (bytes.Equal(last.JPEG, frame.JPEG) && last.Width == w && last.Height == h) {
				continue
			}
			cloned := bytes.Clone(frame.JPEG)
			last = Frame{JPEG: cloned, Width: w, Height: h}
			var releaseLease *controllerLease
			m.mu.Lock()
			if f.done == done {
				prev := m.sizes[display]
				if prev.width > 0 && prev.height > 0 && (prev.width != w || prev.height != h) {
					if m.controller != nil && m.controller.display == display {
						releaseLease = m.controller.lease
					}
					// The monitor changed resolution or layout; tell clients to refresh their display list.
					m.broadcastHelloLocked()
				}
				m.sizes[display] = displaySize{w, h}
				f.latest = cloned
				f.latestFrame = last
				for ch := range f.viewers {
					select {
					case <-ch:
					default:
					}
					ch <- cloned
				}
				for ch := range f.frameViewers {
					select {
					case <-ch:
					default:
					}
					ch <- last
				}
			}
			m.mu.Unlock()
			if releaseLease != nil {
				_ = releaseLease.releaseHeldInputs()
			}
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
		out["screen"], _ = json.Marshal(map[string]any{
			"machine":       self,
			"supported":     m.supported,
			"remoteDesktop": RemoteDesktopCapability,
		})
	}
	return resolve.Result{Outputs: out}
}
