// Package access provides revocable file and shell tools for access wires.
package access

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"

	"github.com/ShiQu1218/AgentTree/internal/event"
	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/settings"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type Settings struct {
	Mode                     string   `json:"allowAccess"`
	Folders                  []string `json:"folders"`
	AllowRemotePluginInstall bool     `json:"allowRemotePluginInstall"`
}
type ConsumerRef struct {
	Machine string `json:"machine"`
	Node    string `json:"node"`
}
type grant struct {
	Token    string      `json:"token"`
	Consumer ConsumerRef `json:"consumer"`
}
type Manager struct {
	mu        sync.Mutex
	dir, self string
	settings  Settings
	grants    []grant
	cancels   map[string]context.CancelFunc
	contexts  map[string]context.Context
	handler   http.Handler
	// shellOn is canceled as soon as Allow access leaves "on".
	shellOn  context.Context
	shellOff context.CancelFunc
}
type tokenKey struct{}

var idPattern = regexp.MustCompile(`^[a-z0-9]{1,64}$`)

func randomToken() string {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(raw[:])
}

func New(dir, self string) (*Manager, error) {
	m := &Manager{dir: dir, self: self, settings: Settings{Mode: "on", Folders: []string{}}, cancels: map[string]context.CancelFunc{}, contexts: map[string]context.Context{}}
	for _, file := range []struct {
		name  string
		value any
	}{{"settings.json", &m.settings}, {"access.json", &m.grants}} {
		raw, err := os.ReadFile(filepath.Join(dir, file.name))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read access configuration: %w", err)
		}
		if file.name == "settings.json" {
			var object map[string]json.RawMessage
			if json.Unmarshal(raw, &object) != nil || object == nil {
				return nil, errors.New("Invalid access settings object.")
			}
		}
		if err := json.Unmarshal(raw, file.value); err != nil {
			return nil, errors.New("Invalid access configuration; repair settings.json or access.json.")
		}
	}
	// Startup never requires folders to exist, so a deleted folder cannot stop the daemon;
	// rooted rejects a missing root at use time.
	settings, err := validateSettings(m.settings, false)
	if err != nil {
		return nil, err
	}
	m.settings = settings
	for _, folder := range m.settings.Folders {
		if info, err := os.Stat(folder); err != nil || !info.IsDir() {
			log.Printf("access: allowed folder %q is unavailable; it stays saved but grants no access until it exists", folder)
		}
	}
	m.shellOn, m.shellOff = context.WithCancel(context.Background())
	if m.settings.Mode != "on" {
		m.shellOff()
	}
	for _, g := range m.grants {
		if !validToken(g.Token) || g.Consumer.Machine == "" || !idPattern.MatchString(g.Consumer.Node) {
			return nil, errors.New("Invalid stored access grant.")
		}
		m.contexts[g.Token], m.cancels[g.Token] = context.WithCancel(context.Background())
	}
	s := mcp.NewServer(&mcp.Implementation{Name: "AgentTree", Version: "1"}, nil)
	for _, name := range []string{"files_list", "files_read", "files_write", "files_delete", "command_run"} {
		properties := map[string]any{"path": map[string]any{"type": "string"}}
		required := []string{"path"}
		if name == "files_write" {
			properties["content"] = map[string]any{"type": "string", "maxLength": (readCap + 2) / 3 * 4}
			required = append(required, "content")
		}
		if name == "files_read" || name == "files_write" {
			properties["encoding"] = map[string]any{"type": "string", "enum": []string{"text", "base64"}}
		}
		if name == "command_run" {
			required = []string{}
			properties["command"] = map[string]any{"type": "string", "maxLength": 65536}
			properties["argv"] = map[string]any{"type": "array", "items": map[string]string{"type": "string"}, "minItems": 1}
			properties["timeout"] = map[string]any{"type": "integer", "minimum": 1, "maximum": 600}
		}
		mcp.AddTool(s, &mcp.Tool{Name: name, Description: "Run " + name + " on this computer under Allow access.", InputSchema: map[string]any{"type": "object", "properties": properties, "required": required, "additionalProperties": false}}, func(ctx context.Context, _ *mcp.CallToolRequest, args Args) (*mcp.CallToolResult, any, error) {
			token, _ := ctx.Value(tokenKey{}).(string)
			m.mu.Lock()
			grantCtx, exists := m.contexts[token]
			m.mu.Unlock()
			if !exists {
				return nil, nil, errors.New("Access grant was revoked.")
			}
			ctx, cancel := context.WithCancel(ctx)
			stop := context.AfterFunc(grantCtx, cancel)
			defer stop()
			defer cancel()
			value, err := m.tool(ctx, name, args)
			if err != nil {
				return nil, nil, err
			}
			raw, _ := json.Marshal(value)
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(raw)}}}, nil, nil
		})
	}
	m.handler = mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	return m, nil
}

