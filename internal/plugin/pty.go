package plugin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/access"
	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/proc"
	"github.com/ShiQu1218/AgentTree/internal/resolve"
	"github.com/ShiQu1218/AgentTree/internal/session"
)

type PTYs struct {
	Access   *access.Consumer
	DataDir  string
	manager  *session.Manager
	engine   *resolve.Engine
	self     string
	mu       sync.Mutex
	runtimes map[string]*ptyRuntime
}

func NewPTYs(manager *session.Manager, engine *resolve.Engine, self string) *PTYs {
	return &PTYs{manager: manager, engine: engine, self: self, runtimes: map[string]*ptyRuntime{}}
}

type ptyBlock struct {
	MCP     bool              `json:"mcp"`
	Command string            `json:"command"`
	Args    []string          `json:"args"`
	Dir     string            `json:"dir"`
	Env     map[string]string `json:"env"`
	Install string            `json:"install"`
	// shortcut: variants use one level of nonempty predicates; extend when a shipped agent needs comparisons.
	When map[string]ptyBlock `json:"when"`
}

type ptyNode struct {
	resolveErr string
	mcp        map[string]access.MCPEntry
	startedMCP map[string]access.MCPEntry
	config     string
	request    resolve.Request
	started    session.Spec
	busy       bool
	done       chan struct{}
	err        string
}

type ptyState struct {
	mu     sync.Mutex
	nodes  map[string]*ptyNode
	closed bool
}

type ptyRuntime struct {
	*ptyState
	owner *PTYs
	block ptyBlock
}

