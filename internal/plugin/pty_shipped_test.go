package plugin

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/resolve"
	"github.com/ShiQu1218/AgentTree/plugins"
)

func TestShippedAgentConfigurations(t *testing.T) {
	dir := t.TempDir()
	if err := plugins.Install(dir); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"claude-code", "opencode"} {
		t.Run(name, func(t *testing.T) {
			m, err := Load(filepath.Join(dir, "plugins", name))
			if err != nil {
				t.Fatal(err)
			}
			node := m.Nodes[0]
			rt, err := NewPTYs(nil, nil, "A").Runtime(m, node, "")
			if err != nil {
				t.Fatal(err)
			}
			p := rt.(*ptyRuntime)
			r := resolve.Request{Node: graph.Node{Fields: map[string]any{"model": "default"}}, Type: node.Type, Inputs: map[string][]resolve.Input{
				"workspace": {{Offer: marshal(map[string]string{"machine": "A", "path": dir})}},
				"llm":       {{Offer: marshal(map[string]string{"apiBase": "http://127.0.0.1:12345/t/model/v1", "apiRoot": "http://127.0.0.1:12345/t/root", "model": `model"quoted\name`})}},
			}}
			spec, err := p.spec(r)
			if err != nil || len(spec.Env) != 0 || len(spec.Command) != 1 {
				t.Fatal(spec, err)
			}
			r.Node.Fields["model"] = `model"quoted\name`
			spec, err = p.spec(r)
			if err != nil {
				t.Fatal(err)
			}
			env := map[string]string{}
			for _, line := range spec.Env {
				key, value, _ := strings.Cut(line, "=")
				env[key] = value
			}
			if name == "claude-code" {
				if len(env) != 3 || env["ANTHROPIC_MODEL"] != r.Node.Fields["model"] || env["ANTHROPIC_AUTH_TOKEN"] != "local" || env["ANTHROPIC_BASE_URL"] != "http://127.0.0.1:12345/t/root" {
					t.Fatal(env)
				}
			} else {
				var config struct {
					Provider map[string]struct {
						NPM     string
						Options struct{ BaseURL, APIKey string }
						Models  map[string]struct{ Name string }
					}
				}
				if err := json.Unmarshal([]byte(env["OPENCODE_CONFIG_CONTENT"]), &config); err != nil {
					t.Fatal(err)
				}
				provider := config.Provider["agenttree"]
				if provider.NPM != "@ai-sdk/openai-compatible" || provider.Options.BaseURL != "http://127.0.0.1:12345/t/model/v1" || len(provider.Models) != 1 || provider.Models[`model"quoted\name`].Name != r.Node.Fields["model"] {
					t.Fatal(env)
				}
				if len(spec.Command) != 3 || spec.Command[2] != `agenttree/model"quoted\name` {
					t.Fatal(spec.Command)
				}
			}
		})
	}
}
