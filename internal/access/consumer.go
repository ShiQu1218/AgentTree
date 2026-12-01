package access

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/resolve"
	"github.com/ShiQu1218/AgentTree/internal/store"
)

type connection struct {
	Ref     graph.Ref
	Token   string
	Removed bool
}

var namePattern = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

type MCPEntry struct {
	Type    string            `json:"type"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers,omitempty"`
}
type Consumer struct {
	mu          sync.Mutex
	dir, self   string
	origin      string
	store       *store.Store
	connections map[string][]connection
	client      *http.Client
	changes     <-chan store.Change
	stopChanges func()
}

// SetOrigin receives the bound address from daemon.Options.Ready, never an offer.
func (c *Consumer) SetOrigin(origin string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.origin = strings.TrimRight(origin, "/")
}

func NewConsumer(dir, self string, st *store.Store) *Consumer {
	changes, stop := st.Subscribe()
	return &Consumer{dir: dir, self: self, store: st, changes: changes, stopChanges: stop, connections: map[string][]connection{}, client: &http.Client{
		Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: nil},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func localEndpoint(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Hostname() != "127.0.0.1" || u.Port() == "" {
		return nil, errors.New("Access requires a loopback MCP offer.")
	}
	if _, _, err := net.SplitHostPort(u.Host); err != nil {
		return nil, errors.New("Invalid MCP address.")
	}
	if !strings.HasPrefix(u.Path, "/t/") && u.Path != "/api/v1/local/mcp" {
		return nil, errors.New("Invalid MCP path.")
	}
	return u, nil
}

func (c *Consumer) request(ctx context.Context, machine, method, token string, body any) (string, error) {
	if c.origin == "" {
		return "", errors.New("The local access client is not ready.")
	}
	credential, err := os.ReadFile(filepath.Join(c.dir, "token"))
	if err != nil {
		return "", errors.New("Cannot read this computer's authentication token.")
	}
	raw, _ := json.Marshal(body)
	path := c.origin + "/api/v1/m/" + url.PathEscape(machine) + "/access/grants"
	if method == http.MethodDelete {
		path += "/" + token
	}
	r, err := http.NewRequestWithContext(ctx, method, path, bytes.NewReader(raw))
	if err != nil {
		return "", errors.New("Invalid access provider address.")
	}
	r.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(credential)))
	r.Header.Set("Content-Type", "application/json")
	res, err := c.client.Do(r)
	if err != nil {
		return "", errors.New("Cannot reach the access provider. Reconnect its computer.")
	}
	defer res.Body.Close()
	if res.StatusCode == 204 {
		return "", nil
	}
	if res.StatusCode != 200 {
		return "", errors.New("The provider could not update the access grant.")
	}
	var response struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&response); err != nil || !validToken(response.Token) {
		return "", errors.New("The provider returned an invalid access grant.")
	}
	return response.Token, nil
}

