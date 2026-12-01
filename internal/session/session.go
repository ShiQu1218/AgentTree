// Package session owns daemon-lifetime pseudo-terminals and memory-only replay.
package session

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/proc"
	"github.com/aymanbagabas/go-pty"
)

const scrollbackLimit = 1 << 20
const clientQueue = 64
const inputQueue = 16
const maxInputBytes = 64 << 10

var ErrNotFound = errors.New("The terminal session does not exist. Start its agent first.")

type Spec struct {
	Command    []string
	Dir        string
	Env        []string
	Cols, Rows int
}
type Info struct {
	Running    bool
	ExitCode   *int
	StartedAt  time.Time
	Cols, Rows int
	// Generation increases each time Open starts a new process for any session.
	Generation uint64
}
type Event struct {
	Data []byte
	Exit *int
}

type Manager struct {
	mu       sync.Mutex
	sessions map[string]*terminal
	cancel   context.CancelFunc
	closed   bool
	done     chan struct{}
	gen      uint64
}

type terminal struct {
	mu         sync.Mutex
	resizeMu   sync.Mutex
	ptyClosed  bool // guarded by resizeMu; set before the console handle is released
	pty        pty.Pty
	spec       Spec
	info       Info
	scrollback []byte
	clients    map[*Client]struct{}
	kill       func() error
	stopOnce   sync.Once
	ptyOnce    sync.Once
	finished   chan struct{}
	killOnce   sync.Once
	input      chan []byte
	inputStop  chan struct{}
	inputDone  chan struct{}
}

// Client receives replay first, followed by live output and one exit event.
// Dropped closes when the reader outruns this client or the client detaches.
type Client struct {
	Events  <-chan Event
	Dropped <-chan struct{}
	events  chan Event
	dropped chan struct{}
	session *terminal
	closed  bool // guarded by session.mu
}

func New(ctx context.Context) *Manager {
	ctx, cancel := context.WithCancel(ctx)
	m := &Manager{sessions: map[string]*terminal{}, cancel: cancel, done: make(chan struct{})}
	go func() { <-ctx.Done(); m.Shutdown() }()
	return m
}

func validSize(cols, rows int) bool { return cols >= 2 && cols <= 1000 && rows >= 1 && rows <= 1000 }

// Open is idempotent for a running session with the same specification.
// Reopening an exited session discards its old replay.
func (m *Manager) Open(id string, s Spec) error {
	if id == "" || len(s.Command) == 0 || s.Command[0] == "" || !validSize(s.Cols, s.Rows) {
		return errors.New("Choose a command and a terminal size between 2x1 and 1000x1000.")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return errors.New("The terminal manager is shutting down.")
	}
	if old := m.sessions[id]; old != nil {
		old.mu.Lock()
		running := old.info.Running
		old.mu.Unlock()
		if running {
			if reflect.DeepEqual(old.spec, s) {
				return nil
			}
			return errors.New("The terminal is running. Stop it before changing its command.")
		}
		old.stop()
	}
	p, err := pty.New()
	if err != nil {
		return fmt.Errorf("open terminal: %w", err)
	}
	if err = p.Resize(s.Cols, s.Rows); err != nil {
		p.Close()
		return fmt.Errorf("size terminal: %w", err)
	}
	command, err := proc.LookPath(s.Command[0])
	if err != nil {
		p.Close()
		return fmt.Errorf("find terminal program: %w", err)
	}
	cmd := p.Command(command, s.Command[1:]...)
	cmd.Dir = s.Dir
	cmd.Env = s.Env
	kill, err := startProcess(cmd)
	if err != nil {
		p.Close()
		return fmt.Errorf("start terminal program: %w", err)
	}
	reader, err := outputReader(p)
	if err != nil {
		_ = kill()
		p.Close()
		cmd.Wait()
		return err
	}
	s.Command = append([]string(nil), s.Command...)
	if s.Env != nil {
		s.Env = append([]string{}, s.Env...)
	}
	m.gen++
	t := &terminal{pty: p, spec: s, info: Info{Running: true, StartedAt: time.Now(), Cols: s.Cols, Rows: s.Rows, Generation: m.gen}, clients: map[*Client]struct{}{}, kill: kill, finished: make(chan struct{}), input: make(chan []byte, inputQueue), inputStop: make(chan struct{}), inputDone: make(chan struct{})}
	m.sessions[id] = t
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		defer reader.Close()
		buf := make([]byte, 16<<10)
		for {
			n, err := reader.Read(buf)
			if n > 0 {
				t.publish(buf[:n])
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		defer close(t.inputDone)
		for {
			select {
			case <-t.inputStop:
				return
			case data := <-t.input:
				if _, err := p.Write(data); err != nil {
					return
				}
			}
		}
	}()
	go func() {
		err := waitProcess(cmd, t.killTree)
		code := 0
		if cmd.ProcessState != nil {
			code = cmd.ProcessState.ExitCode()
		} else if err != nil {
			code = -1
		}
		t.killTree()
		finishOutput(t, drained)
		<-drained
		<-t.inputDone
		t.mu.Lock()
		t.info.Running = false
		t.info.ExitCode = &code
		for c := range t.clients {
			t.send(c, Event{Exit: &code})
		}
		t.mu.Unlock()
		close(t.finished)
	}()
	return nil
}

func (t *terminal) closePTY() { t.ptyOnce.Do(func() { t.markPTYClosed(); _ = t.pty.Close() }) }

// markPTYClosed waits for any in-flight resize and blocks later ones before the
// console handle is released, because the library frees it without zeroing it.
func (t *terminal) markPTYClosed() {
	t.resizeMu.Lock()
	t.ptyClosed = true
	t.resizeMu.Unlock()
}
func (t *terminal) killTree() { t.killOnce.Do(func() { close(t.inputStop); _ = t.kill() }) }
func (t *terminal) stop() {
	t.stopOnce.Do(func() {
		t.killTree()
		t.closePTY()
		<-t.finished
		t.mu.Lock()
		for c := range t.clients {
			t.drop(c)
		}
		t.mu.Unlock()
	})
}

func (m *Manager) Close(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.sessions[id]
	delete(m.sessions, id)
	if t == nil {
		return ErrNotFound
	}
	t.stop()
	return nil
}

func (m *Manager) Shutdown() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		<-m.done
		return
	}
	m.closed = true
	m.cancel()
	sessions := m.sessions
	m.sessions = map[string]*terminal{}
	m.mu.Unlock()
	for _, t := range sessions {
		t.stop()
	}
	close(m.done)
}