func validToken(s string) bool {
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == 32 && strings.ToLower(s) == s
}

// validateSettings returns s with existing folders canonicalized and duplicates removed.
// Missing folders fail only when requireFolders is set; otherwise their cleaned paths are kept.
func validateSettings(s Settings, requireFolders bool) (Settings, error) {
	if s.Mode != "on" && s.Mode != "folders" && s.Mode != "off" {
		return s, errors.New("Allow access must be on, folders, or off.")
	}
	folders := []string{}
	seen := map[string]bool{}
	for _, path := range s.Folders {
		if !validPath(path) || !filepath.IsAbs(path) {
			return s, errors.New("Allowed folders must be absolute paths.")
		}
		folder := filepath.Clean(path)
		p, err := canonical(path)
		if err != nil {
			if requireFolders {
				return s, errors.New("An allowed folder is unavailable.")
			}
		} else if info, err := os.Stat(p); err == nil && info.IsDir() {
			folder = p
		} else if requireFolders {
			return s, errors.New("Choose an existing allowed folder.")
		}
		key := folder
		if runtime.GOOS == "windows" {
			key = strings.ToLower(key)
		}
		if !seen[key] {
			seen[key] = true
			folders = append(folders, folder)
		}
	}
	s.Folders = folders
	return s, nil
}
func (m *Manager) save(name string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if name == "settings.json" {
		var values map[string]json.RawMessage
		if err := json.Unmarshal(raw, &values); err != nil {
			return err
		}
		return settings.Update(m.dir, values)
	}
	path := filepath.Join(m.dir, name)
	if err := os.WriteFile(path+".tmp", raw, 0600); err != nil {
		return err
	}
	if err := os.Chmod(path+".tmp", 0600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}
func (m *Manager) Settings() Settings {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.settings
	s.Folders = append([]string{}, s.Folders...)
	return s
}
func (m *Manager) SetSettings(s Settings) error {
	s, err := validateSettings(s, s.Mode == "folders")
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.save("settings.json", s); err != nil {
		return err
	}
	if s.Mode != "on" {
		m.shellOff()
	} else if m.shellOn.Err() != nil {
		m.shellOn, m.shellOff = context.WithCancel(context.Background())
	}
	m.settings = s
	// Cancel commands already in flight whenever policy changes.
	for token, cancel := range m.cancels {
		cancel()
		m.contexts[token], m.cancels[token] = context.WithCancel(context.Background())
	}
	return nil
}

// WatchShellAccess returns a child of parent that is canceled as soon as Allow access
// leaves "on", and false when it is not on now. Call stop when done watching.
func (m *Manager) WatchShellAccess(parent context.Context) (ctx context.Context, stop func(), ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.settings.Mode != "on" {
		return nil, nil, false
	}
	ctx, cancel := context.WithCancel(parent)
	unwatch := context.AfterFunc(m.shellOn, cancel)
	return ctx, func() { unwatch(); cancel() }, true
}
func (m *Manager) Grant(c ConsumerRef) (string, error) {
	if c.Machine == "" || len(c.Machine) > 256 || !idPattern.MatchString(c.Node) {
		return "", errors.New("Specify the consumer machine and node.")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, g := range m.grants {
		if g.Consumer == c {
			return g.Token, nil
		}
	}
	token := randomToken()
	next := append(append([]grant{}, m.grants...), grant{token, c})
	if err := m.save("access.json", next); err != nil {
		return "", err
	}
	m.grants = next
	m.contexts[token], m.cancels[token] = context.WithCancel(context.Background())
	return token, nil
}
func (m *Manager) Revoke(token string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	next := []grant{}
	for _, g := range m.grants {
		if subtle.ConstantTimeCompare([]byte(g.Token), []byte(token)) != 1 {
			next = append(next, g)
		}
	}
	if len(next) == len(m.grants) {
		return nil
	}
	if err := m.save("access.json", next); err != nil {
		return err
	}
	if cancel := m.cancels[token]; cancel != nil {
		cancel()
	}
	delete(m.contexts, token)
	delete(m.cancels, token)
	m.grants = next
	return nil
}
func (m *Manager) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimPrefix(r.URL.Path, "/api/v1/local/mcp/")
	found := false
	m.mu.Lock()
	for _, g := range m.grants {
		found = subtle.ConstantTimeCompare([]byte(g.Token), []byte(token)) == 1 || found
	}
	m.mu.Unlock()
	if !found {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	r.Body = http.MaxBytesReader(w, r.Body, 2*readCap)
	m.handler.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), tokenKey{}, token)))
}

