package web

import (
	"context"
	"net/http"
	"time"

	"github.com/vLab-BZH/laboxpilot/internal/instances"
)

// Maintenance (administrateurs) : inventaire des éléments orphelins de
// laBoxPilot sur l'hôte Docker et purge d'une sélection.

func (s *Server) listOrphans(w http.ResponseWriter, r *http.Request) {
	c, ok := s.need(w, r)
	if !ok {
		return
	}
	if !c.Admin {
		writeErr(w, http.StatusForbidden, "maintenance réservée aux administrateurs")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	list, err := s.Instances.Orphans(ctx)
	if err != nil {
		instanceErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"orphans": list})
}

func (s *Server) purgeOrphans(w http.ResponseWriter, r *http.Request) {
	c, ok := s.need(w, r)
	if !ok {
		return
	}
	if !c.Admin {
		writeErr(w, http.StatusForbidden, "maintenance réservée aux administrateurs")
		return
	}
	var req struct {
		Items []instances.OrphanRef `json:"items"`
	}
	if !decode(w, r, &req) {
		return
	}
	if len(req.Items) == 0 {
		writeErr(w, http.StatusBadRequest, "aucun élément à purger")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	res, err := s.Instances.Purge(ctx, req.Items)
	removed, failed := []string{}, []string{}
	for _, p := range res {
		if p.OK {
			removed = append(removed, p.Kind+":"+p.Name)
		} else {
			failed = append(failed, p.Kind+":"+p.Name+" ("+p.Error+")")
		}
	}
	args := map[string]any{"removed": removed}
	if len(failed) > 0 {
		args["failed"] = failed
	}
	s.Record(c, "ui:maintenance.purge", "", args, err)
	if err != nil {
		instanceErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": res})
}
