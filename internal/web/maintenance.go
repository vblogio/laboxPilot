package web

import (
	"context"
	"net/http"
	"os"
	"time"

	"github.com/vLab-BZH/laboxpilot/internal/audit"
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

// --- Journal et enregistrements de sessions ------------------------------------------------

type tracesView struct {
	AuditEntries    int   `json:"auditEntries"`
	AuditBytes      int64 `json:"auditBytes"`
	Console         bool  `json:"console"` // consoles activées (enregistrements disponibles)
	Recordings      int   `json:"recordings"`
	RecordingsBytes int64 `json:"recordingsBytes"`
	Running         int   `json:"running"` // sessions en cours, gardées par la purge
}

func (s *Server) traces() tracesView {
	var v tracesView
	if st, err := os.Stat(s.AuditFile); err == nil {
		v.AuditBytes = st.Size()
	}
	if ev, err := audit.Read(s.AuditFile, 0); err == nil {
		v.AuditEntries = len(ev)
	}
	if s.Recordings != nil {
		v.Console = true
		if all, err := s.Recordings.List(); err == nil {
			for _, m := range all {
				if m.State == "running" {
					v.Running++
					continue
				}
				v.Recordings++
				v.RecordingsBytes += m.Bytes
			}
		}
	}
	return v
}

func (s *Server) tracesStats(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.needAdmin(w, r); !ok {
		return
	}
	writeJSON(w, http.StatusOK, s.traces())
}

// purgeTraces vide le journal d'activité et/ou supprime les enregistrements des
// sessions de console terminées. Le journal repart d'une chaîne neuve dont la
// première entrée trace la purge elle-même (qui, quand, combien).
func (s *Server) purgeTraces(w http.ResponseWriter, r *http.Request) {
	c, ok := s.needAdmin(w, r)
	if !ok {
		return
	}
	var req struct {
		Audit      bool `json:"audit"`
		Recordings bool `json:"recordings"`
	}
	if !decode(w, r, &req) {
		return
	}
	if !req.Audit && !req.Recordings {
		writeErr(w, http.StatusBadRequest, "rien à purger")
		return
	}
	args := map[string]any{}
	var errs []error
	if req.Recordings && s.Recordings != nil {
		n, freed, err := s.Recordings.Purge()
		args["recordings"], args["freedBytes"] = n, freed
		if err != nil {
			errs = append(errs, err)
		}
	}
	if req.Audit {
		n, err := s.Audit.Reset()
		args["auditEntries"] = n
		if err != nil {
			errs = append(errs, err)
		}
	}
	var err error
	if len(errs) > 0 {
		err = errs[0]
	}
	s.Record(c, "ui:maintenance.traces", "", args, err)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "purge incomplète : "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"purged": args, "traces": s.traces()})
}
