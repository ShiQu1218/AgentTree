package plugin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os/exec"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/proctree"
	"github.com/ShiQu1218/AgentTree/internal/resolve"
)

// Processes builds declarative engines, sharing the backend node log.
type Processes struct {
	mu       sync.Mutex
	ctx      context.Context
	emit     func(string, resolve.Result)
	logs     *Logs
	runtimes map[*processRuntime]bool
	closed   bool
	// Release, when set, frees what other nodes loaded on an engine before it is turned off
	// or deleted (an llm-api node's LM Studio model); it returns within a bounded time.
	Release func(nodeID string)
}

func NewProcesses(ctx context.Context, engine *resolve.Engine, logs *Logs) *Processes {
	return &Processes{ctx: ctx, emit: engine.Emit, logs: logs, runtimes: map[*processRuntime]bool{}}
}

func (k *Processes) Runtime(_ Manifest, n NodeSpec, dir string) (resolve.Runtime, error) {
	spec, err := parseProcess(n.Process, n.Type)
	if err != nil {
		return nil, err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.closed || k.ctx.Err() != nil {
		return nil, errors.New("The process provider is closed.")
	}
	for old := range k.runtimes {
		if old.dir == dir && reflect.DeepEqual(old.spec, spec) && reflect.DeepEqual(old.typ, n.Type) {
			return old, nil
		}
	}
	life, cancel := context.WithCancel(k.ctx)
	rt := &processRuntime{release: k.Release, spec: spec, typ: n.Type, dir: dir, logs: k.logs, emit: k.emit, nodes: map[string]*processNode{}, healthTimeout: spec.startTimeout, life: life, cancel: cancel, closedDone: make(chan struct{})}
	k.runtimes[rt] = true
	go func() { <-life.Done(); rt.close() }()
	return rt, nil
}

func (k *Processes) remove(dir string) {
	k.retain(dir, nil)
}

// retain retires old runtimes only after the host has accepted a replacement.
func (k *Processes) retain(dir string, keep []resolve.Runtime) {
	k.mu.Lock()
	defer k.mu.Unlock()
	for rt := range k.runtimes {
		retained := false
		for _, candidate := range keep {
			if candidate == rt {
				retained = true
				break
			}
		}
		if rt.dir == dir && !retained {
			rt.close()
			delete(k.runtimes, rt)
		}
	}
}

func (k *Processes) Close() error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.closed = true
	for rt := range k.runtimes {
		rt.close()
	}
	return nil
}

type processRuntime struct {
	mu            sync.Mutex
	release       func(nodeID string)
	spec          processSpec
	typ           graph.Type
	dir           string
	logs          *Logs
	emit          func(string, resolve.Result)
	nodes         map[string]*processNode
	closed        bool
	healthTimeout time.Duration
	life          context.Context
	cancel        context.CancelFunc
	closeOnce     sync.Once
	closedDone    chan struct{}
	calls         sync.WaitGroup
}

type processNode struct {
	life       context.Context
	cancelLife context.CancelFunc
	calls      sync.WaitGroup
	key        string
	request    resolve.Request
	result     resolve.Result
	cancel     context.CancelFunc
	done       chan struct{}
	generation uint64
	// The following fields are owned by the serialized update workers.
	process   *proctree.Process
	owned     bool
	serverKey string
	stop      []string
	writer    *nodeLogWriter
	// unload frees the model this node loaded itself; nil when it loaded none or adopted one.
	unload []string
}

func (p *processRuntime) Resolve(_ context.Context, r resolve.Request) (resolve.Result, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return resolve.Result{}, errors.New("The process provider is closed.")
	}
	r.Type = p.typ
	key := string(marshal(struct {
		Fields map[string]any
		Inputs map[string][]resolve.Input
	}{r.Node.Fields, r.Inputs}))
	n := p.nodes[r.Node.ID]
	if n != nil && n.key == key {
		return n.result, nil
	}
	if n == nil {
		n = &processNode{}
		n.life, n.cancelLife = context.WithCancel(p.life)
		p.nodes[r.Node.ID] = n
	}
	previous := n.done
	if n.cancel != nil {
		n.cancel()
	}
	ctx, cancel := context.WithCancel(n.life)
	n.cancel = cancel
	n.key = key
	n.request = r
	n.generation++
	generation := n.generation
	n.done = make(chan struct{})
	done := n.done
	n.result = resolve.Result{Status: resolve.Status{State: resolve.StateStarting}}
	go func() {
		defer close(done)
		if previous != nil {
			<-previous
		}
		if ctx.Err() != nil {
			return
		}
		err := p.apply(ctx, n, r, generation)
		if err != nil && ctx.Err() == nil {
			p.stop(n, r.Node.ID)
			lines := p.logs.Lines(r.Node.ID)
			if len(lines) > 10 {
				lines = lines[len(lines)-10:]
			}
			p.publish(n, r.Node.ID, generation, resolve.Result{Status: resolve.Status{State: resolve.StateError, Message: fmt.Sprintf("%v\n%s", err, strings.Join(lines, "\n"))}})
		}
	}()
	return n.result, nil
}

