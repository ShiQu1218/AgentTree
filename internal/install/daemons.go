package install

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/shirou/gopsutil/v4/process"
)

// isDaemon reports whether a process is a daemon ("<installed> run") that must stop
// before installed is replaced. It never matches this process or its parent, such as
// the "agenttree update" that started this install.
func isDaemon(pid, self, parent int32, exe string, args []string, installed string, samePath func(a, b string) bool) bool {
	if pid == self || pid == parent || len(args) < 2 || args[1] != "run" {
		return false
	}
	// Linux reports a replaced binary as "<path> (deleted)".
	exe = strings.TrimSuffix(exe, " (deleted)")
	return samePath(filepath.Clean(exe), filepath.Clean(installed))
}

// daemonProcesses lists the running daemons started from installed.
func daemonProcesses(installed string, samePath func(a, b string) bool) []*process.Process {
	return daemonProcessesExcept(installed, samePath, int32(os.Getppid()))
}

// daemonProcessesExcept lists the running daemons started from installed, skipping this
// process and parent. A parent of -1 skips no parent, for a helper that a daemon started.
func daemonProcessesExcept(installed string, samePath func(a, b string) bool, parent int32) []*process.Process {
	procs, err := process.Processes()
	if err != nil {
		return nil
	}
	self := int32(os.Getpid())
	var daemons []*process.Process
	for _, p := range procs {
		if p.Pid == self || p.Pid == parent {
			continue
		}
		exe, err := p.Exe()
		if err != nil {
			continue
		}
		args, err := p.CmdlineSlice()
		if err == nil && isDaemon(p.Pid, self, parent, exe, args, installed, samePath) {
			daemons = append(daemons, p)
		}
	}
	return daemons
}
