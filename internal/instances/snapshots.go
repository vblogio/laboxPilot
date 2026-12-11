package instances

// Snapshots d'instance : « docker commit » de la couche inscriptible du
// conteneur en une image laboxpilot-snap/<instance>:<date>. Une restauration
// recrée le conteneur depuis cette image avec la configuration courante de
// l'instance (ports, réseaux, /work, ressources). Les volumes (/work) et l'état
// d'exécution (processus, mémoire) ne sont pas capturés : les services se
// relancent au démarrage du conteneur.
//
// Un snapshot automatique est pris avant chaque recréation (ports, accès root,
// restauration) pour que les paquets installés ne soient plus perdus : le
// nouveau conteneur part de ce snapshot. Chaque commit ajoute une couche à
// l'image ; les snapshots sont gardés après la suppression de l'instance (sauf
// purge) et peuvent servir à créer une nouvelle instance (clonage).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/vLab-BZH/laboxpilot/internal/docker"
)

// Labels des images de snapshot.
const (
	SnapshotLabel     = "laboxpilot.snapshot"      // "true"
	SnapshotKindLabel = "laboxpilot.snapshot.kind" // manual ou auto
	SnapshotNoteLabel = "laboxpilot.snapshot.note"
	OwnerLabel        = "laboxpilot.owner"
	DistroLabel       = "laboxpilot.distro"
)

// Types de snapshot.
const (
	SnapshotManual = "manual"
	SnapshotAuto   = "auto"
)

// DefaultMaxSnapshots : nombre de snapshots gardés par instance (SNAPSHOT_MAX).
const DefaultMaxSnapshots = 5

// snapshotRepoPrefix : dépôt des images de snapshot, distinct de celui des
// images de base (laboxpilot/debian...) pour qu'aucun nom d'instance n'y touche.
const snapshotRepoPrefix = "laboxpilot-snap/"

// SnapshotRepo renvoie le dépôt Docker des snapshots d'une instance.
func SnapshotRepo(name string) string { return snapshotRepoPrefix + name }

// IsSnapshotRef indique une image de snapshot laBoxPilot.
func IsSnapshotRef(ref string) bool { return strings.HasPrefix(ref, snapshotRepoPrefix) }

// Snapshot est une image de snapshot d'instance.
type Snapshot struct {
	Ref      string    `json:"ref"` // laboxpilot-snap/<instance>:<tag>
	Instance string    `json:"instance"`
	Tag      string    `json:"tag"`
	Kind     string    `json:"kind"` // manual ou auto
	Note     string    `json:"note,omitempty"`
	Owner    string    `json:"owner,omitempty"`
	Distro   string    `json:"distro,omitempty"`
	Created  time.Time `json:"created"`
	// Size : taille de la couche ajoutée par le commit (-1 : inconnue).
	Size int64 `json:"size"`
	// UsedBy : instances dont le conteneur tourne sur cette image.
	UsedBy []string `json:"usedBy"`
	// Config : configuration de l'instance à la prise (nil : snapshot
	// antérieur au time navigator, restaurable en fichiers seulement).
	Config *SnapConfig `json:"config,omitempty"`
}

// Snapshotter est la partie de Docker dont les snapshots ont besoin.
type Snapshotter interface {
	Commit(ctx context.Context, container, repo, tag string, labels map[string]string) (string, error)
	ListImages(ctx context.Context, labels ...string) ([]docker.Image, error)
	LayerSize(ctx context.Context, ref string) (int64, error)
	RemoveImage(ctx context.Context, ref string) error
}

// MaxNoteLen borne la note d'un snapshot.
const MaxNoteLen = 200

// SetMaxSnapshots fixe le nombre de snapshots gardés par instance (au moins 1).
func (m *Manager) SetMaxSnapshots(n int) {
	if n < 1 {
		n = DefaultMaxSnapshots
	}
	m.maxSnap = n
}

// MaxSnapshots renvoie le nombre de snapshots gardés par instance.
func (m *Manager) MaxSnapshots() int {
	if m.maxSnap < 1 {
		return DefaultMaxSnapshots
	}
	return m.maxSnap
}

