package instances

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
)

// Mount est un volume supplémentaire monté dans l'instance, en plus de /work.
// Type "volume" : volume Docker nommé (créé par Docker s'il n'existe pas) ;
// "bind" : dossier de l'hôte Docker, sous une des racines BIND_ROOTS.
// Les outils MCP de fichiers restent limités à /work ; ces montages servent
// aux commandes (exec, console) et aux services de l'instance.
type Mount struct {
	Type     string `json:"type"`               // volume ou bind
	Source   string `json:"source"`             // nom du volume, ou chemin absolu sur l'hôte
	Target   string `json:"target"`             // chemin absolu dans le conteneur
	ReadOnly bool   `json:"readOnly,omitempty"` // lecture seule
}

// MaxMounts borne le nombre de volumes supplémentaires par instance.
const MaxMounts = 8

// String rend le montage au format de docker run -v.
func (m Mount) String() string {
	s := m.Source + ":" + m.Target
	if m.ReadOnly {
		s += ":ro"
	}
	return s
}

// ParseMount lit un montage au format de docker run -v : SOURCE:CIBLE[:ro].
// Une source qui commence par / est un dossier de l'hôte, sinon un volume.
func ParseMount(s string) (Mount, error) {
	p := strings.Split(s, ":")
	var m Mount
	switch {
	case len(p) == 3 && (p[2] == "ro" || p[2] == "rw"):
		m.ReadOnly = p[2] == "ro"
	case len(p) != 2:
		return m, invalid("montage %q (format SOURCE:CIBLE[:ro])", s)
	}
	m.Source, m.Target = p[0], p[1]
	m.Type = "volume"
	if strings.HasPrefix(m.Source, "/") {
		m.Type = "bind"
	}
	return m, nil
}

// volumeNameRe : nom de volume Docker.
var volumeNameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)

// mountPathRe : caractères admis dans un chemin monté (ni « : » ni « , »,
// séparateurs de la syntaxe Binds de Docker).
var mountPathRe = regexp.MustCompile(`^/[A-Za-z0-9._@+=~/ -]*$`)

// forbiddenTargets : cibles système qu'un montage masquerait.
var forbiddenTargets = []string{"/bin", "/boot", "/dev", "/etc", "/lib", "/lib32", "/lib64", "/libx32",
	"/proc", "/run", "/sbin", "/sys", "/usr", "/var/run", "/var/lib/dpkg", "/var/lib/apt"}

// under : p est q ou un chemin sous q.
func under(p, q string) bool { return p == q || strings.HasPrefix(p, strings.TrimSuffix(q, "/")+"/") }

// SetBindRoots fixe les racines de l'hôte sous lesquelles un administrateur
// peut monter un dossier en volume supplémentaire (BIND_ROOTS, séparées par
// « : »). Vide : WORK_ROOT s'il est défini, sinon aucun bind.
func (m *Manager) SetBindRoots(roots []string) error {
	var out []string
	for _, r := range roots {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		if !path.IsAbs(r) || path.Clean(r) == "/" || !mountPathRe.MatchString(r) {
			return fmt.Errorf("BIND_ROOTS %q : chemin absolu attendu, autre que /", r)
		}
		out = append(out, path.Clean(r))
	}
	m.bindRoots = out
	return nil
}

// BindRoots renvoie les racines autorisées pour les dossiers de l'hôte montés
// en volume supplémentaire (vide : bind désactivé).
func (m *Manager) BindRoots() []string {
	if len(m.bindRoots) > 0 {
		return slices.Clone(m.bindRoots)
	}
	if m.workRoot != "" {
		return []string{m.workRoot}
	}
	return nil
}

