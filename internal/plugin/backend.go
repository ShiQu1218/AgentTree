package plugin

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/proctree"
	"github.com/ShiQu1218/AgentTree/internal/resolve"
	"github.com/ShiQu1218/AgentTree/internal/session"
)

const maxLine = 1 << 20

// Backends supplies one lazily started runtime per plugin. Backends run with
// the user's rights; installing a backend grants it the same trust as a program.
type Backends struct {
	Sessions *session.Manager
	mu       sync.Mutex
	ctx      context.Context
	engine   *resolve.Engine
	Logs     *Logs
	plugins  map[string]*backend
	// staged holds a backend with a changed command until Host.reload accepts the whole manifest.
	staged map[string]*backend
	closed bool
}

func NewBackends(ctx context.Context, engine *resolve.Engine) *Backends {
	return &Backends{ctx: ctx, engine: engine, Logs: &Logs{}, plugins: map[string]*backend{}, staged: map[string]*backend{}}
}

func (k *Backends) Runtime(m Manifest, _ NodeSpec, dir string) (resolve.Runtime, error) {
	if m.Backend == nil {
		return resolve.RuntimeFunc(func(context.Context, resolve.Request) (resolve.Result, error) {
			return resolve.Result{}, errors.New("This plugin has no backend.command.")
		}), nil
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.closed {
		return nil, errors.New("plugin host is closed")
	}
	if b := k.plugins[dir]; b != nil && reflect.DeepEqual(b.command, m.Backend.Command) {
		return b, nil
	}
	// Every backend node of one reload shares this candidate; the active backend keeps
	// running until retain accepts the replacement.
	if b := k.staged[dir]; b != nil {
		if reflect.DeepEqual(b.command, m.Backend.Command) {
			return b, nil
		}
		b.close()
	}
	ctx, cancel := context.WithCancel(k.ctx)
	b := &backend{ctx: ctx, cancel: cancel, engine: k.engine, logs: k.Logs, dir: dir, command: append([]string{}, m.Backend.Command...), ptys: k.Sessions, nodes: map[string]bool{}, children: map[string]*proctree.Process{}}
	k.staged[dir] = b
	return b, nil
}

// retain keeps the backend that runtimes use, if any, and closes the others for dir.
func (k *Backends) retain(dir string, runtimes []resolve.Runtime) {
	k.mu.Lock()
	defer k.mu.Unlock()
	var keep *backend
	for _, rt := range runtimes {
		if b, ok := rt.(*backend); ok && (b == k.plugins[dir] || b == k.staged[dir]) {
			keep = b
		}
	}
	for _, b := range []*backend{k.plugins[dir], k.staged[dir]} {
		if b != nil && b != keep {
			b.close()
		}
	}
	delete(k.staged, dir)
	if keep == nil {
		delete(k.plugins, dir)
	} else {
		k.plugins[dir] = keep
	}
}

// discard closes a candidate backend of a reload that failed, keeping the active one.
func (k *Backends) discard(dir string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if b := k.staged[dir]; b != nil {
		b.close()
		delete(k.staged, dir)
	}
}

func (k *Backends) Close() error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.closed = true
	for _, b := range k.plugins {
		b.close()
	}
	for _, b := range k.staged {
		b.close()
	}
	return nil
}

func (k *Backends) remove(dir string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	for _, b := range []*backend{k.plugins[dir], k.staged[dir]} {
		if b != nil {
			b.close()
		}
	}
	delete(k.plugins, dir)
	delete(k.staged, dir)
}

type backend struct {
	ptys     *session.Manager
	ptyIDs   map[string]bool
	ctx      context.Context
	cancel   context.CancelFunc
	engine   *resolve.Engine
	logs     *Logs
	dir      string
	command  []string
	mu       sync.Mutex
	nodes    map[string]bool
	children map[string]*proctree.Process
	session  *rpcSession
	done     chan struct{}
	childWG  sync.WaitGroup
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}
type rpcMessage struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}
type rpcSession struct {
	ctx     context.Context
	out     chan rpcMessage
	done    chan struct{}
	mu      sync.Mutex
	next    uint64
	pending map[string]chan rpcMessage
	stderr  []string
}

type backendInput struct {
	Ref     graph.Ref       `json:"ref"`
	Offer   json.RawMessage `json:"offer"`
	Offline bool            `json:"offline"`
}

