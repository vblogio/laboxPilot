package instances

// Time navigator : chaque snapshot enregistre, en plus du système de fichiers,
// la configuration de l'instance au moment où il est pris (label
// SnapshotConfigLabel). Une restauration complète recrée alors le conteneur
// avec cette configuration : ressources, outils MCP, accès root, routage IP,
// ports publiés, volume /work, volumes supplémentaires, réseaux partagés et
// accès Internet du réseau propre.
//
// Réseaux : les adresses IP ne sont pas fixes (le DNS par nom de conteneur
// reste valable) ; un réseau partagé supprimé depuis est recréé à
// l'identique (nom, plage d'adresses, propriétaire) sur demande, sinon
// l'instance est restaurée sans lui. Les snapshots pris avant cette
// fonction n'ont pas de configuration : ils restent restaurables en
// fichiers seulement.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/vLab-BZH/laboxpilot/internal/docker"
)

// SnapshotConfigLabel porte la configuration de l'instance (JSON SnapConfig).
const SnapshotConfigLabel = "laboxpilot.snapshot.config"

// snapConfigVersion : version du format de SnapConfig.
const snapConfigVersion = 1

// SnapConfig est la configuration d'une instance enregistrée dans un snapshot.
type SnapConfig struct {
	V        int        `json:"v"`
	MemoryMB int        `json:"memoryMB"`
	CPUs     float64    `json:"cpus"`
	Pids     int64      `json:"pids"`
	Tools    []string   `json:"tools,omitempty"`
	Root     bool       `json:"root,omitempty"`
	RootCaps bool       `json:"rootCaps,omitempty"`
	Forward  bool       `json:"forward,omitempty"`
	Ports    []Port     `json:"ports,omitempty"`
	Work     *WorkMount `json:"work,omitempty"`
	Mounts   []Mount    `json:"mounts,omitempty"`
	Networks []SnapNet  `json:"networks,omitempty"`
	// Internet : accès Internet du réseau propre ; nil : inconnu à la prise.
	Internet *bool `json:"internet,omitempty"`
}

// SnapNet est un réseau supplémentaire de l'instance au moment du snapshot,
// avec de quoi le recréer s'il a été supprimé depuis.
type SnapNet struct {
	Name   string `json:"name"`
	Subnet string `json:"subnet,omitempty"`
	Owner  string `json:"owner,omitempty"`
	// Instance : réseau propre d'une autre instance (rattachement hérité).
	Instance string `json:"instance,omitempty"`
}

// snapConfig décrit la configuration courante de i. Verrou tenu.
func (m *Manager) snapConfig(ctx context.Context, i *Instance) SnapConfig {
	c := SnapConfig{V: snapConfigVersion, MemoryMB: i.MemoryMB, CPUs: i.CPUs, Pids: i.Pids,
		Tools: slices.Clone(i.Tools), Root: i.Root, RootCaps: i.RootCaps, Forward: i.Forward,
		Ports: slices.Clone(i.Ports), Mounts: slices.Clone(i.Mounts)}
	if i.Work != nil {
		w := *i.Work
		c.Work = &w
	}
	known := map[string]ManagedNetwork{}
	if nets, err := m.ManagedNetworks(ctx); err == nil {
		for _, n := range nets {
			known[n.Name] = n
		}
		if n, ok := known[NetworkName(i.Name)]; ok {
			v := n.Internet
			c.Internet = &v
		}
	}
	for _, n := range i.Networks {
		k := known[n]
		c.Networks = append(c.Networks, SnapNet{Name: n, Subnet: k.Subnet, Owner: k.Owner, Instance: k.Instance})
	}
	return c
}

// parseSnapConfig lit le label de configuration (nil : absent ou illisible).
func parseSnapConfig(s string) *SnapConfig {
	if s == "" {
		return nil
	}
	var c SnapConfig
	if err := json.Unmarshal([]byte(s), &c); err != nil || c.V < 1 {
		return nil
	}
	return &c
}

// RestoreItem est un élément de la configuration comparé entre le snapshot
// et l'instance actuelle.
type RestoreItem struct {
	Key      string `json:"key"`   // files, resources, tools, root, forward, ports, work, mounts, internet, net:<nom>
	Label    string `json:"label"` // libellé affiché
	Snapshot string `json:"snapshot"`
	Current  string `json:"current"`
	Changed  bool   `json:"changed"`
	// Admin : le changement est réservé aux administrateurs.
	Admin bool `json:"admin,omitempty"`
	// Warning : précision sur ce que fera la restauration ; Blocking : la
	// restauration est impossible en l'état.
	Warning  string `json:"warning,omitempty"`
	Blocking bool   `json:"blocking,omitempty"`
	// Missing : réseau partagé supprimé depuis (recréable sur demande).
	Missing bool `json:"missing,omitempty"`
	// Ignored : élément du snapshot qui ne sera pas restauré.
	Ignored bool `json:"ignored,omitempty"`
}