// Volumes renvoie les volumes Docker de l'hôte montables en volume
// supplémentaire (tous sauf les volumes de travail laboxpilot-*-work).
func (m *Manager) Volumes(ctx context.Context) ([]string, error) {
	names, err := m.eng.ListVolumes(ctx, "")
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, n := range names {
		if !workVolumeRe.MatchString(n) && volumeNameRe.MatchString(n) {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out, nil
}

// MountVolumePrefix est le préfixe imposé aux volumes supplémentaires créés
// par un utilisateur non administrateur (et purgés avec l'instance).
func MountVolumePrefix(name string) string { return "laboxpilot-" + name + "-" }

// normMounts valide la liste demandée (verrou tenu, liste chargée). admin :
// l'appelant est administrateur. Un montage déjà présent à l'identique reste
// accepté quel que soit l'appelant (un utilisateur peut garder un dossier
// monté par un administrateur).
func (m *Manager) normMounts(i *Instance, in []Mount, admin bool) ([]Mount, error) {
	if len(in) > MaxMounts {
		return nil, invalid("au plus %d volumes supplémentaires", MaxMounts)
	}
	var out []Mount
	targets := map[string]bool{}
	for _, mt := range in {
		mt.Type = strings.TrimSpace(mt.Type)
		mt.Source = strings.TrimSpace(mt.Source)
		mt.Target = strings.TrimSpace(mt.Target)
		if mt.Type == "" {
			mt.Type = "volume"
			if strings.HasPrefix(mt.Source, "/") {
				mt.Type = "bind"
			}
		}
		// Cible.
		t := mt.Target
		if !path.IsAbs(t) || !mountPathRe.MatchString(t) || strings.Contains("/"+t+"/", "/../") {
			return nil, invalid("cible %q : chemin absolu attendu (lettres, chiffres, . _ - / ; ni : ni ,)", mt.Target)
		}
		t = path.Clean(t)
		if t == "/" || under(t, WorkPath) {
			return nil, invalid("cible %q : ni / ni %s (volume de travail)", t, WorkPath)
		}
		for _, f := range forbiddenTargets {
			if under(t, f) {
				return nil, invalid("cible %q : dossier système (%s)", t, f)
			}
		}
		if targets[t] {
			return nil, invalid("cible %q montée deux fois", t)
		}
		targets[t] = true
		mt.Target = t
		// Source.
		switch mt.Type {
		case "volume":
			if !volumeNameRe.MatchString(mt.Source) {
				return nil, invalid("volume %q : nom Docker attendu (lettres, chiffres, _ . -)", mt.Source)
			}
			if workVolumeRe.MatchString(mt.Source) {
				return nil, invalid("volume %q : un volume de travail ne se monte que sur /work", mt.Source)
			}
		case "bind":
			s := mt.Source
			if !path.IsAbs(s) || !mountPathRe.MatchString(s) || strings.Contains("/"+s+"/", "/../") {
				return nil, invalid("dossier %q : chemin absolu attendu sur l'hôte (sans ..)", mt.Source)
			}
			mt.Source = path.Clean(s)
		default:
			return nil, invalid("type de volume %q (volume ou bind)", mt.Type)
		}
		if !admin && !slices.Contains(i.Mounts, mt) {
			if err := m.userMount(i.Name, mt); err != nil {
				return nil, err
			}
		}
		if mt.Type == "bind" && !slices.Contains(i.Mounts, mt) {
			ok := false
			for _, r := range m.BindRoots() {
				ok = ok || under(mt.Source, r)
			}
			if !ok {
				if len(m.BindRoots()) == 0 {
					return nil, invalid("montage d'un dossier de l'hôte désactivé (BIND_ROOTS et WORK_ROOT non définis)")
				}
				return nil, invalid("dossier %q hors des racines autorisées (%s)", mt.Source, strings.Join(m.BindRoots(), ", "))
			}
		}
		out = append(out, mt)
	}
	return out, nil
}

// userMount applique les règles d'un utilisateur non administrateur : volumes
// Docker seulement, nommés laboxpilot-<instance>-..., et non montés par une
// autre instance.
func (m *Manager) userMount(name string, mt Mount) error {
	if mt.Type != "volume" {
		return invalid("seuls les administrateurs montent un dossier de l'hôte")
	}
	if !strings.HasPrefix(mt.Source, MountVolumePrefix(name)) || len(mt.Source) == len(MountVolumePrefix(name)) {
		return invalid("volume %q : le nom doit commencer par %s", mt.Source, MountVolumePrefix(name))
	}
	for _, o := range m.list {
		if o.Name == name {
			continue
		}
		for _, x := range o.Mounts {
			if x.Type == "volume" && x.Source == mt.Source {
				return invalid("volume %q déjà monté par l'instance %q", mt.Source, o.Name)
			}
		}
	}
	return nil
}

// SetMounts remplace les volumes supplémentaires de l'instance. Docker ne
// modifie pas les montages d'un conteneur existant : un snapshot est pris,
// puis le conteneur est recréé (/work conservé) et redémarré s'il tournait.
// admin : l'appelant est administrateur (dossiers de l'hôte, tout volume).
// recreated indique si le conteneur a été recréé.
func (m *Manager) SetMounts(ctx context.Context, name string, mounts []Mount, admin bool) (inst Instance, recreated bool, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.must(name); err != nil {
		return Instance{}, false, err
	}
	i := m.find(name)
	mounts, err = m.normMounts(i, mounts, admin)
	if err != nil {
		return *i, false, err
	}
	if slices.Equal(i.Mounts, mounts) {
		return *i, false, nil
	}
	running := true
	if info, ierr := m.eng.Inspect(ctx, ContainerName(name)); ierr == nil {
		running = info.Running
	}
	prev, next := *i, *i
	next.Mounts = mounts
	if _, err := m.snapshotBefore(ctx, &prev, &next, "avant changement des volumes"); err != nil {
		return prev, false, err
	}
	i.Image = prev.Image // conteneur figé : le garder même si la recréation échoue
	if err := m.recreate(ctx, &prev, &next, running); err != nil {
		_ = m.save()
		return prev, false, err
	}
	m.prune(ctx, name)
	*i = next
	if err := m.save(); err != nil {
		return *i, true, err
	}
	return *i, true, nil
}

// purgeMounts supprime, avec l'instance purgée, ses volumes supplémentaires
// nommés laboxpilot-<instance>-... qu'aucune autre instance ne monte (les
// autres volumes et les dossiers de l'hôte ne sont jamais effacés). À appeler
// verrou tenu, avant de retirer l'instance de la liste.
func (m *Manager) purgeMounts(ctx context.Context, i *Instance) error {
	for _, mt := range i.Mounts {
		if mt.Type != "volume" || !strings.HasPrefix(mt.Source, MountVolumePrefix(i.Name)) {
			continue
		}
		shared := false
		for _, o := range m.list {
			if o.Name != i.Name && slices.ContainsFunc(o.Mounts, func(x Mount) bool { return x.Type == "volume" && x.Source == mt.Source }) {
				shared = true
			}
		}
		if !shared {
			if err := m.eng.RemoveVolume(ctx, mt.Source); err != nil {
				return err
			}
		}
	}
	return nil
}