func (b *backend) Resolve(ctx context.Context, r resolve.Request) (resolve.Result, error) {
	b.mu.Lock()
	b.nodes[r.Node.ID] = true
	if b.done == nil && b.ctx.Err() == nil {
		b.done = make(chan struct{})
		go b.run()
	}
	s := b.session
	b.mu.Unlock()
	if b.ctx.Err() != nil {
		return resolve.Result{}, b.ctx.Err()
	}
	if s == nil {
		return resolve.Result{Status: resolve.Status{State: resolve.StateStarting}}, nil
	}
	inputs := make(map[string][]backendInput, len(r.Inputs))
	for port, wires := range r.Inputs {
		inputs[port] = make([]backendInput, 0, len(wires))
		for _, wire := range wires {
			inputs[port] = append(inputs[port], backendInput{wire.Ref, wire.Offer, wire.Offline})
		}
	}
	raw, err := s.call(ctx, "node.resolve", struct {
		Node   graph.Node                `json:"node"`
		Type   graph.Type                `json:"type"`
		Inputs map[string][]backendInput `json:"inputs"`
	}{r.Node, r.Type, inputs})
	var res resolve.Result
	if err == nil {
		err = json.Unmarshal(raw, &res)
	}
	return res, err
}

func (b *backend) Call(ctx context.Context, node graph.Node, name string, args json.RawMessage) (json.RawMessage, error) {
	b.mu.Lock()
	s := b.session
	owned := b.nodes[node.ID]
	b.mu.Unlock()
	if s == nil || !owned {
		return nil, errors.New("The plugin is starting. Try again shortly.")
	}
	return s.call(ctx, "node.call", struct {
		Node graph.Node      `json:"node"`
		Name string          `json:"name"`
		Args json.RawMessage `json:"args"`
	}{node, name, args})
}

func (b *backend) Remove(id string) {
	b.mu.Lock()
	delete(b.nodes, id)
	if b.ptyIDs[id] {
		delete(b.ptyIDs, id)
		_ = b.ptys.Close(id)
	}
	p := b.children[id]
	delete(b.children, id)
	s := b.session
	b.mu.Unlock()
	if p != nil {
		_ = p.Stop(time.Second)
	}
	if s != nil {
		ctx, cancel := context.WithTimeout(b.ctx, time.Second)
		_ = s.send(ctx, rpcMessage{Method: "node.remove", Params: marshal(map[string]string{"id": id})})
		cancel()
	}
	b.logs.Remove(id)
}

func (b *backend) close() {
	b.cancel()
	b.mu.Lock()
	done := b.done
	b.mu.Unlock()
	if done != nil {
		<-done
	}
	b.stopChildren()
}

func (b *backend) stopChildren() {
	b.mu.Lock()
	for id := range b.ptyIDs {
		_ = b.ptys.Close(id)
	}
	b.ptyIDs = nil
	children := b.children
	b.children = map[string]*proctree.Process{}
	b.mu.Unlock()
	var wg sync.WaitGroup
	for _, p := range children {
		wg.Go(func() { _ = p.Stop(time.Second) })
	}
	wg.Wait()
	b.childWG.Wait()
}

// stopProcess releases b.mu before Stop so its grace period blocks no other node.
func (b *backend) stopProcess(id string) error {
	b.mu.Lock()
	if !b.nodes[id] {
		b.mu.Unlock()
		return errors.New("Node does not belong to this plugin")
	}
	p := b.children[id]
	delete(b.children, id)
	b.mu.Unlock()
	if p == nil {
		return nil
	}
	return p.Stop(time.Second)
}

func (b *backend) ids() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	ids := make([]string, 0, len(b.nodes))
	for id := range b.nodes {
		ids = append(ids, id)
	}
	return ids
}

