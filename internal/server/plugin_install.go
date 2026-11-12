package server

import (
	"net/http"

	"github.com/ShiQu1218/AgentTree/internal/auth"
)

func (s *server) installPlugin(w http.ResponseWriter, r *http.Request) {
	if !s.remotePluginAllowed(w, r) {
		return
	}
	var body struct {
		URL     string `json:"url"`
		Commit  string `json:"commit"`
		Replace bool   `json:"replace"`
	}
	if !decode(w, r, &body) {
		return
	}
	if s.o.InstallPlugin == nil {
		auth.Error(w, http.StatusServiceUnavailable, "unavailable", "Plugin installation is unavailable.")
		return
	}
	info, err := s.o.InstallPlugin(r.Context(), body.URL, body.Commit, body.Replace)
	if err != nil {
		auth.Error(w, http.StatusBadRequest, "install_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *server) uninstallPlugin(w http.ResponseWriter, r *http.Request) {
	if !s.remotePluginAllowed(w, r) {
		return
	}
	name := r.PathValue("name")
	if !pluginNamePattern.MatchString(name) {
		auth.Error(w, http.StatusBadRequest, "invalid", "The plugin name is invalid.")
		return
	}
	if s.o.UninstallPlugin == nil {
		auth.Error(w, http.StatusServiceUnavailable, "unavailable", "Plugin removal is unavailable.")
		return
	}
	if err := s.o.UninstallPlugin(name); err != nil {
		auth.Error(w, http.StatusBadRequest, "uninstall_failed", err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) remotePluginAllowed(w http.ResponseWriter, r *http.Request) bool {
	if auth.IsLoopback(r) || s.o.Access != nil && s.o.Access.Settings().AllowRemotePluginInstall {
		return true
	}
	auth.Error(w, 403, "remote_plugins_disabled", "Enable Allow remote plugin install on this computer's loopback canvas to install or remove plugins remotely.")
	return false
}