func (p *processRuntime) publish(n *processNode, id string, generation uint64, result resolve.Result) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.nodes[id] == n && n.generation == generation && !p.closed {
		n.result = result
		p.emit(id, result)
	}
}

func (p *processRuntime) Remove(id string) {
	p.mu.Lock()
	n := p.nodes[id]
	delete(p.nodes, id)
	if n != nil {
		n.cancel()
		n.cancelLife()
	}
	p.mu.Unlock()
	if n != nil {
		<-n.done
		p.releaseNode(id)
		p.unload(n, id)
		p.stop(n, id)
		n.calls.Wait()
	}
	p.logs.Remove(id)
}

func (p *processRuntime) close() {
	p.closeOnce.Do(func() {
		defer close(p.closedDone)
		p.mu.Lock()
		p.closed = true
		p.cancel()
		nodes := p.nodes
		p.nodes = map[string]*processNode{}
		for _, n := range nodes {
			n.cancel()
		}
		p.mu.Unlock()
		for id, n := range nodes {
			<-n.done
			p.stop(n, id)
		}
		p.calls.Wait()
	})
	<-p.closedDone
}

func (p *processRuntime) stop(n *processNode, id string) {
	if n.owned && len(n.stop) > 0 {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		if _, err := p.command(ctx, id, n.stop, false); err != nil {
			p.logs.Add(id, "Stop failed: "+err.Error())
		}
		cancel()
	}
	if n.process != nil {
		_ = n.process.Stop(0)
		_ = n.process.Wait()
	}
	if n.writer != nil {
		n.writer.flush()
	}
	n.process = nil
	n.owned = false
	n.serverKey = ""
	n.stop = nil
	n.writer = nil
}

// releaseNode lets other nodes free what they loaded on this engine while it still runs.
func (p *processRuntime) releaseNode(id string) {
	if p.release != nil {
		p.release(id)
	}
}

// unload frees the model this node loaded itself; a model it only adopted is never touched.
func (p *processRuntime) unload(n *processNode, id string) {
	if len(n.unload) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := p.command(ctx, id, n.unload, false); err != nil {
		p.logs.Add(id, "Unload failed: "+err.Error())
	} else {
		p.logs.Add(id, "Unloaded the model this node loaded.")
	}
	n.unload = nil
}