func (c *Consumer) Resolve(ctx context.Context, r resolve.Request) (map[string]MCPEntry, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.drain()
	c.reconcile(ctx)
	entries := map[string]MCPEntry{}
	issued := []connection{}
	for portName, inputs := range r.Inputs {
		for _, in := range inputs {
			port, ok := r.Type.Input(portName)
			if !ok || port.Type != "access" {
				continue
			}
			if in.Ref.Node != graph.ComputerID || in.Ref.Port != "access" {
				return nil, errors.New("Access must come from a Computer node.")
			}
			current, exists := c.store.Get(r.Node.ID)
			wired := false
			if exists {
				for _, ref := range current.Inputs[portName] {
					if ref == in.Ref {
						wired = true
					}
				}
			}
			if !wired {
				return nil, errors.New("The access wire changed. Wait for the agent configuration to update.")
			}
			var offer struct{ Machine, Name, MCPURL string }
			if in.Offline || json.Unmarshal(in.Offer, &offer) != nil || offer.Machine != in.Ref.Machine {
				return nil, errors.New("An access provider is unavailable.")
			}
			u, err := localEndpoint(offer.MCPURL)
			if err != nil {
				return nil, err
			}
			origin := u.Scheme + "://" + u.Host
			if origin != c.origin {
				return nil, errors.New("The access offer does not belong to this daemon's loopback listener.")
			}
			// The provider returns the same token while an old grant exists; wait until it is revoked.
			for _, old := range c.connections[r.Node.ID] {
				if old.Ref == in.Ref && old.Removed {
					return nil, errors.New("The previous access grant is still being revoked. Try again shortly.")
				}
			}
			token, err := c.request(ctx, in.Ref.Machine, http.MethodPost, "", map[string]any{"consumer": ConsumerRef{c.self, r.Node.ID}})
			if err != nil {
				return nil, err
			}
			conn := connection{Ref: in.Ref, Token: token}
			issued = append(issued, conn)
			// Record each grant immediately so a later failed input cannot leak it.
			found := false
			for _, old := range c.connections[r.Node.ID] {
				if old == conn {
					found = true
				}
			}
			if !found {
				c.connections[r.Node.ID] = append(c.connections[r.Node.ID], conn)
			}
			name := offer.Name
			if name == "" {
				name = in.Ref.Machine
			}
			// MCP names use a portable subset; the machine ID keeps duplicate host names distinct.
			name = namePattern.ReplaceAllString(name, "_") + "_" + namePattern.ReplaceAllString(in.Ref.Machine, "_")
			entries[name] = MCPEntry{Type: "http", URL: strings.TrimRight(offer.MCPURL, "/") + "/" + token}
		}
	}
	// A disconnect during the requests above may have revoked a token just issued.
	c.drain()
	c.reconcile(ctx)
	for _, conn := range issued {
		active := false
		for _, current := range c.connections[r.Node.ID] {
			active = active || current == conn
		}
		if !active {
			return nil, errors.New("The access wire changed. Wait for the agent configuration to update.")
		}
	}
	return entries, nil
}

func (c *Consumer) reconcile(ctx context.Context) {
	for id, connections := range c.connections {
		n, exists := c.store.Get(id)
		keep := []connection{}
		for _, conn := range connections {
			wired := false
			if exists {
				for _, refs := range n.Inputs {
					for _, ref := range refs {
						if ref == conn.Ref {
							wired = true
						}
					}
				}
			}
			if !wired || conn.Removed {
				if _, err := c.request(ctx, conn.Ref.Machine, http.MethodDelete, conn.Token, nil); err == nil {
					continue
				}
			}
			keep = append(keep, conn)
		}
		if len(keep) == 0 {
			delete(c.connections, id)
		} else {
			c.connections[id] = keep
		}
	}
}

func (c *Consumer) drain() {
	for {
		select {
		case change, ok := <-c.changes:
			if !ok {
				for id, connections := range c.connections {
					for i := range connections {
						connections[i].Removed = true
					}
					c.connections[id] = connections
				}
				c.stopChanges()
				c.changes, c.stopChanges = c.store.Subscribe()
				continue
			}
			connections := c.connections[change.Node.ID]
			for i := range connections {
				wired := false
				for _, refs := range change.Node.Inputs {
					for _, ref := range refs {
						if ref == connections[i].Ref {
							wired = true
						}
					}
				}
				if !wired {
					connections[i].Removed = true
				}
			}
			c.connections[change.Node.ID] = connections
		default:
			return
		}
	}
}

func (c *Consumer) Run(ctx context.Context) {
	defer func() { c.mu.Lock(); defer c.mu.Unlock(); c.stopChanges() }()
	changes, stop := c.store.Subscribe()
	defer func() { stop() }()
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case _, ok := <-changes:
			if !ok {
				stop()
				changes, stop = c.store.Subscribe()
			}
		case <-tick.C:
		}
		c.mu.Lock()
		c.drain()
		c.reconcile(ctx)
		c.mu.Unlock()
	}
}
