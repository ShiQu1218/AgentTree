package plugin

import (
	"strings"
	"testing"
)

func TestMergeEnvironmentDropsClaudeSessionMarkers(t *testing.T) {
	t.Setenv("CLAUDECODE", "1")
	t.Setenv("CLAUDE_CODE_CHILD_SESSION", "1")
	t.Setenv("CLAUDE_CODE_ENTRYPOINT", "cli")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "parent")
	t.Setenv("ANTHROPIC_API_KEY", "key")
	t.Setenv("CLAUDE_CONFIG_DIR", "config")
	t.Setenv("CLAUDE_CODE_USE_BEDROCK", "1")

	got := map[string]string{}
	for _, entry := range mergeEnvironment([]string{"CLAUDE_CODE_ENTRYPOINT=agenttree"}) {
		name, value, _ := strings.Cut(entry, "=")
		got[strings.ToUpper(name)] = value
	}
	for _, marker := range []string{"CLAUDECODE", "CLAUDE_CODE_CHILD_SESSION", "CLAUDE_CODE_SESSION_ID"} {
		if _, ok := got[marker]; ok {
			t.Errorf("session marker %s was inherited", marker)
		}
	}
	for name, want := range map[string]string{"ANTHROPIC_API_KEY": "key", "CLAUDE_CONFIG_DIR": "config", "CLAUDE_CODE_USE_BEDROCK": "1", "CLAUDE_CODE_ENTRYPOINT": "agenttree"} {
		if got[name] != want {
			t.Errorf("%s = %q, want %q", name, got[name], want)
		}
	}
}
