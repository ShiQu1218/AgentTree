// Package winpath rejects Windows paths that leave the local file system.
package winpath

import (
	"runtime"
	"strings"
)

// Local reports whether path stays on local Windows volumes: no UNC, device or
// NT object paths, alternate data streams or reserved device names, so opening
// it cannot make Windows authenticate to a remote SMB host. Always true off Windows.
func Local(path string) bool {
	if runtime.GOOS != "windows" {
		return true
	}
	slashed := strings.ReplaceAll(path, "/", `\`)
	if strings.HasPrefix(slashed, `\\`) || strings.HasPrefix(slashed, `\??\`) {
		return false
	}
	for i, c := range path {
		if c < 32 || strings.ContainsRune(`<>"|?*`, c) || c == ':' && i != 1 {
			return false
		}
	}
	if len(slashed) > 1 && slashed[1] == ':' {
		slashed = slashed[2:] // so C:CON is checked as CON
	}
	for _, part := range strings.Split(slashed, `\`) {
		if part == "" || part == "." || part == ".." {
			continue
		}
		if reserved(part) || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
			return false
		}
	}
	return true
}

func reserved(part string) bool {
	base := []rune(strings.ToUpper(strings.SplitN(part, ".", 2)[0]))
	switch string(base) {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return true
	}
	return len(base) == 4 && (string(base[:3]) == "COM" || string(base[:3]) == "LPT") && strings.ContainsRune("123456789¹²³", base[3])
}