func (b *backend) run() {
	defer close(b.done)
	backoff := time.Second
	for b.ctx.Err() == nil {
		err := b.serve()
		b.stopChildren()
		if b.ctx.Err() != nil {
			return
		}
		for _, id := range b.ids() {
			b.engine.Emit(id, resolve.Result{Status: resolve.Status{State: resolve.StateError, Message: fmt.Sprintf("Plugin stopped: %v. Restarting in %s.", err, backoff)}})
		}
		timer := time.NewTimer(backoff)
		select {
		case <-b.ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		backoff = min(2*backoff, 60*time.Second)
	}
}

func (b *backend) serve() error {
	inR, inW, err := os.Pipe()
	if err != nil {
		return err
	}
	defer inR.Close()
	defer inW.Close()
	outR, outW, err := os.Pipe()
	if err != nil {
		return err
	}
	defer outR.Close()
	defer outW.Close()
	errR, errW, err := os.Pipe()
	if err != nil {
		return err
	}
	defer errR.Close()
	defer errW.Close()
	ctx, cancel := context.WithCancel(b.ctx)
	defer cancel()
	p, err := proctree.Start(ctx, proctree.Spec{Command: b.command, Dir: b.dir, Stdin: inR, Stdout: outW, Stderr: errW})
	if err != nil {
		return err
	}
	_ = inR.Close()
	_ = outW.Close()
	_ = errW.Close()
	s := &rpcSession{ctx: ctx, out: make(chan rpcMessage, 64), done: make(chan struct{}), pending: map[string]chan rpcMessage{}}
	b.mu.Lock()
	b.session = s
	b.mu.Unlock()
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		enc := json.NewEncoder(inW)
		for {
			select {
			case <-ctx.Done():
				return
			case msg := <-s.out:
				if enc.Encode(msg) != nil {
					cancel()
					return
				}
			}
		}
	}()
	go func() { defer wg.Done(); b.read(ctx, s, outR); cancel() }()
	go func() {
		defer wg.Done()
		_ = readLines(errR, func(line []byte) {
			text := string(line)
			s.mu.Lock()
			s.stderr = append(s.stderr, text)
			if len(s.stderr) > 10 {
				s.stderr = s.stderr[1:]
			}
			s.mu.Unlock()
			for _, id := range b.ids() {
				b.logs.Add(id, text)
			}
		})
	}()
	b.engine.Refresh(b.ids()...)
	err = p.Wait()
	cancel()
	_ = p.Stop(0)
	_ = inW.Close()
	wg.Wait()
	b.mu.Lock()
	b.session = nil
	b.mu.Unlock()
	close(s.done)
	s.mu.Lock()
	tail := strings.Join(s.stderr, "\n")
	s.mu.Unlock()
	return fmt.Errorf("%v\n%s", err, tail)
}

func marshal(v any) json.RawMessage { raw, _ := json.Marshal(v); return raw }

func (s *rpcSession) send(ctx context.Context, msg rpcMessage) error {
	msg.Version = "2.0"
	raw, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	if len(raw) > maxLine {
		return errors.New("JSON-RPC message exceeds 1 MiB")
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.ctx.Done():
		return errors.New("The plugin disconnected.")
	case s.out <- msg:
		return nil
	}
}

func (s *rpcSession) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	s.mu.Lock()
	s.next++
	id := fmt.Sprint(s.next)
	ch := make(chan rpcMessage, 1)
	s.pending[id] = ch
	s.mu.Unlock()
	defer func() { s.mu.Lock(); delete(s.pending, id); s.mu.Unlock() }()
	if err := s.send(ctx, rpcMessage{ID: json.RawMessage(id), Method: method, Params: marshal(params)}); err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.done:
		return nil, errors.New("The plugin disconnected.")
	case msg := <-ch:
		if msg.Error != nil {
			return nil, fmt.Errorf("plugin: %s", msg.Error.Message)
		}
		if len(msg.Result) == 0 {
			return nil, errors.New("Plugin response has no result.")
		}
		return msg.Result, nil
	}
}

// readLines discards an oversized line through its newline, keeping framing intact.
func readLines(r io.Reader, accept func([]byte)) error {
	reader := bufio.NewReaderSize(r, 64<<10)
	var line []byte
	oversized := false
	for {
		part, prefix, err := reader.ReadLine()
		if len(line)+len(part) > maxLine {
			oversized = true
			line = nil
		}
		if !oversized {
			line = append(line, part...)
		}
		if !prefix && (err == nil || len(part) > 0) {
			if oversized {
				accept(nil)
			} else {
				accept(line)
			}
			line = nil
			oversized = false
		}
		if err != nil {
			return err
		}
	}
}

func (b *backend) read(ctx context.Context, s *rpcSession, r io.Reader) {
	_ = readLines(r, func(line []byte) {
		var msg rpcMessage
		if len(line) == 0 || !json.Valid(line) {
			_ = s.send(ctx, rpcMessage{ID: json.RawMessage("null"), Error: &rpcError{-32700, "Invalid JSON or line exceeds 1 MiB"}})
			return
		}
		if json.Unmarshal(line, &msg) != nil || msg.Version != "2.0" || !validRPCID(msg.ID) || (msg.Method == "" && (len(msg.ID) == 0 || (len(msg.Result) == 0 && msg.Error == nil))) {
			_ = s.send(ctx, rpcMessage{ID: json.RawMessage("null"), Error: &rpcError{-32600, "Invalid JSON-RPC request"}})
			return
		}
		if msg.Method == "" {
			s.mu.Lock()
			ch := s.pending[string(msg.ID)]
			s.mu.Unlock()
			if ch != nil {
				select {
				case ch <- msg:
				default:
				}
			}
			return
		}
		result, err := b.handle(ctx, msg.Method, msg.Params)
		if len(msg.ID) == 0 {
			return
		}
		reply := rpcMessage{ID: msg.ID, Result: marshal(result)}
		if err != nil {
			reply.Result = nil
			reply.Error = &rpcError{-32602, err.Error()}
			if errors.Is(err, errMethod) {
				reply.Error.Code = -32601
			}
		}
		_ = s.send(ctx, reply)
	})
}

