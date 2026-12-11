package instances

// Maintenance : inventaire et purge de ce qui reste sur l'hôte Docker sans
// instance pour s'en servir (instance supprimée sans purge, échec en cours de
// création, réseau partagé abandonné...). Seuls les objets de laBoxPilot sont
// considérés : images laboxpilot-snap/*, volumes laboxpilot-*, réseaux et
// conteneurs portant le label laboxpilot.managed=true.

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/vLab-BZH/laboxpilot/internal/docker"
)

// Types d'éléments orphelins.
const (
	OrphanSnapshot  = "snapshot"  // snapshot d'une instance supprimée, sur lequel rien ne tourne
	OrphanVolume    = "volume"    // volume laboxpilot-* monté par aucune instance, sans instance d'origine
	OrphanNetwork   = "network"   // réseau propre d'une instance supprimée
	OrphanShared    = "shared"    // réseau partagé auquel aucune instance n'est reliée
	OrphanContainer = "container" // conteneur laBoxPilot sans instance
	OrphanInstance  = "instance"  // instance dont le conteneur a disparu
)

// Orphan est un élément sans instance pour s'en servir.
type Orphan struct {
	Kind     string     `json:"kind"`
	Name     string     `json:"name"`               // référence du snapshot, nom du volume, du réseau, du conteneur ou de l'instance
	Instance string     `json:"instance,omitempty"` // instance d'origine, si connue
	Owner    string     `json:"owner,omitempty"`
	Detail   string     `json:"detail"`
	Size     int64      `json:"size"` // octets ; -1 : inconnue
	Created  *time.Time `json:"created,omitempty"`
	// Suggested : à purger a priori (faux pour un réseau partagé inutilisé ou
	// une instance sans conteneur, qui peuvent être voulus).
	Suggested bool `json:"suggested"`
}

// OrphanRef désigne un élément à purger.
type OrphanRef struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