func (k *PTYs) Runtime(m Manifest, n NodeSpec, dir string) (resolve.Runtime, error) {
	raw, err := json.Marshal(n.PTY)
	if err != nil {
		return nil, err
	}
	var block ptyBlock
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err = dec.Decode(&block); err != nil {
		return nil, fmt.Errorf("pty: %w", err)
	}
	if block.Install == "" {
		block.Install = m.Install
	}
	if strings.TrimSpace(block.Command) == "" {
		return nil, errors.New("pty.command is required")
	}
	if err = validatePTY(block, n.Type, 0); err != nil {
		return nil, err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	key := dir + "/" + n.Type.Name
	state := &ptyState{nodes: map[string]*ptyNode{}}
	if old := k.runtimes[key]; old != nil {
		state = old.ptyState
	}
	// Keep the running configuration across reloads; a rejected manifest cannot mutate the active runtime.
	p := &ptyRuntime{ptyState: state, owner: k, block: block}
	k.runtimes[key] = p
	return p, nil
}

func validatePTY(b ptyBlock, t graph.Type, depth int) error {
	if depth > 1 {
		return errors.New("pty.when blocks cannot nest")
	}
	values := append([]string{b.Command, b.Dir}, b.Args...)
	for key, value := range b.Env {
		if key == "" || strings.ContainsAny(key, "=\x00") || strings.ContainsRune(value, 0) {
			return errors.New("Invalid pty environment")
		}
		values = append(values, value)
	}
	for key, variant := range b.When {
		if !placeholder.MatchString(key) {
			return fmt.Errorf("pty.when key must contain a placeholder: %s", key)
		}
		values = append(values, key)
		if err := validatePTY(variant, t, depth+1); err != nil {
			return err
		}
	}
	for _, v := range values {
		if err := ValidatePlaceholders(v, t); err != nil {
			return err
		}
	}
	return nil
}

func (p *ptyRuntime) spec(r resolve.Request) (session.Spec, error) {
	p.mu.Lock()
	b := p.block
	p.mu.Unlock()
	// Select the matching model offer before expanding a variant; default uses no llm environment.
	model, _ := r.Node.Fields["model"].(string)
	if model == "" {
		for _, f := range r.Type.Fields {
			if f.Name == "model" {
				model, _ = f.Default.(string)
			}
		}
	}
	inputs := make(map[string][]resolve.Input, len(r.Inputs))
	for port, wires := range r.Inputs {
		for _, wire := range wires {
			if port == "llm" {
				var offer map[string]any
				if json.Unmarshal(wire.Offer, &offer) != nil || model == "default" || offer["model"] != model {
					continue
				}
			}
			if port == "workspace" {
				var offer struct{ Machine, Path string }
				if wire.Ref.Machine != "" && wire.Ref.Machine != p.owner.self {
					return session.Spec{}, errors.New("Workspace must be on the same machine as the agent.")
				}
				if json.Unmarshal(wire.Offer, &offer) != nil || offer.Path == "" {
					return session.Spec{}, errors.New("Choose an available workspace folder.")
				}
				if offer.Machine != p.owner.self {
					return session.Spec{}, errors.New("Workspace must be on the same machine as the agent.")
				}
			}
			inputs[port] = append(inputs[port], wire)
		}
	}
	if _, declared := r.Type.Input("llm"); declared && model != "" && model != "default" && len(inputs["llm"]) == 0 {
		return session.Spec{}, errors.New("The selected model is unavailable. Reconnect its engine or choose the agent default.")
	}
	r.Inputs = inputs
	env := map[string]string{}
	for key, value := range b.Env {
		env[key] = value
	}
	keys := make([]string, 0, len(b.When))
	for key := range b.When {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		value, missing, err := ExpandOptionalPlaceholders(key, r)
		if err != nil {
			return session.Spec{}, err
		}
		if missing || value == "" {
			continue
		}
		variant := b.When[key]
		if variant.Command != "" {
			b.Command = variant.Command
		}
		if variant.Args != nil {
			b.Args = variant.Args
		}
		if variant.Dir != "" {
			b.Dir = variant.Dir
		}
		for key, value := range variant.Env {
			env[key] = value
		}
	}
	command, missing, err := ExpandOptionalPlaceholders(b.Command, r)
	if err != nil {
		return session.Spec{}, err
	}
	if missing || command == "" {
		return session.Spec{}, errors.New("Agent command is empty.")
	}
	s := session.Spec{Command: []string{command}, Cols: 80, Rows: 25}
	for _, arg := range b.Args {
		value, missing, err := ExpandOptionalPlaceholders(arg, r)
		if err != nil {
			return session.Spec{}, err
		}
		if !missing {
			s.Command = append(s.Command, value)
		}
	}
	s.Dir, missing, err = ExpandOptionalPlaceholders(b.Dir, r)
	if err != nil {
		return session.Spec{}, err
	}
	if missing {
		return session.Spec{}, errors.New("Choose an available workspace folder.")
	}
	if s.Dir != "" {
		info, err := os.Stat(s.Dir)
		if err != nil {
			return session.Spec{}, fmt.Errorf("Cannot open workspace folder: %w", err)
		}
		if !info.IsDir() {
			return session.Spec{}, errors.New("Workspace path must be a folder.")
		}
	}
	keys = keys[:0]
	for key := range env {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		value, missing, err := ExpandOptionalPlaceholders(env[key], r)
		if err != nil {
			return session.Spec{}, err
		}
		if !missing {
			s.Env = append(s.Env, key+"="+value)
		}
	}
	return s, nil
}

func (p *ptyRuntime) Resolve(ctx context.Context, r resolve.Request) (resolve.Result, error) {
	s, err := p.spec(r)
	var entries map[string]access.MCPEntry
	accessErr := ""
	if err == nil && p.block.MCP {
		if p.owner.Access == nil {
			err = errors.New("Access integration is unavailable.")
		} else {
			entries, err = p.owner.Access.Resolve(ctx, r)
		}
		if err != nil {
			accessErr = err.Error()
		}
	}
	if err == nil {
		if _, lookupErr := proc.LookPath(s.Command[0]); lookupErr != nil {
			p.mu.Lock()
			hint := p.block.Install
			p.mu.Unlock()
			err = fmt.Errorf("Cannot find agent program %q. %s", s.Command[0], hint)
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return resolve.Result{}, errors.New("The agent plugin was unloaded.")
	}
	n := p.nodes[r.Node.ID]
	if n == nil {
		n = &ptyNode{}
		p.nodes[r.Node.ID] = n
	}
	n.request = r
	n.mcp = entries
	n.resolveErr = accessErr
	info, exists := p.owner.manager.Info(r.Node.ID)
	offer := map[string]any{"machine": p.owner.self, "sessionId": r.Node.ID}
	if exists {
		// Generation lets terminals reattach after a restart reuses the session ID.
		offer["generation"] = info.Generation
		offer["running"] = info.Running
	}
	result := resolve.Result{Outputs: map[string]json.RawMessage{"session": marshal(offer)}, Status: resolve.Status{State: resolve.StateOK}}
	if err != nil {
		result.Status = resolve.Status{State: resolve.StateError, Message: err.Error()}
		return result, nil
	}
	if n.busy {
		result.Status.State = resolve.StateStarting
		return result, nil
	}
	if n.err != "" {
		result.Status = resolve.Status{State: resolve.StateError, Message: n.err}
		return result, nil
	}
	if exists && info.Running {
		if !reflect.DeepEqual(n.started, s) || !reflect.DeepEqual(n.startedMCP, entries) {
			result.Status.Message = "Restart to apply"
		}
	} else if exists && info.ExitCode != nil {
		result.Status.Message = fmt.Sprintf("Exited (%d)", *info.ExitCode)
	} else {
		result.Status.Message = "Not started"
	}
	return result, nil
}

func (p *ptyRuntime) Call(_ context.Context, node graph.Node, name string, _ json.RawMessage) (json.RawMessage, error) {
	p.mu.Lock()
	n := p.nodes[node.ID]
	if n == nil || p.closed {
		p.mu.Unlock()
		return nil, errors.New("Agent configuration is not ready. Try again shortly.")
	}
	r := n.request
	entries := n.mcp
	r.Node = node
	hint := p.block.Install
	if name == "models" {
		p.mu.Unlock()
		models := []string{"default"}
		seen := map[string]bool{"default": true}
		for _, wire := range r.Inputs["llm"] {
			var offer struct{ Model string }
			if json.Unmarshal(wire.Offer, &offer) == nil && offer.Model != "" && !seen[offer.Model] {
				models = append(models, offer.Model)
				seen[offer.Model] = true
			}
		}
		return marshal(models), nil
	}
	if name != "start" && name != "stop" && name != "restart" {
		p.mu.Unlock()
		return nil, fmt.Errorf("Unknown agent action %q", name)
	}
	if name != "stop" && n.resolveErr != "" {
		p.mu.Unlock()
		return nil, errors.New(n.resolveErr)
	}
	if n.busy {
		p.mu.Unlock()
		return nil, errors.New("An agent action is already in progress.")
	}
	if name == "start" {
		if info, ok := p.owner.manager.Info(node.ID); ok && info.Running {
			p.mu.Unlock()
			return marshal(nil), nil
		}
	}
	n.busy = true
	n.err = ""
	n.done = make(chan struct{})
	p.mu.Unlock()
	go func() {
		var s session.Spec
		var err error
		config := ""
		if name != "stop" {
			s, err = p.spec(r)
			if err == nil {
				_, err = proc.LookPath(s.Command[0])
				if err != nil {
					err = fmt.Errorf("Cannot find agent program %q. %s", s.Command[0], hint)
				}
			}
		}
		if err == nil && name != "stop" && p.block.MCP && p.owner.Access != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			entries, err = p.owner.Access.Resolve(ctx, r)
			cancel()
		}
		if err == nil && name != "stop" && p.block.MCP {
			config, err = p.writeMCP(entries)
		}
		if err == nil && name != "start" {
			err = p.owner.manager.Close(node.ID)
			if errors.Is(err, session.ErrNotFound) {
				err = nil
			}
			p.cleanupConfig(node.ID, "")
		}
		if err == nil && name != "stop" {
			p.cleanupConfig(node.ID, "")
			launch := s
			launch.Env = mergeEnvironment(s.Env)
			if p.block.MCP {
				launch.Command = append(append([]string{}, launch.Command...), "--mcp-config", config)
			}
			if err == nil {
				err = p.owner.manager.Open(node.ID, launch)
			}
		}
		if err != nil && config != "" {
			_ = os.Remove(config)
			config = ""
		}
		p.mu.Lock()
		n.busy = false
		if err != nil {
			n.err = err.Error()
		} else if name != "stop" {
			n.started = s
			n.startedMCP = entries
			n.config = config
		}
		close(n.done)
		p.mu.Unlock()
		if err == nil && name != "stop" {
			go p.watchExit(node.ID, config)
		}
		if p.owner.engine != nil {
			p.owner.engine.Refresh(node.ID)
		}
	}()
	if p.owner.engine != nil {
		p.owner.engine.Refresh(node.ID)
	}
	return marshal(nil), nil
}

func mergeEnvironment(overrides []string) []string {
	// A terminal or agent started now should run programs installed since the daemon started.
	proc.ReloadPath()
	env := withoutSessionMarkers(os.Environ())
	for _, override := range overrides {
		key, _, _ := strings.Cut(override, "=")
		for i := len(env) - 1; i >= 0; i-- {
			name, _, _ := strings.Cut(env[i], "=")
			if name == key || (os.PathSeparator == '\\' && strings.EqualFold(name, key)) {
				env = append(env[:i], env[i+1:]...)
			}
		}
		env = append(env, override)
	}
	return env
}

// claudeSessionMarkers are set by a running Claude Code session for its own children. A daemon
// started from inside one inherits them, and a Claude Code launched in a terminal node would then
// treat itself as that session's child, for example with transcript saving off. User settings
// such as ANTHROPIC_API_KEY, CLAUDE_CONFIG_DIR or CLAUDE_CODE_USE_BEDROCK are not markers and stay.
var claudeSessionMarkers = map[string]bool{
	"CLAUDECODE":                            true,
	"CLAUDE_CODE_ENTRYPOINT":                true,
	"CLAUDE_CODE_CHILD_SESSION":             true,
	"CLAUDE_CODE_CHILD_NOTES_DIR":           true,
	"CLAUDE_CODE_SESSION_ID":                true,
	"CLAUDE_CODE_SESSION_ATTENDED":          true,
	"CLAUDE_CODE_EMIT_SESSION_STATE_EVENTS": true,
	"CLAUDE_CODE_EXECPATH":                  true,
	"CLAUDE_CODE_SSE_PORT":                  true,
	"CLAUDE_CODE_MESSAGING_SOCKET":          true,
	"CLAUDE_CODE_MESSAGING_TOKEN":           true,
	"CLAUDE_CODE_ARTIFACT":                  true,
	"CLAUDE_AGENT_SDK_VERSION":              true,
	"CLAUDE_EFFORT":                         true,
	"CLAUDE_PID":                            true,
	"AI_AGENT":                              true,
}

func withoutSessionMarkers(env []string) []string {
	kept := make([]string, 0, len(env))
	for _, entry := range env {
		name, _, _ := strings.Cut(entry, "=")
		if !claudeSessionMarkers[strings.ToUpper(name)] {
			kept = append(kept, entry)
		}
	}
	return kept
}

func (p *ptyRuntime) Remove(id string) {
	p.mu.Lock()
	n := p.nodes[id]
	delete(p.nodes, id)
	var done chan struct{}
	if n != nil && n.busy {
		done = n.done
	}
	p.mu.Unlock()
	if done != nil {
		<-done
	}
	_ = p.owner.manager.Close(id)
	if n != nil && n.config != "" {
		_ = os.Remove(n.config)
	}
}

func (p *ptyRuntime) close() {
	p.mu.Lock()
	p.closed = true
	ids := make([]string, 0, len(p.nodes))
	for id := range p.nodes {
		ids = append(ids, id)
	}
	p.mu.Unlock()
	for _, id := range ids {
		p.Remove(id)
	}
}
func (k *PTYs) Close() error {
	k.mu.Lock()
	defer k.mu.Unlock()
	for _, p := range k.runtimes {
		p.close()
	}
	return nil
}

func (k *PTYs) removeType(dir, name string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	key := dir + "/" + name
	if p := k.runtimes[key]; p != nil {
		p.close()
		delete(k.runtimes, key)
	}
}

// shortcut: exit status is polled every 250 ms; use manager notifications if session counts make polling costly.
func (p *ptyRuntime) watchExit(id, config string) {
	if config != "" {
		defer os.Remove(config)
	}
	initial, exists := p.owner.manager.Info(id)
	if !exists {
		return
	}
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for range ticker.C {
		info, exists := p.owner.manager.Info(id)
		if !exists || !info.StartedAt.Equal(initial.StartedAt) {
			return
		}
		if !info.Running {
			p.cleanupConfig(id, config)
			if p.owner.engine != nil {
				p.owner.engine.Refresh(id)
			}
			return
		}
	}
}

// shortcut: forced daemon termination can leave private config files; add startup recovery if crash cleanup is needed.
func (p *ptyRuntime) writeMCP(entries map[string]access.MCPEntry) (string, error) {
	if p.owner.DataDir == "" {
		return "", errors.New("MCP configuration requires the data folder.")
	}
	f, err := os.CreateTemp(p.owner.DataDir, "mcp-*.json")
	if err != nil {
		return "", errors.New("Cannot create the session MCP configuration.")
	}
	raw, err := json.Marshal(map[string]any{"mcpServers": entries})
	if err == nil {
		_, err = f.Write(raw)
	}
	err = errors.Join(err, f.Close())
	if err != nil {
		_ = os.Remove(f.Name())
		return "", errors.New("Cannot save the session MCP configuration.")
	}
	return filepath.Clean(f.Name()), nil
}

func (p *ptyRuntime) cleanupConfig(id, expected string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if n := p.nodes[id]; n != nil && n.config != "" && (expected == "" || n.config == expected) {
		_ = os.Remove(n.config)
		n.config = ""
	}
}

// Match the process provider: retire a changed kind only after the host accepts the replacement.
func (k *PTYs) retain(dir string, keep []resolve.Runtime) {
	k.mu.Lock()
	defer k.mu.Unlock()
	for key, p := range k.runtimes {
		if !strings.HasPrefix(key, dir+"/") {
			continue
		}
		retained := false
		for _, candidate := range keep {
			if candidate == p {
				retained = true
				break
			}
		}
		if !retained {
			p.close()
			delete(k.runtimes, key)
		}
	}
}
