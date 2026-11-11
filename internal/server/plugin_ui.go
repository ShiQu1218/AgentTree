package server

import (
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const pluginUICSP = "sandbox allow-scripts; default-src 'self' 'unsafe-inline' data: blob:; connect-src 'none'; frame-ancestors 'self'"

var pluginNamePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

func uiHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Security-Policy", pluginUICSP)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
}

func validUIPath(name string) bool {
	return fs.ValidPath(name) && !strings.ContainsAny(name, `\:`)
}

func (s *server) pluginUI(w http.ResponseWriter, r *http.Request) {
	uiHeaders(w)
	name, path := r.PathValue("plugin"), r.PathValue("path")
	if s.o.DataDir == "" || !pluginNamePattern.MatchString(name) || !validUIPath(path) {
		http.NotFound(w, r)
		return
	}
	// Constrain each directory open too: a linked plugin or UI folder cannot escape.
	plugins, err := os.OpenRoot(filepath.Join(s.o.DataDir, "plugins"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer plugins.Close()
	plugin, err := plugins.OpenRoot(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer plugin.Close()
	ui, err := plugin.OpenRoot("ui")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer ui.Close()
	file, err := ui.Open(path)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	http.ServeContent(w, r, info.Name(), info.ModTime(), file)
}
