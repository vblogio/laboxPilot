package web

import (
	"context"
	"net/http"
	"time"

	"github.com/vLab-BZH/laboxpilot/internal/instances"
)

// Adresses d'exposition des ports : liste nommée lue par tout compte connecté
// (sélecteurs d'adresse, avec la dernière détection faite au démarrage),
// modifiée et détectée à nouveau par les administrateurs.

func (s *Server) listHostAddrs(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.need(w, r); !ok {
		return
	}
	list, err := s.Instances.HostAddrs()
	if err != nil {
		instanceErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"addresses": list, "scan": s.Instances.LastHostScan()})
}

func (s *Server) setHostAddrs(w http.ResponseWriter, r *http.Request) {
	c, ok := s.need(w, r)
	if !ok {
		return
	}
	if !c.Admin {
		writeErr(w, http.StatusForbidden, "réservé aux administrateurs")
		return
	}
	var req struct {
		Addresses []instances.HostAddr `json:"addresses"`
	}
	if !decode(w, r, &req) {
		return
	}
	list, err := s.Instances.SetHostAddrs(req.Addresses)
	args := map[string]any{"addresses": req.Addresses}
	s.Record(c, "ui:settings.host-addresses", "", args, err)
	if err != nil {
		instanceErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"addresses": list})
}

func (s *Server) detectHostAddrs(w http.ResponseWriter, r *http.Request) {
	c, ok := s.need(w, r)
	if !ok {
		return
	}
	if !c.Admin {
		writeErr(w, http.StatusForbidden, "réservé aux administrateurs")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	list, err := s.Instances.DetectHostAddrs(ctx)
	if err != nil {
		instanceErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"detected": list})
}
