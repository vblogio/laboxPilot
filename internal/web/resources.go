package web

import (
	"net/http"
)

// setResources change à chaud la mémoire, les vCPU et les processus d'une
// instance (docker update, sans recréation). Utilisateurs et administrateurs,
// dans les bornes en vigueur (Paramètres › Général).
func (s *Server) setResources(w http.ResponseWriter, r *http.Request) {
	inst, c, ok := s.Instance(w, r)
	if !ok {
		return
	}
	var req struct {
		MemoryMB int     `json:"memoryMB"`
		CPUs     float64 `json:"cpus"`
		Pids     int64   `json:"pids"`
	}
	if !decode(w, r, &req) {
		return
	}
	updated, err := s.Instances.SetResources(r.Context(), inst.Name, req.MemoryMB, req.CPUs, req.Pids)
	s.Record(c, "ui:instance.resources", inst.Name, map[string]any{"memoryMB": req.MemoryMB, "cpus": req.CPUs, "pids": req.Pids,
		"before": map[string]any{"memoryMB": inst.MemoryMB, "cpus": inst.CPUs, "pids": inst.Pids}}, err)
	if err != nil {
		instanceErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.view(r.Context(), updated))
}

// setLimits règle les maximums de mémoire et de vCPU par instance
// (administrateurs ; 0 : automatique, d'après l'hôte Docker).
func (s *Server) setLimits(w http.ResponseWriter, r *http.Request) {
	c, ok := s.need(w, r)
	if !ok {
		return
	}
	if !c.Admin {
		writeErr(w, http.StatusForbidden, "réservé aux administrateurs")
		return
	}
	var req struct {
		MaxMemoryMB int     `json:"maxMemoryMB"`
		MaxCPUs     float64 `json:"maxCPUs"`
	}
	if !decode(w, r, &req) {
		return
	}
	l, err := s.Instances.SetLimits(r.Context(), req.MaxMemoryMB, req.MaxCPUs)
	s.Record(c, "ui:settings.limits", "", map[string]any{"maxMemoryMB": req.MaxMemoryMB, "maxCPUs": req.MaxCPUs}, err)
	if err != nil {
		instanceErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, l)
}
