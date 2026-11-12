package server

import (
	"net/http"

	"github.com/ShiQu1218/AgentTree/internal/access"
	"github.com/ShiQu1218/AgentTree/internal/auth"
)

func (s *server) accessSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPatch && (!auth.IsLoopback(r) || r.PathValue("machine") != "" && r.PathValue("machine") != s.o.Info().ID) {
		auth.Error(w, 403, "local_only", "Change access settings on this computer's loopback canvas.")
		return
	}
	if s.o.Access == nil {
		http.NotFound(w, r)
		return
	}
	if r.Method == http.MethodPatch {
		var settings access.Settings
		if !decode(w, r, &settings) {
			return
		}
		if err := s.o.Access.SetSettings(settings); err != nil {
			auth.Error(w, 400, "invalid", err.Error())
			return
		}
	}
	writeJSON(w, 200, s.o.Access.Settings())
}

func (s *server) accessGrant(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.o.Access == nil {
		http.NotFound(w, r)
		return
	}
	if r.Method == http.MethodDelete {
		if err := s.o.Access.Revoke(r.PathValue("token")); err != nil {
			fail(w, err)
			return
		}
		w.WriteHeader(204)
		return
	}
	var body struct {
		Consumer access.ConsumerRef `json:"consumer"`
	}
	if !decode(w, r, &body) {
		return
	}
	caller := ""
	if auth.IsLoopback(r) {
		caller = s.o.Info().ID
	} else if s.o.PeerMachine != nil {
		caller = s.o.PeerMachine(r.RemoteAddr)
	}
	if caller == "" || body.Consumer.Machine != caller {
		auth.Error(w, 403, "consumer_identity", "Access grants must belong to the calling computer.")
		return
	}
	token, err := s.o.Access.Grant(body.Consumer)
	if err != nil {
		auth.Error(w, 400, "invalid", "Cannot create access grant. Check its consumer and the data folder.")
		return
	}
	writeJSON(w, 200, map[string]string{"token": token})
}

func (s *server) accessMCP(w http.ResponseWriter, r *http.Request) {
	if s.o.Access == nil {
		http.NotFound(w, r)
		return
	}
	s.o.Access.ServeHTTP(w, r)
}