// listSnapshots lit les snapshots (d'une instance, ou tous si name est vide),
// du plus récent au plus ancien. Verrou tenu, liste chargée.
func (m *Manager) listSnapshots(ctx context.Context, name string, sizes bool) ([]Snapshot, error) {
	filter := []string{SnapshotLabel + "=true"}
	if name != "" {
		filter = append(filter, InstanceLabel+"="+name)
	}
	imgs, err := m.eng.ListImages(ctx, filter...)
	if err != nil {
		return nil, snapErr(err)
	}
	out := []Snapshot{}
	for _, im := range imgs {
		inst := im.Labels[InstanceLabel]
		for _, ref := range im.RepoTags {
			if !strings.HasPrefix(ref, SnapshotRepo(inst)+":") {
				continue
			}
			s := Snapshot{
				Ref: ref, Instance: inst, Tag: strings.TrimPrefix(ref, SnapshotRepo(inst)+":"),
				Kind: im.Labels[SnapshotKindLabel], Note: im.Labels[SnapshotNoteLabel],
				Owner: im.Labels[OwnerLabel], Distro: im.Labels[DistroLabel],
				Created: time.Unix(im.Created, 0).UTC(), Size: -1, UsedBy: []string{},
				Config: parseSnapConfig(im.Labels[SnapshotConfigLabel]),
			}
			if s.Kind != SnapshotAuto {
				s.Kind = SnapshotManual
			}
			for _, i := range m.list {
				if i.Image == ref {
					s.UsedBy = append(s.UsedBy, i.Name)
				}
			}
			if sizes {
				if n, err := m.eng.LayerSize(ctx, ref); err == nil {
					s.Size = n
				}
			}
			out = append(out, s)
		}
	}
	sort.Slice(out, func(a, b int) bool {
		if !out[a].Created.Equal(out[b].Created) {
			return out[a].Created.After(out[b].Created)
		}
		return out[a].Tag > out[b].Tag
	})
	return out, nil
}

// snapErr explique un refus du proxy Docker (endpoints /commit ou /images non autorisés).
func snapErr(err error) error {
	var de *docker.Error
	if errors.As(err, &de) && de.Status == http.StatusForbidden {
		return fmt.Errorf("%w (le proxy Docker doit autoriser COMMIT et IMAGES : voir docker-compose.yml)", err)
	}
	return err
}

// Snapshots renvoie les snapshots d'une instance, du plus récent au plus ancien.
func (m *Manager) Snapshots(ctx context.Context, name string) ([]Snapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.must(name); err != nil {
		return nil, err
	}
	return m.listSnapshots(ctx, name, true)
}

// AllSnapshots renvoie tous les snapshots, y compris ceux d'instances supprimées.
func (m *Manager) AllSnapshots(ctx context.Context) ([]Snapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.reload(); err != nil {
		return nil, err
	}
	return m.listSnapshots(ctx, "", false)
}

// findSnapshot renvoie le snapshot ref. Verrou tenu, liste chargée.
func (m *Manager) findSnapshot(ctx context.Context, ref string) (Snapshot, error) {
	if !IsSnapshotRef(ref) {
		return Snapshot{}, invalid("snapshot %q inconnu", ref)
	}
	list, err := m.listSnapshots(ctx, "", false)
	if err != nil {
		return Snapshot{}, err
	}
	for _, s := range list {
		if s.Ref == ref {
			return s, nil
		}
	}
	return Snapshot{}, invalid("snapshot %q introuvable", ref)
}

// FindSnapshot renvoie le snapshot ref (contrôle des droits côté interface).
func (m *Manager) FindSnapshot(ctx context.Context, ref string) (Snapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.reload(); err != nil {
		return Snapshot{}, err
	}
	return m.findSnapshot(ctx, ref)
}

// commit prend un snapshot du conteneur de i. Verrou tenu.
func (m *Manager) commit(ctx context.Context, i *Instance, kind, note string, existing []Snapshot) (string, error) {
	tag := m.now().UTC().Format("20060102-150405")
	for n, base := 2, tag; slices.ContainsFunc(existing, func(s Snapshot) bool { return s.Tag == tag }); n++ {
		tag = fmt.Sprintf("%s-%d", base, n)
	}
	distro := i.Distro
	labels := map[string]string{
		ManagedLabel: "true", InstanceLabel: i.Name, SnapshotLabel: "true",
		SnapshotKindLabel: kind, OwnerLabel: i.Owner, DistroLabel: distro,
	}
	// Note toujours posée (vide comprise) : ne pas hériter de celle du snapshot parent.
	labels[SnapshotNoteLabel] = note
	for k, v := range m.snapLabels {
		labels[k] = v
	}
	// Configuration à la prise (time navigator) ; toujours posée, pour ne pas
	// hériter de celle du snapshot dont part le conteneur.
	if b, err := json.Marshal(m.snapConfig(ctx, i)); err == nil {
		labels[SnapshotConfigLabel] = string(b)
	}
	if _, err := m.eng.Commit(ctx, ContainerName(i.Name), SnapshotRepo(i.Name), tag, labels); err != nil {
		return "", snapErr(err)
	}
	return SnapshotRepo(i.Name) + ":" + tag, nil
}

// prune supprime les snapshots automatiques les plus anciens, non utilisés,
// tant que l'instance en a plus que le maximum. Les snapshots manuels ne sont
// jamais supprimés automatiquement. Verrou tenu.
func (m *Manager) prune(ctx context.Context, name string) {
	list, err := m.listSnapshots(ctx, name, false)
	if err != nil {
		slog.Warn("purge des snapshots", "instance", name, "err", err)
		return
	}
	for k := len(list) - 1; k >= 0 && len(list) > m.MaxSnapshots(); k-- {
		s := list[k]
		if s.Kind != SnapshotAuto || len(s.UsedBy) > 0 {
			continue
		}
		if err := m.eng.RemoveImage(ctx, s.Ref); err != nil {
			slog.Warn("purge des snapshots", "snapshot", s.Ref, "err", err)
			continue
		}
		list = slices.Delete(list, k, k+1)
	}
}

