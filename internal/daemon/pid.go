package daemon

import (
	"errors"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/shirou/gopsutil/v4/process"
)

var errNotRunning = errors.New("AgentTree is not running; another program is using port 7717")

func writePID(dir string) (func(), error) {
	path := filepath.Join(dir, "agenttree.pid")
	raw := []byte(strconv.Itoa(os.Getpid()))
	if err := os.WriteFile(path+".tmp", raw, 0600); err != nil {
		return nil, err
	}
	if err := os.Chmod(path+".tmp", 0600); err != nil {
		return nil, err
	}
	if err := os.Rename(path+".tmp", path); err != nil {
		return nil, err
	}
	return func() {
		if current, err := os.ReadFile(path); err == nil && string(current) == string(raw) {
			_ = os.Remove(path)
		}
	}, nil
}

// removeStaleMCPConfigs deletes session MCP configs (they embed live grant URLs)
// left by a daemon that was killed; no session runs yet, so none are in use.
func removeStaleMCPConfigs(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		log.Printf("scan for stale MCP configs: %v", err)
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.Type().IsRegular() && strings.HasPrefix(name, "mcp-") && strings.HasSuffix(name, ".json") {
			if err := os.Remove(filepath.Join(dir, name)); err != nil {
				log.Printf("remove stale MCP config %s: %v", name, err)
			}
		}
	}
}

// CheckRunning verifies the PID before the browser is given the loopback token.
func CheckRunning(dir string) error {
	raw, err := os.ReadFile(filepath.Join(dir, "agenttree.pid"))
	if err != nil {
		return errNotRunning
	}
	return checkPID(raw, func(pid int32) (string, error) {
		p, err := process.NewProcess(pid)
		if err != nil {
			return "", err
		}
		alive, err := p.IsRunning()
		if err != nil || !alive {
			return "", errNotRunning
		}
		return p.Exe()
	})
}

func checkPID(raw []byte, executable func(int32) (string, error)) error {
	pid, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 32)
	if err != nil || pid <= 0 {
		return errNotRunning
	}
	exe, err := executable(int32(pid))
	name := strings.ToLower(filepath.Base(strings.ReplaceAll(exe, `\`, "/")))
	if err != nil || (name != "agenttree" && name != "agenttree.exe") {
		return errNotRunning
	}
	return nil
}