func (m *Manager) Sweep(machine string, nodes []graph.Node) error {
	m.mu.Lock()
	grants := append([]grant{}, m.grants...)
	m.mu.Unlock()
	for _, g := range grants {
		if g.Consumer.Machine != machine {
			continue
		}
		keep := false
		for _, n := range nodes {
			if n.ID != g.Consumer.Node {
				continue
			}
			for _, refs := range n.Inputs {
				for _, ref := range refs {
					if ref.Machine == m.self && ref.Node == graph.ComputerID && ref.Port == "access" {
						keep = true
					}
				}
			}
		}
		if !keep {
			if err := m.Revoke(g.Token); err != nil {
				return err
			}
		}
	}
	return nil
}

// Removed uses the event's graph, so a rapid reconnect cannot preserve an old grant.
// shortcut: a delayed removal can revoke a newly minted grant; restart the agent to refresh its MCP configuration.
func (m *Manager) Removed(machine string, n graph.Node) error {
	m.mu.Lock()
	grants := append([]grant{}, m.grants...)
	m.mu.Unlock()
	for _, g := range grants {
		if g.Consumer.Machine != machine || g.Consumer.Node != n.ID {
			continue
		}
		keep := false
		for _, refs := range n.Inputs {
			for _, ref := range refs {
				if ref.Machine == m.self && ref.Node == graph.ComputerID && ref.Port == "access" {
					keep = true
				}
			}
		}
		if !keep {
			if err := m.Revoke(g.Token); err != nil {
				return err
			}
		}
	}
	return nil
}

// Observe revokes unknown peers and invalid wires; offline cached graphs never revoke grants.
func (m *Manager) Observe(e event.Event, machines map[string]map[string]graph.Node) error {
	if e.Type == "machines" {
		var peers []struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(e.Data, &peers) != nil {
			return nil
		}
		known := map[string]bool{m.self: true}
		for _, p := range peers {
			known[p.ID] = true
		}
		for id := range machines {
			if !known[id] {
				delete(machines, id)
			}
		}
		m.mu.Lock()
		grants := append([]grant{}, m.grants...)
		m.mu.Unlock()
		for _, g := range grants {
			if !known[g.Consumer.Machine] {
				if err := m.Revoke(g.Token); err != nil {
					return err
				}
			}
		}
		return nil
	} else if e.Type == "snapshot" {
		var s struct {
			Nodes []graph.Node `json:"nodes"`
			Stale bool         `json:"stale"`
		}
		if json.Unmarshal(e.Data, &s) != nil || s.Stale {
			return nil
		}
		machines[e.Machine] = map[string]graph.Node{}
		for _, n := range s.Nodes {
			machines[e.Machine][n.ID] = n
		}
	} else if e.Type == "node" {
		var data struct {
			Node graph.Node `json:"node"`
		}
		if json.Unmarshal(e.Data, &data) != nil || machines[e.Machine] == nil {
			return nil
		}
		machines[e.Machine][data.Node.ID] = data.Node
	} else if e.Type == "node.deleted" {
		var n struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(e.Data, &n) != nil || machines[e.Machine] == nil {
			return nil
		}
		delete(machines[e.Machine], n.ID)
	} else {
		return nil
	}
	nodes := []graph.Node{}
	for _, n := range machines[e.Machine] {
		nodes = append(nodes, n)
	}
	return m.Sweep(e.Machine, nodes)
}
