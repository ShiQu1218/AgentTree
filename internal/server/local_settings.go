package server

import (
	"net/http"

	"github.com/ShiQu1218/AgentTree/internal/auth"
	"github.com/ShiQu1218/AgentTree/internal/cloudflare"
	"github.com/ShiQu1218/AgentTree/internal/resolve"
)

type cloudflareResponse struct {
	Machine    string             `json:"machine"`
	Name       string             `json:"name"`
	Configured bool               `json:"configured"`
	SecretSet  bool               `json:"secretSet"`
	Error      string             `json:"error,omitempty"`
	Config     *cloudflare.Config `json:"config,omitempty"`
}

func (s *server) localBrowse(w http.ResponseWriter, r *http.Request) {
	if !auth.IsLoopback(r) {
		auth.Error(w, http.StatusForbidden, "local_only", "Browse folders on this computer's loopback canvas.")
		return
	}
	var body struct {
		Path string `json:"path"`
	}
	if !decode(w, r, &body) {
		return
	}
	listing, err := resolve.BrowseFolder(r.Context(), body.Path)
	if err != nil {
		auth.Error(w, http.StatusBadRequest, "invalid", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, listing)
}

func (s *server) cloudflareSettings(w http.ResponseWriter, r *http.Request) {
	if !auth.IsLoopback(r) {
		auth.Error(w, http.StatusForbidden, "local_only", "Change connection settings on this computer's loopback canvas.")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if s.o.DataDir == "" {
		auth.Error(w, http.StatusServiceUnavailable, "unavailable", "Connection settings are unavailable.")
		return
	}
	if r.Method == http.MethodPut {
		var body struct {
			Enabled bool               `json:"enabled"`
			Config  *cloudflare.Config `json:"config"`
		}
		if !decode(w, r, &body) {
			return
		}
		if !body.Enabled {
			if err := cloudflare.Remove(s.o.DataDir); err != nil {
				fail(w, err)
				return
			}
		} else {
			if body.Config == nil {
				auth.Error(w, http.StatusBadRequest, "invalid", "Cloudflare configuration is required when enabled.")
				return
			}
			cfg := *body.Config
			if cfg.ClientSecret == "" {
				if existing, err := cloudflare.Load(s.o.DataDir); err == nil && existing != nil {
					cfg.ClientSecret = existing.ClientSecret
				}
			}
			if err := cloudflare.Save(s.o.DataDir, cfg); err != nil {
				auth.Error(w, http.StatusBadRequest, "invalid", err.Error())
				return
			}
		}
	}
	var info Info
	if s.o.Info != nil {
		info = s.o.Info()
	}
	resp := cloudflareResponse{Machine: info.ID, Name: info.Name}
	cfg, err := cloudflare.Load(s.o.DataDir)
	if err != nil {
		resp.Error = err.Error()
	} else if cfg != nil {
		resp.Configured = true
		resp.SecretSet = cfg.ClientSecret != ""
		redacted := *cfg
		redacted.ClientSecret = ""
		resp.Config = &redacted
	}
	writeJSON(w, http.StatusOK, resp)
}
