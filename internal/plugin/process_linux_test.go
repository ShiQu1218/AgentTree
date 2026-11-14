package plugin

import (
	"bytes"
	"os"
	"strconv"
	"syscall"
)

// processAlive treats a zombie as gone: a killed daemonized engine is
// reparented and stays a zombie until its new parent reaps it.
func processAlive(pid int) bool {
	if syscall.Kill(pid, 0) != nil {
		return false
	}
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	// The state follows the parenthesised command name, which may contain spaces.
	end := bytes.LastIndexByte(stat, ')')
	return end < 0 || end+2 >= len(stat) || stat[end+2] != 'Z'
}