func (p *processRuntime) apply(ctx context.Context, n *processNode, r resolve.Request, generation uint64) error {
	enabled := true
	for _, f := range p.typ.Fields {
		if f.Name == "enabled" {
			v, ok := r.Node.Fields["enabled"]
			if !ok {
				v = f.Default
			}
			enabled, _ = v.(bool)
		}
	}
	if !enabled {
		p.releaseNode(r.Node.ID)
		p.unload(n, r.Node.ID)
		p.stop(n, r.Node.ID)
		p.publish(n, r.Node.ID, generation, resolve.Result{Status: resolve.Status{State: resolve.StateOK, Message: "Off"}})
		return nil
	}
	for _, name := range []string{"start", "load"} {
		if err := requireFields(p.spec.commands[name], r); err != nil {
			return err
		}
	}
	start, err := ExpandCommand(p.spec.commands["start"], r)
	if err != nil {
		return err
	}
	stop, err := ExpandCommand(p.spec.commands["stop"], r)
	if err != nil {
		return err
	}
	health, err := ExpandPlaceholders(p.spec.Health, r)
	if err != nil {
		return err
	}
	serverKey := string(marshal([]any{start, stop, health}))
	if n.serverKey != "" && n.serverKey != serverKey {
		p.stop(n, r.Node.ID)
	}
	if n.serverKey == "" {
		if _, err = p.get(ctx, health); err != nil {
			writer := &nodeLogWriter{logs: p.logs, id: r.Node.ID}
			n.process, err = proctree.Start(context.Background(), proctree.Spec{Command: start, Dir: p.dir, Stdout: writer, Stderr: writer, KeepTree: true})
			if err != nil {
				return p.explainMissing(err, start[0])
			}
			n.owned = true
			n.stop = stop
			n.writer = writer
		}
		n.serverKey = serverKey
	}
	healthCtx, cancel := context.WithTimeout(ctx, p.healthTimeout)
	defer cancel()
	for {
		if _, err = p.get(healthCtx, health); err == nil {
			break
		}
		select {
		case <-healthCtx.Done():
			return fmt.Errorf("Engine health did not pass: %w", err)
		case <-time.After(time.Second):
		}
	}
	cancel()
	if len(p.spec.commands["load"]) > 0 {
		p.publish(n, r.Node.ID, generation, resolve.Result{Status: resolve.Status{State: resolve.StateStarting, Message: "Loading model"}})
		args, err := ExpandCommand(p.spec.commands["load"], r)
		if err != nil {
			return err
		}
		unload, err := ExpandCommand(p.spec.commands["unload"], r)
		if err != nil {
			return err
		}
		if !slices.Equal(n.unload, unload) {
			p.unload(n, r.Node.ID) // another model: free the one this node loaded first
		}
		if p.isLoaded(ctx, r) {
			p.logs.Add(r.Node.ID, "Model already loaded; reusing it.")
		} else if _, err = p.command(ctx, r.Node.ID, args, false); err != nil {
			// A model loaded by hand (or by a racing load) makes load fail with "already exists"; that is success.
			if ctx.Err() != nil || !p.isLoaded(ctx, r) {
				return fmt.Errorf("Load model: %w", err)
			}
			p.logs.Add(r.Node.ID, "Model already loaded; reusing it.")
		} else if len(unload) > 0 {
			n.unload = unload
		}
	}
	outputs := map[string]json.RawMessage{}
	for port, template := range p.spec.Offer {
		v, err := expandTemplate(template, r)
		if err != nil {
			return err
		}
		raw, err := json.Marshal(v)
		if err != nil {
			return err
		}
		outputs[port] = raw
	}
	for {
		if p.spec.Status != nil {
			rawURL, err := ExpandPlaceholders(p.spec.Status.URL, r)
			if err != nil {
				return err
			}
			data, err := p.get(ctx, rawURL)
			if err != nil {
				return fmt.Errorf("Read engine status: %w", err)
			}
			var value any
			if err = json.Unmarshal(data, &value); err != nil {
				return fmt.Errorf("Decode engine status: %w", err)
			}
			labels := make([]string, 0, len(p.spec.Status.Rows))
			for label := range p.spec.Status.Rows {
				labels = append(labels, label)
			}
			sort.Strings(labels)
			rows := []map[string]any{}
			for _, label := range labels {
				v := value
				for _, key := range strings.Split(p.spec.Status.Rows[label], ".") {
					object, _ := v.(map[string]any)
					v = object[key]
				}
				switch v.(type) {
				case string, float64, bool:
					rows = append(rows, map[string]any{"label": label, "value": v})
				}
			}
			outputs["status"] = marshal(map[string]any{"rows": rows})
		}
		// Each publication owns its map; Engine.Emit may consume it asynchronously.
		snapshot := make(map[string]json.RawMessage, len(outputs))
		for port, raw := range outputs {
			snapshot[port] = raw
		}
		p.publish(n, r.Node.ID, generation, resolve.Result{Outputs: snapshot, Status: resolve.Status{State: resolve.StateOK}})
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
		if _, err := p.get(ctx, health); err != nil {
			return fmt.Errorf("Engine stopped responding: %w", err)
		}
	}
}

func expandTemplate(value any, r resolve.Request) (any, error) {
	switch v := value.(type) {
	case string:
		return ExpandPlaceholders(v, r)
	case map[string]any:
		out := map[string]any{}
		for key, item := range v {
			expanded, err := expandTemplate(item, r)
			if err != nil {
				return nil, err
			}
			out[key] = expanded
		}
		return out, nil
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			expanded, err := expandTemplate(item, r)
			if err != nil {
				return nil, err
			}
			out[i] = expanded
		}
		return out, nil
	default:
		return value, nil
	}
}

var processHTTP = &http.Client{Timeout: time.Second, Transport: &http.Transport{Proxy: nil}, CheckRedirect: func(r *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("too many redirects")
	}
	return loopbackURL(r.URL.String())
}}

func (p *processRuntime) get(ctx context.Context, rawURL string) ([]byte, error) {
	if err := loopbackURL(rawURL); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	res, err := processHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d", res.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxLine+1))
	if len(data) > maxLine {
		return nil, errors.New("HTTP response exceeds 1 MiB")
	}
	return data, err
}

type limitedOutput struct{ bytes.Buffer }

func (b *limitedOutput) Write(data []byte) (int, error) {
	n := len(data)
	if b.Len()+n > maxLine {
		return 0, errors.New("command output exceeds 1 MiB")
	}
	_, err := b.Buffer.Write(data)
	return n, err
}

func (p *processRuntime) command(ctx context.Context, id string, args []string, capture bool) ([]byte, error) {
	writer := &nodeLogWriter{logs: p.logs, id: id}
	var output limitedOutput
	var stdout io.Writer = writer
	if capture {
		stdout = io.MultiWriter(writer, &output)
	}
	child, err := proctree.Start(ctx, proctree.Spec{Command: args, Dir: p.dir, Stdout: stdout, Stderr: writer})
	if err != nil {
		return nil, p.explainMissing(err, args[0])
	}
	err = child.Wait()
	writer.flush()
	return output.Bytes(), err
}