// snapshotBefore prend le snapshot automatique qui précède une recréation et
// fait partir prev et next de cette image (le conteneur d'origine remis en cas
// d'échec garde ainsi aussi ses paquets). Sans conteneur, rien n'est pris.
// Verrou tenu.
func (m *Manager) snapshotBefore(ctx context.Context, prev, next *Instance, note string) (string, error) {
	if _, err := m.eng.Inspect(ctx, ContainerName(prev.Name)); docker.IsNotFound(err) {
		return "", nil
	}
	existing, err := m.listSnapshots(ctx, prev.Name, false)
	if err != nil {
		return "", fmt.Errorf("snapshot avant recréation impossible : %w", err)
	}
	ref, err := m.commit(ctx, prev, SnapshotAuto, note, existing)
	if err != nil {
		return "", fmt.Errorf("snapshot avant recréation impossible : %w", err)
	}
	prev.Image, next.Image = ref, ref
	return ref, nil
}

// CreateSnapshot prend un snapshot manuel de l'instance (démarrée ou non).
// Au maximum, les snapshots automatiques non utilisés les plus anciens font
// place ; s'il n'y en a pas, la création est refusée.
func (m *Manager) CreateSnapshot(ctx context.Context, name, note string) (Snapshot, error) {
	note = strings.TrimSpace(note)
	if len([]rune(note)) > MaxNoteLen {
		return Snapshot{}, invalid("note de %d caractères au plus", MaxNoteLen)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.must(name); err != nil {
		return Snapshot{}, err
	}
	list, err := m.listSnapshots(ctx, name, false)
	if err != nil {
		return Snapshot{}, err
	}
	if len(list) >= m.MaxSnapshots() && !slices.ContainsFunc(list, func(s Snapshot) bool { return s.Kind == SnapshotAuto && len(s.UsedBy) == 0 }) {
		return Snapshot{}, invalid("limite de %d snapshots atteinte pour %q : supprimer un snapshot d'abord", m.MaxSnapshots(), name)
	}
	ref, err := m.commit(ctx, m.find(name), SnapshotManual, note, list)
	if err != nil {
		return Snapshot{}, err
	}
	m.prune(ctx, name)
	return m.findSnapshot(ctx, ref)
}

// RestoreSnapshot recrée le conteneur de l'instance depuis un de ses snapshots,
// avec sa configuration courante (ports, réseaux, /work, ressources, root). Un
// snapshot automatique de l'état courant est pris avant. Le conteneur est
// redémarré s'il tournait.
func (m *Manager) RestoreSnapshot(ctx context.Context, name, ref string) (Instance, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.must(name); err != nil {
		return Instance{}, err
	}
	s, err := m.findSnapshot(ctx, ref)
	if err != nil {
		return Instance{}, err
	}
	if s.Instance != name {
		return Instance{}, invalid("le snapshot %s appartient à l'instance %q (créer une instance à partir de ce snapshot)", ref, s.Instance)
	}
	i := m.find(name)
	running := true
	if info, ierr := m.eng.Inspect(ctx, ContainerName(name)); ierr == nil {
		running = info.Running
	}
	prev, next := *i, *i
	if _, err := m.snapshotBefore(ctx, &prev, &next, "avant restauration de "+s.Tag); err != nil {
		return *i, err
	}
	i.Image = prev.Image // le conteneur courant est figé : le garder même si la suite échoue
	next.Image = ref
	if err := m.recreate(ctx, &prev, &next, running); err != nil {
		_ = m.save()
		return *i, err
	}
	*i = next
	err = m.save()
	m.prune(ctx, name)
	return *i, err
}

// DeleteSnapshot supprime un snapshot (y compris d'une instance supprimée).
// Un snapshot sur lequel tourne une instance est refusé.
func (m *Manager) DeleteSnapshot(ctx context.Context, ref string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.reload(); err != nil {
		return err
	}
	s, err := m.findSnapshot(ctx, ref)
	if err != nil {
		return err
	}
	if len(s.UsedBy) > 0 {
		return invalid("snapshot utilisé par l'instance %s (en restaurer un autre ou la supprimer d'abord)", strings.Join(s.UsedBy, ", "))
	}
	return snapErr(m.eng.RemoveImage(ctx, ref))
}

// removeSnapshots supprime les snapshots non utilisés d'une instance (purge). Verrou tenu.
func (m *Manager) removeSnapshots(ctx context.Context, name string) {
	list, err := m.listSnapshots(ctx, name, false)
	if err != nil {
		slog.Warn("purge des snapshots", "instance", name, "err", err)
		return
	}
	for _, s := range list {
		if len(s.UsedBy) == 0 || slices.Equal(s.UsedBy, []string{name}) {
			if err := m.eng.RemoveImage(ctx, s.Ref); err != nil {
				slog.Warn("purge des snapshots", "snapshot", s.Ref, "err", err)
			}
		}
	}
}
