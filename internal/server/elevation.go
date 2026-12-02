package server

import (
	"net/http"

	"github.com/ShiQu1218/AgentTree/internal/auth"
)

// elevation reports and changes the Windows elevated mode. Like the other local settings it has
// no /m/ route and refuses anything but this machine's authenticated loopback canvas, so a peer
// can never raise this computer's rights.
func (s *server) elevation(w http.ResponseWriter, r *http.Request) {
	if !auth.IsLoopback(r) {
		auth.Error(w, http.StatusForbidden, "local_only", "Change administrator mode on this computer's loopback canvas.")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if s.o.Elevation == nil {
		auth.Error(w, http.StatusServiceUnavailable, "unavailable", "Administrator mode is not available.")
		return
	}
	status := s.o.Elevation()
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusOK, status)
		return
	}
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.Enabled == nil {
		auth.Error(w, http.StatusBadRequest, "invalid", "Specify enabled.")
		return
	}
	if !status.Supported || s.o.SetElevation == nil {
		auth.Error(w, http.StatusConflict, "unsupported", "Administrator mode needs Windows and an administrator account.")
		return
	}
	// The change runs in a separate process behind a UAC prompt and restarts this daemon.
	if err := s.o.SetElevation(*body.Enabled); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, status)
}