// RestorePlan liste ce que restaurerait un snapshot.
type RestorePlan struct {
	Snapshot Snapshot `json:"snapshot"`
	// Full : configuration enregistrée (sinon fichiers seulement).
	Full  bool          `json:"full"`
	Items []RestoreItem `json:"items"`
	// Notes : avertissements généraux (adresses IP, consoles coupées...).
	Notes []string `json:"notes"`
}

// Changed : nombre d'éléments qui changeraient.
func (p RestorePlan) Changed() int {
	n := 0
	for _, it := range p.Items {
		if it.Changed {
			n++
		}
	}
	return n
}

func yesNo(b bool) string {
	if b {
		return "activé"
	}
	return "désactivé"
}

func fmtCPUs(f float64) string {
	return strings.Replace(strconv.FormatFloat(f, 'f', -1, 64), ".", ",", 1)
}

func fmtResources(mem int, cpus float64, pids int64) string {
	return fmt.Sprintf("%d Mo · %s vCPU · %d processus", mem, fmtCPUs(cpus), pids)
}

func fmtList(l []string) string {
	if len(l) == 0 {
		return "aucun"
	}
	return strings.Join(l, ", ")
}

func portsList(ps []Port) []string {
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		out = append(out, p.String())
	}
	return out
}

func mountsList(ms []Mount) []string {
	out := make([]string, 0, len(ms))
	for _, mt := range ms {
		out = append(out, mt.String())
	}
	return out
}

func fmtWork(w WorkMount) string {
	if w.Type == "bind" {
		return "dossier " + w.Source
	}
	return "volume " + w.Source
}

func toolsOf(t []string) []string {
	if len(t) == 0 {
		return slices.Clone(DefaultTools)
	}
	return slices.Clone(t)
}

