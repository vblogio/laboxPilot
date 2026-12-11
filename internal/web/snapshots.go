package web

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/vLab-BZH/laboxpilot/internal/instances"
)

// Snapshots d'instance (docker commit de la couche inscriptible). Droits : le
// propriétaire de l'instance (ou un administrateur) prend, restaure et
// supprime ses snapshots ; un snapshot d'instance supprimée reste visible de
// son propriétaire (label laboxpilot.owner) et des administrateurs, pour
// recréer une instance à partir de lui.

type snapshotsResponse struct {
	Max       int                  `json:"max"`
	Snapshots []instances.Snapshot `json:"snapshots"`
}

// canSeeSnapshot : administrateur, propriétaire du snapshot, ou instance d'origine visible.
func (s *Server) canSeeSnapshot(c Caller, sn instances.Snapshot) bool {
	if c.Admin || (sn.Owner != "" && sn.Owner == c.ID) {
		return true
	}
	i, ok := s.Instances.Get(sn.Instance)
	return ok && c.CanSee(i)
}

// snapshotAllowed vérifie que ref existe et que l'appelant y a droit (404 sinon).
func (s *Server) snapshotAllowed(w http.ResponseWriter, r *http.Request, c Caller, ref string) bool {
	sn, err := s.Instances.FindSnapshot(r.Context(), ref)
	if err != nil && !errors.Is(err, instances.ErrInvalid) {
		instanceErr(w, err)
		return false
	}
	if err != nil || !s.canSeeSnapshot(c, sn) {
		writeErr(w, http.StatusNotFound, "snapshot introuvable")
		return false
	}
	return true
}

func (s *Server) listInstanceSnapshots(w http.ResponseWriter, r *http.Request) {
	inst, _, ok := s.Instance(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	list, err := s.Instances.Snapshots(ctx, inst.Name)
	if err != nil {
		instanceErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, snapshotsResponse{Max: s.Instances.MaxSnapshots(), Snapshots: list})
}

// listSnapshots renvoie tous les snapshots visibles, y compris ceux d'instances
// supprimées (formulaire de création).
func (s *Server) listSnapshots(w http.ResponseWriter, r *http.Request) {
	c, ok := s.need(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	list, err := s.Instances.AllSnapshots(ctx)
	if err != nil {
		instanceErr(w, err)
		return
	}
	out := []instances.Snapshot{}
	for _, sn := range list {
		if s.canSeeSnapshot(c, sn) {
			out = append(out, sn)
		}
	}
	writeJSON(w, http.StatusOK, snapshotsResponse{Max: s.Instances.MaxSnapshots(), Snapshots: out})
}

func (s *Server) createSnapshot(w http.ResponseWriter, r *http.Request) {
	inst, c, ok := s.Instance(w, r)
	if !ok {
		return
	}
	var req struct {
		Note string `json:"note"`
	}
	if !decode(w, r, &req) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), snapshotTimeout)
	defer cancel()
	sn, err := s.Instances.CreateSnapshot(ctx, inst.Name, req.Note)
	args := map[string]any{}
	if err == nil {
		args["snapshot"] = sn.Ref
	}
	s.Record(c, "ui:snapshot.create", inst.Name, args, err)
	if err != nil {
		instanceErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, sn)
}

// restorePlan liste ce que restaurerait un snapshot de l'instance (time navigator).
func (s *Server) restorePlan(w http.ResponseWriter, r *http.Request) {
	inst, _, ok := s.Instance(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	p, err := s.Instances.RestorePlan(ctx, inst.Name, r.URL.Query().Get("ref"))
	if err != nil {
		instanceErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

type restoreResponse struct {
	instanceView
	Restore *instances.RestoreResult `json:"restore,omitempty"`
}

// restoreSnapshot recrée le conteneur depuis un snapshot de l'instance. Full :
// restauration complète (time navigator), configuration enregistrée comprise ;
// sinon, système de fichiers seulement avec la configuration courante.
func (s *Server) restoreSnapshot(w http.ResponseWriter, r *http.Request) {
	inst, c, ok := s.Instance(w, r)
	if !ok {
		return
	}
	var req struct {
		Ref              string `json:"ref"`
		Full             bool   `json:"full"`
		RecreateNetworks bool   `json:"recreateNetworks"`
		Start            bool   `json:"start"`
		KeepResources    bool   `json:"keepResources"`
	}
	if !decode(w, r, &req) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), snapshotTimeout)
	defer cancel()
	if req.Full {
		res, err := s.Instances.RestoreFull(ctx, inst.Name, req.Ref, instances.RestoreOptions{
			Admin: c.Admin, User: c.ID, RecreateNetworks: req.RecreateNetworks, Start: req.Start, KeepResources: req.KeepResources})
		s.Record(c, "ui:snapshot.restore", inst.Name, map[string]any{"snapshot": req.Ref, "full": true, "keepResources": req.KeepResources,
			"applied": res.Applied, "skipped": res.Skipped, "recreatedNetworks": res.Recreated}, err)
		if err != nil {
			instanceErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, restoreResponse{instanceView: s.view(ctx, res.Instance), Restore: &res})
		return
	}
	updated, err := s.Instances.RestoreSnapshot(ctx, inst.Name, req.Ref)
	s.Record(c, "ui:snapshot.restore", inst.Name, map[string]any{"snapshot": req.Ref}, err)
	if err != nil {
		instanceErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.view(ctx, updated))
}

func (s *Server) deleteSnapshot(w http.ResponseWriter, r *http.Request) {
	c, ok := s.need(w, r)
	if !ok {
		return
	}
	ref := r.URL.Query().Get("ref")
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	sn, err := s.Instances.FindSnapshot(ctx, ref)
	if err == nil && !s.canSeeSnapshot(c, sn) {
		err = instances.ErrNotFound
	}
	if errors.Is(err, instances.ErrInvalid) || errors.Is(err, instances.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "snapshot introuvable")
		return
	}
	if err == nil {
		err = s.Instances.DeleteSnapshot(ctx, ref)
	}
	s.Record(c, "ui:snapshot.delete", sn.Instance, map[string]any{"snapshot": ref}, err)
	if err != nil {
		instanceErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// snapshotTimeout borne les opérations de snapshot (commit d'une grosse couche).
const snapshotTimeout = 5 * time.Minute