func (m *Manager) Info(id string) (Info, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.sessions[id]
	if t == nil {
		return Info{}, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	info := t.info
	if info.ExitCode != nil {
		code := *info.ExitCode
		info.ExitCode = &code
	}
	return info, true
}

func (m *Manager) Attach(id string) (*Client, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.sessions[id]
	if t == nil {
		return nil, ErrNotFound
	}
	return t.attach(), nil
}

func (t *terminal) attach() *Client {
	t.mu.Lock()
	defer t.mu.Unlock()
	events := make(chan Event, clientQueue)
	dropped := make(chan struct{})
	c := &Client{Events: events, Dropped: dropped, events: events, dropped: dropped, session: t}
	if len(t.scrollback) > 0 {
		events <- Event{Data: append([]byte(nil), t.scrollback...)}
	}
	if t.info.ExitCode != nil {
		code := *t.info.ExitCode
		events <- Event{Exit: &code}
	} else {
		t.clients[c] = struct{}{}
	}
	return c
}

func (t *terminal) publish(data []byte) {
	t.mu.Lock()
	defer t.mu.Unlock()
	data = append([]byte(nil), data...)
	if len(data) >= scrollbackLimit {
		t.scrollback = append(t.scrollback[:0], data[len(data)-scrollbackLimit:]...)
	} else {
		if extra := len(t.scrollback) + len(data) - scrollbackLimit; extra > 0 {
			copy(t.scrollback, t.scrollback[extra:])
			t.scrollback = t.scrollback[:len(t.scrollback)-extra]
		}
		t.scrollback = append(t.scrollback, data...)
	}
	for c := range t.clients {
		t.send(c, Event{Data: data})
	}
}
func (t *terminal) send(c *Client, e Event) {
	select {
	case c.events <- e:
	default:
		t.drop(c)
	}
}
func (t *terminal) drop(c *Client) {
	if !c.closed {
		c.closed = true
		delete(t.clients, c)
		close(c.dropped)
	}
}
func (c *Client) Close() { t := c.session; t.mu.Lock(); defer t.mu.Unlock(); t.drop(c) }
func (c *Client) Write(b []byte) (int, error) {
	t := c.session
	t.mu.Lock()
	defer t.mu.Unlock()
	if c.closed || !t.info.Running {
		return 0, errors.New("The terminal has exited or detached.")
	}
	if len(b) > maxInputBytes {
		return 0, errors.New("Send terminal input in chunks of at most 64 KiB.")
	}
	select {
	case t.input <- append([]byte(nil), b...):
		return len(b), nil
	default:
		return 0, errors.New("The terminal program is not reading input. Try again after it responds.")
	}
}
func (c *Client) Resize(cols, rows int) error {
	if !validSize(cols, rows) {
		return errors.New("The terminal size must be between 2x1 and 1000x1000.")
	}
	t := c.session
	t.resizeMu.Lock()
	defer t.resizeMu.Unlock()
	t.mu.Lock()
	ok := !c.closed && t.info.Running
	t.mu.Unlock()
	if !ok || t.ptyClosed {
		return errors.New("The terminal has exited or detached.")
	}
	if err := t.pty.Resize(cols, rows); err != nil {
		return err
	}
	t.mu.Lock()
	t.info.Cols = cols
	t.info.Rows = rows
	t.mu.Unlock()
	return nil
}