// explainMissing turns "program not found" into what to do about it, naming the
// field that sets the program when the manifest has one.
func (p *processRuntime) explainMissing(err error, program string) error {
	if !errors.Is(err, exec.ErrNotFound) && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, args := range p.spec.commands {
		name, ok := strings.CutPrefix(args[0], "{field.")
		if !ok {
			continue
		}
		name = strings.TrimSuffix(name, "}")
		for _, f := range p.typ.Fields {
			if f.Name != name {
				continue
			}
			label := f.Label
			if label == "" {
				label = f.Name
			}
			return fmt.Errorf("Cannot find the program %q. Enter its full path in the %q field.", program, label)
		}
	}
	return fmt.Errorf("Cannot find the program %q. Install it, or add its folder to PATH and restart AgentTree.", program)
}

func (p *processRuntime) Call(ctx context.Context, node graph.Node, name string, _ json.RawMessage) (json.RawMessage, error) {
	if name != "models" || len(p.spec.commands["models"]) == 0 {
		return nil, fmt.Errorf("Unknown process action %q", name)
	}
	p.mu.Lock()
	r := resolve.Request{Node: node, Type: p.typ}
	n := p.nodes[node.ID]
	closed := p.closed
	if !closed && n != nil {
		r.Inputs = n.request.Inputs
		p.calls.Add(1)
		n.calls.Add(1)
	}
	p.mu.Unlock()
	if closed {
		return nil, errors.New("The process provider is closed.")
	}
	if n == nil {
		return nil, errors.New("The node is not active. Try again shortly.")
	}
	defer p.calls.Done()
	defer n.calls.Done()
	ctx, cancelLife := context.WithCancel(ctx)
	stopCancel := context.AfterFunc(n.life, cancelLife)
	defer func() { stopCancel(); cancelLife() }()
	args, err := ExpandCommand(p.spec.commands["models"], r)
	if err != nil {
		return nil, err
	}
	result, err := p.list(ctx, node.ID, args, p.spec.models)
	if err != nil {
		return nil, err
	}
	return marshal(result), nil
}

// isLoaded reports whether the loaded command lists the match value; any failure counts as not loaded.
func (p *processRuntime) isLoaded(ctx context.Context, r resolve.Request) bool {
	if len(p.spec.commands["loaded"]) == 0 {
		return false
	}
	args, err := ExpandCommand(p.spec.commands["loaded"], r)
	if err != nil {
		return false
	}
	match, err := ExpandPlaceholders(p.spec.loaded.match, r)
	if err != nil {
		return false
	}
	values, err := p.list(ctx, r.Node.ID, args, p.spec.loaded)
	if err != nil {
		p.logs.Add(r.Node.ID, "Cannot list loaded models: "+err.Error())
		return false
	}
	return slices.Contains(values, match)
}

// list runs a command that prints a JSON list and returns each item's value per spec.
func (p *processRuntime) list(ctx context.Context, id string, args []string, spec listSpec) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	raw, err := p.command(ctx, id, args, true)
	if err != nil {
		return nil, err
	}
	var value any
	if err = json.Unmarshal(raw, &value); err != nil {
		return nil, errors.New("Models command must return a JSON list")
	}
	if spec.list != "" {
		for _, key := range strings.Split(spec.list, ".") {
			object, _ := value.(map[string]any)
			var ok bool
			if value, ok = object[key]; !ok {
				return nil, fmt.Errorf("Models response is missing list path %q", spec.list)
			}
		}
	}
	models, ok := value.([]any)
	if !ok {
		if spec.list == "" {
			return nil, errors.New("Models command must return a JSON list")
		}
		return nil, fmt.Errorf("Models command must return a JSON list (list path %q)", spec.list)
	}
	result := []string{}
	for _, model := range models {
		if s, ok := model.(string); ok {
			result = append(result, s)
			continue
		}
		object, ok := model.(map[string]any)
		if !ok {
			return nil, errors.New("Models must be strings or objects with id, name or path")
		}
		value := ""
		if spec.value != "" {
			var v any = object
			for _, key := range strings.Split(spec.value, ".") {
				o, _ := v.(map[string]any)
				v = o[key]
			}
			if value, _ = v.(string); value == "" {
				return nil, fmt.Errorf("Model object needs a string at %q", spec.value)
			}
			result = append(result, value)
			continue
		}
		for _, key := range []string{"id", "name", "path"} {
			if s, ok := object[key].(string); ok && s != "" {
				value = s
				break
			}
		}
		if value == "" {
			return nil, errors.New("Model object needs id, name or path")
		}
		result = append(result, value)
	}
	return result, nil
}