// PurgeResult décrit le résultat de la purge d'un élément.
type PurgeResult struct {
	OrphanRef
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// Orphans inventorie les éléments orphelins.
func (m *Manager) Orphans(ctx context.Context) ([]Orphan, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.reload(); err != nil {
		return nil, err
	}
	return m.orphans(ctx)
}

// orphans : Orphans, verrou tenu et liste chargée.
func (m *Manager) orphans(ctx context.Context) ([]Orphan, error) {
	out := []Orphan{}
	exists := map[string]bool{}
	for _, i := range m.list {
		exists[i.Name] = true
	}

	// Snapshots d'instances supprimées sur lesquels ne tourne aucune instance.
	snaps, err := m.listSnapshots(ctx, "", false)
	if err != nil {
		return nil, err
	}
	for _, s := range snaps {
		if exists[s.Instance] || len(s.UsedBy) > 0 {
			continue
		}
		o := Orphan{Kind: OrphanSnapshot, Name: s.Ref, Instance: s.Instance, Owner: s.Owner, Size: -1, Suggested: true,
			Detail: fmt.Sprintf("instance %s supprimée ; snapshot %s", s.Instance, map[string]string{SnapshotAuto: "automatique", SnapshotManual: "manuel"}[s.Kind])}
		if s.Note != "" {
			o.Detail += " · " + s.Note
		}
		created := s.Created
		o.Created = &created
		if n, err := m.eng.LayerSize(ctx, s.Ref); err == nil {
			o.Size = n
		}
		out = append(out, o)
	}

	// Volumes laboxpilot-* montés par aucune instance et sans instance
	// existante à laquelle ils pourraient revenir (laboxpilot-<instance>-...).
	vols, err := m.eng.ListVolumes(ctx, "laboxpilot-")
	if err != nil {
		return nil, err
	}
	used := map[string]bool{}
	for _, i := range m.list {
		if w := i.WorkMount(); w.Type == "volume" {
			used[w.Source] = true
		}
		for _, mt := range i.Mounts {
			if mt.Type == "volume" {
				used[mt.Source] = true
			}
		}
	}
	for _, v := range vols {
		if used[v] || slices.ContainsFunc(m.list, func(i *Instance) bool { return strings.HasPrefix(v, MountVolumePrefix(i.Name)) }) {
			continue
		}
		o := Orphan{Kind: OrphanVolume, Name: v, Size: -1, Suggested: true, Detail: "volume supplémentaire d'une instance supprimée"}
		if workVolumeRe.MatchString(v) {
			o.Instance = strings.TrimSuffix(strings.TrimPrefix(v, "laboxpilot-"), "-work")
			o.Detail = "volume /work de l'instance " + o.Instance + " supprimée sans purge (fichiers de travail)"
		}
		out = append(out, o)
	}

	// Réseaux : réseau propre d'une instance supprimée ; réseau partagé sans
	// aucune instance reliée.
	nets, err := m.eng.ListNetworks(ctx, ManagedLabel, "true")
	if err != nil {
		return nil, err
	}
	for _, n := range nets {
		inst := n.Labels[InstanceLabel]
		if inst != "" {
			if !exists[inst] {
				out = append(out, Orphan{Kind: OrphanNetwork, Name: n.Name, Instance: inst, Size: -1, Suggested: true,
					Detail: "réseau propre de l'instance " + inst + " supprimée" + subnetNote(n.Subnet)})
			}
			continue
		}
		if slices.ContainsFunc(m.list, func(i *Instance) bool { return slices.Contains(i.Networks, n.Name) }) {
			continue
		}
		info, err := m.eng.InspectNetwork(ctx, n.Name)
		if err != nil || len(info.Members) > 0 {
			continue
		}
		out = append(out, Orphan{Kind: OrphanShared, Name: n.Name, Owner: n.Labels[OwnerLabel], Size: -1,
			Detail: "réseau partagé auquel aucune instance n'est reliée" + subnetNote(n.Subnet)})
	}

	// Conteneurs laBoxPilot sans instance (reste d'un échec), et instances
	// dont le conteneur a disparu.
	ctrs, err := m.eng.ListContainers(ctx, ManagedLabel, "true")
	if err != nil {
		return nil, err
	}
	for _, c := range ctrs {
		inst := c.Labels[InstanceLabel]
		if inst == "" || exists[inst] && c.Name == ContainerName(inst) {
			continue
		}
		out = append(out, Orphan{Kind: OrphanContainer, Name: c.Name, Instance: inst, Size: -1, Suggested: true,
			Detail: "conteneur sans instance (" + c.State + ")"})
	}
	for _, i := range m.list {
		if _, err := m.eng.Inspect(ctx, ContainerName(i.Name)); docker.IsNotFound(err) {
			out = append(out, Orphan{Kind: OrphanInstance, Name: i.Name, Instance: i.Name, Owner: i.Owner, Size: -1,
				Detail: "instance dont le conteneur a disparu (supprimée de la liste, volumes et snapshots gardés)"})
		}
	}

	order := map[string]int{OrphanInstance: 0, OrphanContainer: 1, OrphanSnapshot: 2, OrphanVolume: 3, OrphanNetwork: 4, OrphanShared: 5}
	sort.SliceStable(out, func(a, b int) bool {
		if out[a].Kind != out[b].Kind {
			return order[out[a].Kind] < order[out[b].Kind]
		}
		return out[a].Name < out[b].Name
	})
	return out, nil
}

func subnetNote(s string) string {
	if s == "" {
		return ""
	}
	return " (" + s + ")"
}

// Purge supprime les éléments demandés, s'ils sont toujours orphelins au
// moment de la purge (l'inventaire est refait : rien d'utilisé n'est supprimé).
// Chaque élément a son résultat ; un échec n'arrête pas les suivants.
func (m *Manager) Purge(ctx context.Context, refs []OrphanRef) ([]PurgeResult, error) {
	m.mu.Lock()
	if err := m.reload(); err != nil {
		m.mu.Unlock()
		return nil, err
	}
	cur, err := m.orphans(ctx)
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	res := make([]PurgeResult, 0, len(refs))
	var instances []int // instances à retirer après le verrou (Remove le prend)
	for _, r := range refs {
		pr := PurgeResult{OrphanRef: r}
		if !slices.ContainsFunc(cur, func(o Orphan) bool { return o.Kind == r.Kind && o.Name == r.Name }) {
			pr.Error = "n'est plus orphelin (ou introuvable) : ignoré"
			res = append(res, pr)
			continue
		}
		switch r.Kind {
		case OrphanSnapshot:
			err = m.eng.RemoveImage(ctx, r.Name)
		case OrphanVolume:
			err = m.eng.RemoveVolume(ctx, r.Name)
		case OrphanNetwork, OrphanShared:
			err = m.eng.RemoveNetwork(ctx, r.Name)
		case OrphanContainer:
			err = m.eng.RemoveContainer(ctx, r.Name, true)
		case OrphanInstance:
			instances = append(instances, len(res))
			res = append(res, pr)
			continue
		}
		pr.OK = err == nil
		if err != nil {
			pr.Error = err.Error()
		}
		res = append(res, pr)
	}
	m.mu.Unlock()
	for _, k := range instances {
		err := m.Remove(ctx, res[k].Name, false)
		res[k].OK = err == nil
		if err != nil {
			res[k].Error = err.Error()
		}
	}
	return res, nil
}