// plan compare le snapshot s et l'instance i. Verrou tenu, liste chargée.
func (m *Manager) plan(ctx context.Context, i *Instance, s Snapshot) (RestorePlan, error) {
	p := RestorePlan{Snapshot: s, Full: s.Config != nil, Items: []RestoreItem{}, Notes: []string{}}
	files := RestoreItem{Key: "files", Label: "Système de fichiers", Snapshot: "snapshot " + s.Tag,
		Current: "image " + i.Image, Changed: i.Image != s.Ref}
	if IsSnapshotRef(i.Image) {
		files.Current = "snapshot " + strings.TrimPrefix(i.Image, SnapshotRepo(i.Name)+":")
	}
	files.Warning = "paquets, /etc, /home/agent repris du snapshot ; /work n'est pas touché"
	p.Items = append(p.Items, files)
	p.Notes = append(p.Notes, "L'état courant est d'abord figé dans un snapshot automatique : la restauration se défait depuis ce même navigateur.",
		"Le conteneur est recréé : processus et consoles ouvertes sont coupés.")
	if s.Config == nil {
		p.Notes = append(p.Notes, "Snapshot pris avant l'enregistrement de la configuration : seul le système de fichiers est restauré, la configuration actuelle est gardée.")
		return p, nil
	}
	c := s.Config
	add := func(it RestoreItem) { p.Items = append(p.Items, it) }

	resItem := RestoreItem{Key: "resources", Label: "Ressources",
		Snapshot: fmtResources(c.MemoryMB, c.CPUs, c.Pids), Current: fmtResources(i.MemoryMB, i.CPUs, i.Pids),
		Changed: c.MemoryMB != i.MemoryMB || c.CPUs != i.CPUs || c.Pids != i.Pids}
	if resItem.Changed {
		if err := m.checkResources(ctx, c.MemoryMB, c.CPUs, c.Pids); err != nil {
			resItem.Warning = "au-delà des maximums actuels : garder les ressources actuelles"
		}
	}
	add(resItem)
	st, ct := toolsOf(c.Tools), toolsOf(i.Tools)
	sort.Strings(st)
	sort.Strings(ct)
	add(RestoreItem{Key: "tools", Label: "Outils MCP", Snapshot: fmtList(st), Current: fmtList(ct), Changed: !slices.Equal(st, ct)})
	add(RestoreItem{Key: "root", Label: "Accès root", Snapshot: yesNo(c.Root), Current: yesNo(i.Root),
		Changed: c.Root != i.Root || c.RootCaps != i.RootCaps, Admin: true})
	add(RestoreItem{Key: "forward", Label: "Routage IP", Snapshot: yesNo(c.Forward), Current: yesNo(i.Forward),
		Changed: c.Forward != i.Forward, Admin: true})

	ports := RestoreItem{Key: "ports", Label: "Ports publiés", Snapshot: fmtList(portsList(c.Ports)), Current: fmtList(portsList(i.Ports)),
		Changed: !slices.Equal(c.Ports, i.Ports), Admin: true}
	if ports.Changed {
		for _, o := range m.list {
			if o.Name == i.Name {
				continue
			}
			for _, q := range o.Ports {
				for _, sp := range c.Ports {
					if sp.clash(q) {
						ports.Blocking = true
						ports.Warning = fmt.Sprintf("port hôte %d/%s publié depuis par l'instance %s", sp.Host, sp.Proto, o.Name)
					}
				}
			}
		}
	}
	add(ports)

	sw, cw := WorkMount{Type: "volume", Source: VolumeName(i.Name)}, i.WorkMount()
	if c.Work != nil && c.Work.Source != "" {
		sw = *c.Work
	}
	work := RestoreItem{Key: "work", Label: "Volume /work", Snapshot: fmtWork(sw), Current: fmtWork(cw),
		Changed: sw.Type != cw.Type || sw.Source != cw.Source, Admin: true}
	if work.Changed {
		for _, o := range m.list {
			if ow := o.WorkMount(); o.Name != i.Name && ow.Type == sw.Type && ow.Source == sw.Source {
				work.Blocking, work.Warning = true, "monté depuis sur /work par l'instance "+o.Name
			}
		}
		if !work.Blocking {
			work.Warning = "le contenu de /work n'est pas restauré : seul le montage change"
		}
	}
	add(work)

	mounts := RestoreItem{Key: "mounts", Label: "Volumes supplémentaires", Snapshot: fmtList(mountsList(c.Mounts)),
		Current: fmtList(mountsList(i.Mounts)), Changed: !slices.Equal(c.Mounts, i.Mounts)}
	if mounts.Changed {
		if _, err := m.normMounts(i, c.Mounts, true); err != nil {
			mounts.Blocking, mounts.Warning = true, strings.TrimPrefix(err.Error(), ErrInvalid.Error()+" : ")
		} else if _, err := m.normMounts(i, c.Mounts, false); err != nil {
			mounts.Admin = true
		}
		if !mounts.Blocking {
			if vols, err := m.eng.ListVolumes(ctx, ""); err == nil {
				var gone []string
				for _, mt := range c.Mounts {
					if mt.Type == "volume" && !slices.Contains(vols, mt.Source) {
						gone = append(gone, mt.Source)
					}
				}
				if len(gone) > 0 {
					mounts.Warning = "volume supprimé depuis, recréé vide : " + strings.Join(gone, ", ")
				}
			}
		}
	}
	add(mounts)

	// Réseaux supplémentaires : un élément par réseau du snapshot ou de l'instance.
	known := map[string]ManagedNetwork{}
	nets, err := m.ManagedNetworks(ctx)
	if err != nil {
		return p, err
	}
	for _, n := range nets {
		known[n.Name] = n
	}
	seen := map[string]bool{}
	for _, sn := range c.Networks {
		seen[sn.Name] = true
		attached := slices.Contains(i.Networks, sn.Name)
		it := RestoreItem{Key: "net:" + sn.Name, Label: "Réseau " + sn.Name, Snapshot: "relié", Current: "non relié", Changed: !attached}
		if attached {
			it.Current = "relié"
		}
		_, exists := known[sn.Name]
		switch {
		case !exists && sn.Instance != "":
			it.Ignored = true
			it.Warning = "réseau propre de l'instance " + sn.Instance + ", supprimé depuis : ignoré"
		case !exists:
			it.Missing = true
			it.Current = "supprimé"
			it.Warning = "réseau partagé supprimé depuis : recréé à l'identique sur demande (" + orDefault(sn.Subnet, "plage choisie par Docker") + "), sinon ignoré"
		case sn.Instance != "" && !attached:
			it.Ignored = true
			it.Warning = "réseau propre de l'instance " + sn.Instance + " (rattachement hérité, plus autorisé) : ignoré"
		}
		add(it)
	}
	for _, n := range i.Networks {
		if !seen[n] {
			add(RestoreItem{Key: "net:" + n, Label: "Réseau " + n, Snapshot: "non relié", Current: "relié", Changed: true,
				Warning: "l'instance en sera détachée (le réseau reste en place)"})
		}
	}

	if c.Internet != nil {
		cur, ok := known[NetworkName(i.Name)]
		it := RestoreItem{Key: "internet", Label: "Accès Internet (" + NetworkName(i.Name) + ")",
			Snapshot: map[bool]string{true: "autorisé", false: "coupé"}[*c.Internet], Current: "inconnu", Admin: true}
		if ok {
			it.Current = map[bool]string{true: "autorisé", false: "coupé"}[cur.Internet]
			it.Changed = cur.Internet != *c.Internet
			if it.Changed {
				it.Warning = "réseau recréé à chaud : connexions établies coupées"
			}
		}
		add(it)
	}
	p.Notes = append(p.Notes, "Adresses IP non fixes : l'instance peut changer d'adresse sur ses réseaux ; le nom DNS du conteneur ("+ContainerName(i.Name)+") reste valable.")
	return p, nil
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// RestorePlan compare un snapshot de l'instance avec sa configuration actuelle.
func (m *Manager) RestorePlan(ctx context.Context, name, ref string) (RestorePlan, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.must(name); err != nil {
		return RestorePlan{}, err
	}
	s, err := m.findSnapshot(ctx, ref)
	if err != nil {
		return RestorePlan{}, err
	}
	if s.Instance != name {
		return RestorePlan{}, invalid("le snapshot %s appartient à l'instance %q", ref, s.Instance)
	}
	return m.plan(ctx, m.find(name), s)
}

// RestoreOptions règle une restauration complète.
type RestoreOptions struct {
	Admin bool   // l'appelant est administrateur
	User  string // compte de l'appelant (recréation de ses réseaux partagés)
	// RecreateNetworks : recréer les réseaux partagés supprimés depuis.
	RecreateNetworks bool
	// Start : démarrer l'instance après restauration (sinon, état d'avant).
	Start bool
	// KeepResources : garder la mémoire, les vCPU et les processus actuels.
	KeepResources bool
}

// RestoreResult décrit une restauration complète.
type RestoreResult struct {
	Instance Instance `json:"instance"`
	// Applied : éléments remis à l'état du snapshot ; Skipped : éléments ignorés.
	Applied []string `json:"applied"`
	Skipped []string `json:"skipped"`
	// Recreated : réseaux partagés recréés.
	Recreated []string `json:"recreated"`
	Auto      string   `json:"auto,omitempty"` // snapshot automatique pris avant
}

// RestoreFull restaure l'instance à l'état d'un de ses snapshots : système de
// fichiers et, si le snapshot l'a enregistrée, configuration. Un snapshot
// automatique de l'état courant est pris avant. Les changements réservés aux
// administrateurs sont refusés à un autre appelant.
func (m *Manager) RestoreFull(ctx context.Context, name, ref string, o RestoreOptions) (RestoreResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	res := RestoreResult{Applied: []string{}, Skipped: []string{}, Recreated: []string{}}
	if err := m.must(name); err != nil {
		return res, err
	}
	s, err := m.findSnapshot(ctx, ref)
	if err != nil {
		return res, err
	}
	if s.Instance != name {
		return res, invalid("le snapshot %s appartient à l'instance %q (créer une instance à partir de ce snapshot)", ref, s.Instance)
	}
	i := m.find(name)
	res.Instance = *i
	p, err := m.plan(ctx, i, s)
	if err != nil {
		return res, err
	}
	for _, it := range p.Items {
		if it.Changed && it.Blocking {
			return res, invalid("%s : %s", it.Label, it.Warning)
		}
		if it.Changed && it.Admin && !o.Admin {
			return res, invalid("%s : changement réservé aux administrateurs", it.Label)
		}
	}
	if c := s.Config; c != nil && !o.KeepResources && p.item("resources").Changed {
		if err := m.checkResources(ctx, c.MemoryMB, c.CPUs, c.Pids); err != nil {
			return res, fmt.Errorf("ressources du snapshot : %w (garder les ressources actuelles ou relever les maximums)", err)
		}
	}
	if s.Config != nil && o.RecreateNetworks && !o.Admin {
		for _, sn := range s.Config.Networks {
			if p.item("net:"+sn.Name).Missing && (sn.Owner == "" || sn.Owner != o.User) {
				return res, invalid("réseau %s : seul son propriétaire ou un administrateur peut le recréer", sn.Name)
			}
		}
	}

	running := true
	if info, ierr := m.eng.Inspect(ctx, ContainerName(name)); ierr == nil {
		running = info.Running
	}
	prev, next := *i, *i
	auto, err := m.snapshotBefore(ctx, &prev, &next, "avant restauration de "+s.Tag)
	if err != nil {
		return res, err
	}
	res.Auto = auto
	i.Image = prev.Image // le conteneur courant est figé : le garder même si la suite échoue
	next.Image = ref
	res.Applied = append(res.Applied, "files")

	var created []string
	wantInternet := (*bool)(nil)
	if c := s.Config; c != nil {
		if o.KeepResources {
			if p.item("resources").Changed {
				res.Skipped = append(res.Skipped, "resources")
			}
		} else {
			next.MemoryMB, next.CPUs, next.Pids = c.MemoryMB, c.CPUs, c.Pids
		}
		next.Tools = slices.Clone(c.Tools)
		next.Root, next.RootCaps, next.Forward = c.Root, c.RootCaps, c.Forward
		next.Ports = slices.Clone(c.Ports)
		next.Work = nil
		if c.Work != nil && c.Work.Source != "" && !(c.Work.Type == "volume" && c.Work.Source == VolumeName(name)) {
			w := *c.Work
			next.Work = &w
		}
		next.Mounts = slices.Clone(c.Mounts)
		next.Networks = nil
		for _, sn := range c.Networks {
			it := p.item("net:" + sn.Name)
			switch {
			case it.Missing && o.RecreateNetworks:
				if err := m.eng.CreateNetwork(ctx, sharedSpec(sn)); err != nil {
					m.dropNetworks(ctx, created)
					_ = m.save()
					return res, fmt.Errorf("recréation du réseau %s : %w", sn.Name, err)
				}
				created = append(created, sn.Name)
				next.Networks = append(next.Networks, sn.Name)
			case it.Missing || it.Ignored:
				res.Skipped = append(res.Skipped, it.Key)
			default:
				next.Networks = append(next.Networks, sn.Name)
			}
		}
		sort.Strings(next.Networks)
		wantInternet = c.Internet
		for _, it := range p.Items {
			if it.Changed && it.Key != "files" && it.Key != "internet" && !slices.Contains(res.Skipped, it.Key) {
				res.Applied = append(res.Applied, it.Key)
			}
		}
	}
	if err := m.recreate(ctx, &prev, &next, running || o.Start); err != nil {
		m.dropNetworks(ctx, created)
		_ = m.save()
		return res, err
	}
	*i = next
	res.Recreated = append(res.Recreated, created...)
	if err := m.save(); err != nil {
		return res, err
	}
	m.prune(ctx, name)
	res.Instance = *i
	if it := p.item("internet"); wantInternet != nil && it.Changed {
		if _, err := m.setInternet(ctx, NetworkName(name), *wantInternet); err != nil {
			return res, fmt.Errorf("instance restaurée, mais accès Internet non remis à l'état du snapshot : %w", err)
		}
		res.Applied = append(res.Applied, "internet")
	}
	return res, nil
}

func (p RestorePlan) item(key string) RestoreItem {
	for _, it := range p.Items {
		if it.Key == key {
			return it
		}
	}
	return RestoreItem{}
}

// sharedSpec décrit la recréation d'un réseau partagé enregistré dans un snapshot.
func sharedSpec(sn SnapNet) docker.NetworkSpec {
	spec := docker.NetworkSpec{Name: sn.Name, Internal: true, Labels: map[string]string{ManagedLabel: "true"}}
	if sn.Owner != "" {
		spec.Labels[OwnerLabel] = sn.Owner
	}
	if pf, err := netip.ParsePrefix(sn.Subnet); err == nil && pf.Addr().Is4() {
		spec.IPAM = []docker.IPAMPool{{Subnet: pf.Masked().String(), Gateway: pf.Masked().Addr().Next().String()}}
	}
	return spec
}

// dropNetworks supprime les réseaux recréés par une restauration qui a échoué.
func (m *Manager) dropNetworks(ctx context.Context, names []string) {
	bg := context.WithoutCancel(ctx)
	for _, n := range names {
		_ = m.eng.RemoveNetwork(bg, n)
	}
}
