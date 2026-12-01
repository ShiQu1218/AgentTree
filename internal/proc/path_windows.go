package proc

import (
	"os"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// savedPath returns the machine and user PATH as saved in the registry, which
// installers update without reaching processes that are already running.
func savedPath() []string {
	return []string{
		readPath(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`),
		readPath(registry.CURRENT_USER, `Environment`),
	}
}

func readPath(root registry.Key, path string) string {
	key, err := registry.OpenKey(root, path, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer key.Close()
	value, kind, err := key.GetStringValue("Path")
	if err != nil {
		return ""
	}
	if kind != registry.EXPAND_SZ {
		return value
	}
	// Expansion uses this process's variables; drop folders naming ones it lacks.
	expanded, err := registry.ExpandString(value)
	if err != nil {
		return ""
	}
	var dirs []string
	for _, dir := range strings.Split(expanded, ";") {
		if !strings.Contains(dir, "%") {
			dirs = append(dirs, dir)
		}
	}
	return strings.Join(dirs, ";")
}

// ReloadPath appends saved PATH folders this process lacks, so child processes started
// afterwards through os.Environ see programs installed since the daemon started.
func ReloadPath() {
	current := os.Getenv("PATH")
	if merged := mergePath(current, SavedPath()...); merged != current {
		_ = os.Setenv("PATH", merged) // shortcut: a failed Setenv only means the old PATH stays.
	}
}

// mergePath keeps current's order and appends each saved folder not already present.
func mergePath(current string, saved ...string) string {
	seen := map[string]bool{}
	var out []string
	add := func(list string) {
		for _, dir := range strings.Split(list, ";") {
			key := strings.ToLower(strings.TrimRight(strings.TrimSpace(dir), `\/`))
			if key == "" || seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, dir)
		}
	}
	add(current)
	for _, list := range saved {
		add(list)
	}
	return strings.Join(out, ";")
}