var errMethod = errors.New("Unknown host method")

func validRPCID(id json.RawMessage) bool {
	if len(id) == 0 {
		return true
	}
	var value any
	if json.Unmarshal(id, &value) != nil {
		return false
	}
	switch value.(type) {
	case nil, string, float64:
		return true
	default:
		return false
	}
}

func (b *backend) handle(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch method {
	case "host.emit", "host.log", "host.process.start", "host.process.stop", "host.pty.open", "host.pty.close":
	default:
		return nil, errMethod
	}
	var args struct {
		ID      string                     `json:"id"`
		Outputs map[string]json.RawMessage `json:"outputs"`
		Status  resolve.Status             `json:"status"`
		Line    string                     `json:"line"`
		Command []string                   `json:"command"`
		Dir     string                     `json:"dir"`
		Cols    int                        `json:"cols"`
		Rows    int                        `json:"rows"`
		Env     []string                   `json:"env"`
	}
	if json.Unmarshal(raw, &args) != nil || args.ID == "" {
		return nil, errors.New("Expected parameters with a node id")
	}
	if method == "host.process.stop" {
		return nil, b.stopProcess(args.ID)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.nodes[args.ID] {
		return nil, errors.New("Node does not belong to this plugin")
	}
	switch method {
	case "host.pty.open", "host.pty.close":
		if b.ptys == nil {
			return nil, errors.New("Terminal sessions are unavailable")
		}
		if method == "host.pty.close" {
			if !b.ptyIDs[args.ID] {
				return nil, nil
			}
			err := b.ptys.Close(args.ID)
			if errors.Is(err, session.ErrNotFound) {
				err = nil
			}
			delete(b.ptyIDs, args.ID)
			return nil, err
		}
		if args.Cols == 0 {
			args.Cols = 80
		}
		if args.Rows == 0 {
			args.Rows = 25
		}
		if err := b.ptys.Open(args.ID, session.Spec{Command: args.Command, Dir: args.Dir, Env: mergeEnvironment(args.Env), Cols: args.Cols, Rows: args.Rows}); err != nil {
			return nil, err
		}
		if b.ptyIDs == nil {
			b.ptyIDs = map[string]bool{}
		}
		b.ptyIDs[args.ID] = true
		return map[string]string{"sessionId": args.ID}, nil
	case "host.emit":
		b.engine.Emit(args.ID, resolve.Result{Outputs: args.Outputs, Status: args.Status})
	case "host.log":
		b.logs.Add(args.ID, args.Line)
	case "host.process.start":
		if p := b.children[args.ID]; p != nil {
			return map[string]int{"pid": p.PID()}, nil
		}
		dir := args.Dir
		if dir == "" {
			dir = b.dir
		}
		writer := &nodeLogWriter{logs: b.logs, id: args.ID}
		p, err := proctree.Start(ctx, proctree.Spec{Command: args.Command, Dir: dir, Env: args.Env, Stdout: writer, Stderr: writer})
		if err != nil {
			return nil, err
		}
		b.children[args.ID] = p
		b.childWG.Add(1)
		go func() {
			defer b.childWG.Done()
			_ = p.Wait()
			b.mu.Lock()
			if b.children[args.ID] == p {
				delete(b.children, args.ID)
			}
			b.mu.Unlock()
		}()
		return map[string]int{"pid": p.PID()}, nil
	}
	return nil, nil
}

type nodeLogWriter struct {
	mu      sync.Mutex
	logs    *Logs
	id      string
	partial []byte
}

func (w *nodeLogWriter) flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.partial) > 0 {
		w.logs.Add(w.id, string(w.partial))
		w.partial = nil
	}
}

// shortcut: child log lines are truncated at 1 MiB; add chunked log storage if larger lines are needed.

func (w *nodeLogWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := len(p)
	for len(p) > 0 {
		i := bytes.IndexByte(p, '\n')
		if i < 0 {
			i = len(p)
		}
		w.partial = append(w.partial, p[:min(i, maxLine-len(w.partial))]...)
		if i == len(p) {
			break
		}
		w.logs.Add(w.id, strings.TrimSuffix(string(w.partial), "\r"))
		w.partial = nil
		p = p[i+1:]
	}
	return n, nil
}
