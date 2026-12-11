// Package instances gère les environnements de travail : un conteneur durci,
// un réseau et un volume /work par instance. La configuration est conservée
// dans DATA_DIR/instances.json (0600) ; l'état courant (démarrée ou non) est
// toujours demandé à Docker.
package instances

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/netip"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/vLab-BZH/laboxpilot/internal/docker"
)

var (
	ErrNotFound = errors.New("instance introuvable")
	ErrExists   = errors.New("une instance porte déjà ce nom")
	ErrInvalid  = errors.New("paramètre invalide")
	// ErrImageMissing : l'image de la distribution n'est pas construite sur l'hôte Docker.
	ErrImageMissing = errors.New("image d'instance absente")
)

// Outils MCP connus et activés par défaut.
var (
	KnownTools   = []string{"exec", "read_file", "write_file", "list_dir"}
	DefaultTools = []string{"exec", "read_file", "write_file", "list_dir"}
)

const (
	fileName = "instances.json"

	// User est l'utilisateur non-root des instances (uid/gid 1000, créé par les images).
	User = "agent"
	UID  = 1000
	GID  = 1000

	// RootUser est l'utilisateur des commandes lancées en root (option « accès root »).
	RootUser = "root"
)

// RootCaps sont les capacités rendues au conteneur quand l'accès root est
// activé : le minimum pour apt/dpkg (propriétaires et droits des fichiers,
// bascule vers l'utilisateur _apt, setcap des paquets comme iputils-ping),
// plus SYS_CHROOT pour les démons qui s'isolent par chroot (séparation de
// privilèges de sshd). Toutes font partie des capacités par défaut de Docker.
// Elles ne servent qu'aux processus root (commandes root, services démarrés
// par systemctl) : l'utilisateur « agent » n'en hérite pas, et
// no-new-privileges reste en place (sudo et les binaires setuid n'élèvent pas
// les droits).
var RootCaps = []string{"CHOWN", "DAC_OVERRIDE", "FOWNER", "FSETID", "SETUID", "SETGID", "SETFCAP", "KILL", "AUDIT_WRITE", "SYS_CHROOT"}

// Processus principal du conteneur. Sans accès root : une simple attente, en
// agent. Avec accès root (RootCaps) : lbp-boot, en root, démarre au lancement
// du conteneur les services activés par « systemctl enable » (systemctl de
// remplacement des images) et les arrête proprement à l'arrêt. Une image qui
// n'a pas lbp-boot (image antérieure, image personnalisée) retombe sur
// l'attente.
var (
	IdleCmd = []string{"sleep", "infinity"}
	BootCmd = []string{"/bin/sh", "-c", "[ -x /usr/local/sbin/lbp-boot ] && exec /usr/local/sbin/lbp-boot; exec sleep infinity"}
)

// Labels posés par les images d'instances (images/*/Dockerfile) et repris par
// le conteneur : paquets installés de base, systemctl de remplacement.
const (
	PackagesLabel  = "laboxpilot.packages"
	SystemctlLabel = "laboxpilot.systemctl"
)

// Bornes fixes des ressources d'une instance ; les maximums en vigueur
// dépendent de l'hôte et du réglage administrateur (Limits).
const (
	MinMemoryMB = 256
	MaxMemoryMB = 262144
	MinCPUs     = 0.1
	MaxCPUs     = 128
	MinPids     = 32
	MaxPids     = 65536
)

var nameRe = regexp.MustCompile(`^[a-z]([a-z0-9-]{0,29}[a-z0-9])?$`)

// ContainerName, NetworkName et VolumeName donnent les noms Docker d'une instance.
func ContainerName(name string) string { return "laboxpilot-" + name }
func NetworkName(name string) string   { return "laboxpilot-" + name }
func VolumeName(name string) string    { return "laboxpilot-" + name + "-work" }

// Instance est la configuration d'une instance.
type Instance struct {
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Owner       string   `json:"owner,omitempty"` // identifiant du compte propriétaire ; vide : administrateurs seulement
	Distro      string   `json:"distro"`
	Image       string   `json:"image"` // image du conteneur : celle de la distribution, ou un snapshot (laboxpilot-snap/...)
	MemoryMB    int      `json:"memoryMB"`
	CPUs        float64  `json:"cpus"`
	Pids        int64    `json:"pids"`
	Tools       []string `json:"tools,omitempty"` // vide : outils par défaut
	// Root autorise les commandes en root (console et outil exec) ; activé par un administrateur.
	Root bool `json:"root,omitempty"`
	// RootCaps : le conteneur a été créé avec RootCaps. Il le reste quand Root
	// est désactivé (pour ne pas perdre les paquets installés) ; sans commande
	// root, ces capacités ne sont atteignables par personne.
	RootCaps bool `json:"rootCaps,omitempty"`
	// NoBoot : services au démarrage désactivés. Par défaut, un conteneur créé
	// avec RootCaps tourne en root sous lbp-boot, qui démarre les services
	// activés (systemctl de remplacement) ; avec NoBoot il reste en attente, en
	// agent. Services() donne l'état effectif.
	NoBoot bool `json:"noBoot,omitempty"`
	// Forward : routage IP autorisé (net.ipv4.ip_forward=1 + ForwardCaps), pour
	// une instance routeur, pare-feu ou passerelle ; activé par un administrateur
	// (recréation du conteneur dans les deux sens).
	Forward bool `json:"forward,omitempty"`
	// Ports publiés vers l'hôte ; modifiés par un administrateur (recréation du conteneur).
	Ports []Port `json:"ports,omitempty"`
	// Work : ce qui est monté sur /work ; vide : volume nommé VolumeName(Name).
	Work *WorkMount `json:"work,omitempty"`
	// Networks : réseaux gérés par laBoxPilot auxquels l'instance est reliée en
	// plus de son réseau isolé (NetworkName(Name)), sans recréation du conteneur.
	Networks []string `json:"networks,omitempty"`
	// Mounts : volumes supplémentaires (volume Docker ou dossier de l'hôte),
	// modifiés après création (recréation du conteneur).
	Mounts  []Mount   `json:"mounts,omitempty"`
	Created time.Time `json:"created"`
}

// WorkMount décrit le volume de travail monté sur /work (seul chemin accessible
// aux outils MCP). Type "volume" : volume Docker nommé ; "bind" : dossier de
// l'hôte, toujours sous WORK_ROOT.
type WorkMount struct {
	Type   string `json:"type"`             // volume ou bind
	Source string `json:"source"`           // nom du volume, ou chemin absolu sur l'hôte
	Reused bool   `json:"reused,omitempty"` // volume existant repris à la création
}

// WorkPath est le point de montage du volume de travail dans les instances.
const WorkPath = "/work"

// workVolumeRe : volumes de travail laBoxPilot (seuls volumes qu'on peut reprendre).
var workVolumeRe = regexp.MustCompile(`^laboxpilot-[a-z0-9-]+-work$`)

// subdirRe : sous-dossier relatif de WORK_ROOT (segments simples, sans « .. »).
var subdirRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]*(/[A-Za-z0-9_][A-Za-z0-9._-]*)*$`)

// WorkMount renvoie le montage de /work (défaut : volume nommé de l'instance).
func (i Instance) WorkMount() WorkMount {
	if i.Work != nil && i.Work.Source != "" {
		return *i.Work
	}
	return WorkMount{Type: "volume", Source: VolumeName(i.Name)}
}

// Port est un port du conteneur publié sur l'hôte (docker run -p IP:hôte:conteneur/proto).
type Port struct {
	IP        string `json:"ip"`        // adresse d'écoute sur l'hôte ; 127.0.0.1 par défaut
	Host      int    `json:"host"`      // port sur l'hôte
	Container int    `json:"container"` // port dans le conteneur
	Proto     string `json:"proto"`     // tcp ou udp
}

// DefaultPortIP est l'adresse d'écoute par défaut : l'hôte seulement (tunnel SSH,
// reverse proxy local). 0.0.0.0 expose le port sur toutes les interfaces.
const DefaultPortIP = "127.0.0.1"

// MaxPorts borne le nombre de ports publiés par instance.
const MaxPorts = 32

// String rend le port au format de docker run -p.
func (p Port) String() string {
	ip := p.IP
	if strings.Contains(ip, ":") {
		ip = "[" + ip + "]"
	}
	return fmt.Sprintf("%s:%d:%d/%s", ip, p.Host, p.Container, p.Proto)
}

// ParsePort lit un port au format de docker run -p : [IP:]HÔTE:CONTENEUR[/tcp|udp]
// (IPv6 entre crochets). Les valeurs sont validées par SetPorts.
func ParsePort(s string) (Port, error) {
	var p Port
	rest := s
	if k := strings.LastIndex(rest, "/"); k >= 0 {
		p.Proto, rest = rest[k+1:], rest[:k]
	}
	k := strings.LastIndex(rest, ":")
	if k < 0 {
		return p, invalid("port %q (format [IP:]HÔTE:CONTENEUR[/udp])", s)
	}
	cont := rest[k+1:]
	rest = rest[:k]
	host := rest
	if k := strings.LastIndex(rest, ":"); k >= 0 {
		p.IP, host = strings.Trim(rest[:k], "[]"), rest[k+1:]
	}
	var err1, err2 error
	p.Host, err1 = strconv.Atoi(host)
	p.Container, err2 = strconv.Atoi(cont)
	if err1 != nil || err2 != nil {
		return p, invalid("port %q (format [IP:]HÔTE:CONTENEUR[/udp])", s)
	}
	return p, nil
}

// wildcard indique une écoute sur toutes les adresses (de la famille).
func wildcard(ip string) bool { return ip == "0.0.0.0" || ip == "::" }

// clash indique si deux publications se disputent le même port de l'hôte.
func (p Port) clash(q Port) bool {
	if p.Host != q.Host || p.Proto != q.Proto {
		return false
	}
	return p.IP == q.IP || wildcard(p.IP) || wildcard(q.IP)
}

// normPorts valide et normalise une liste de ports (adresse par défaut, protocole
// en minuscules, adresse IP canonique) et refuse les doublons internes.
func normPorts(in []Port) ([]Port, error) {
	if len(in) > MaxPorts {
		return nil, invalid("%d ports au plus", MaxPorts)
	}
	out := make([]Port, 0, len(in))
	for _, p := range in {
		p.Proto = strings.ToLower(strings.TrimSpace(p.Proto))
		if p.Proto == "" {
			p.Proto = "tcp"
		}
		p.IP = strings.TrimSpace(p.IP)
		if p.IP == "" {
			p.IP = DefaultPortIP
		}
		ip := net.ParseIP(p.IP)
		switch {
		case p.Proto != "tcp" && p.Proto != "udp":
			return nil, invalid("protocole %q (tcp ou udp)", p.Proto)
		case p.Host < 1 || p.Host > 65535:
			return nil, invalid("port hôte %d (1 à 65535)", p.Host)
		case p.Container < 1 || p.Container > 65535:
			return nil, invalid("port conteneur %d (1 à 65535)", p.Container)
		case ip == nil:
			return nil, invalid("adresse d'écoute %q", p.IP)
		}
		p.IP = ip.String()
		for _, q := range out {
			if p.clash(q) {
				return nil, invalid("port hôte %d/%s publié deux fois", p.Host, p.Proto)
			}
			if p.Container == q.Container && p.Proto == q.Proto && p.IP == q.IP {
				return nil, invalid("port conteneur %d/%s publié deux fois sur %s", p.Container, p.Proto, p.IP)
			}
		}
		out = append(out, p)
	}
	sort.Slice(out, func(a, b int) bool {
		if out[a].Host != out[b].Host {
			return out[a].Host < out[b].Host
		}
		return out[a].Proto < out[b].Proto
	})
	return out, nil
}

// ToolEnabled indique si l'outil MCP est activé pour l'instance.
func (i Instance) ToolEnabled(tool string) bool {
	if len(i.Tools) == 0 {
		return slices.Contains(DefaultTools, tool)
	}
	return slices.Contains(i.Tools, tool)
}

// EnabledTools renvoie les outils activés.
func (i Instance) EnabledTools() []string {
	if len(i.Tools) == 0 {
		return slices.Clone(DefaultTools)
	}
	return slices.Clone(i.Tools)
}

// Engine est ce que le gestionnaire attend de Docker (docker.Client le satisfait).
type Engine interface {
	CreateNetwork(ctx context.Context, s docker.NetworkSpec) error
	InspectNetwork(ctx context.Context, name string) (docker.NetworkInfo, error)
	RemoveNetwork(ctx context.Context, name string) error
	RemoveVolume(ctx context.Context, name string) error
	CreateContainer(ctx context.Context, name string, s docker.Spec) (string, error)
	StartContainer(ctx context.Context, name string) error
	StopContainer(ctx context.Context, name string) error
	RemoveContainer(ctx context.Context, name string, force bool) error
	Inspect(ctx context.Context, name string) (docker.Info, error)
	ListVolumes(ctx context.Context, prefix string) ([]string, error)
	ListNetworks(ctx context.Context, key, value string) ([]docker.Network, error)
	ConnectNetwork(ctx context.Context, network, container string) error
	DisconnectNetwork(ctx context.Context, network, container string) error
	ListContainers(ctx context.Context, key, value string) ([]docker.Container, error)
	Snapshotter
}

// ManagedLabel marque les réseaux, volumes et conteneurs créés par laBoxPilot ;
// InstanceLabel donne l'instance propriétaire.
const (
	ManagedLabel  = "laboxpilot.managed"
	InstanceLabel = "laboxpilot.instance"
)

// SharedPrefix préfixe le nom Docker des réseaux partagés (jamais confondu
// avec le réseau propre laboxpilot-<instance> d'une instance). Le compte
// propriétaire d'un réseau partagé est dans le label OwnerLabel.
const SharedPrefix = "lbpnet-"

// MaxNetworks borne le nombre de réseaux supplémentaires par instance.
const MaxNetworks = 8

// Options de création ; les valeurs nulles prennent les défauts.
type Options struct {
	Description string
	Owner       string
	MemoryMB    int
	CPUs        float64
	Pids        int64
	Tools       []string
	Root        bool // accès root (apt install...) ; à réserver aux administrateurs côté interface
	// Work : volume de travail. Nil ou Source vide : nouveau volume nommé.
	// Volume : nom d'un volume laboxpilot-*-work existant non utilisé. Bind :
	// sous-dossier relatif de WORK_ROOT (doit exister, propriétaire uid 1000).
	// Reprise de volume et bind : à réserver aux administrateurs côté interface.
	Work *WorkMount
	// Snapshot : image de snapshot (laboxpilot-snap/...) dont part l'instance
	// (clonage) ; la distribution est alors celle du snapshot.
	Snapshot string
	// Configuration reprise d'un snapshot (restauration dans une nouvelle
	// instance, time navigator) ; à réserver aux administrateurs côté
	// interface, sauf Networks (réseaux partagés utilisables par l'appelant).
	Forward  bool
	Ports    []Port
	Mounts   []Mount
	Networks []string
	Internet bool // accès Internet du réseau propre dès la création
	Admin    bool // l'appelant est administrateur (règles des volumes supplémentaires)
}

// Manager gère la liste des instances.
type Manager struct {
	mu     sync.Mutex
	file   string
	list   []*Instance
	eng    Engine
	images map[string]string // distribution -> image
	now    func() time.Time
	// workRoot : racine des dossiers de l'hôte montables sur /work (WORK_ROOT) ; vide : bind interdit.
	workRoot string
	// bindRoots : racines des dossiers de l'hôte montables en volume
	// supplémentaire (BIND_ROOTS) ; vide : workRoot.
	bindRoots []string
	// maxSnap : snapshots gardés par instance (SNAPSHOT_MAX) ; 0 : DefaultMaxSnapshots.
	maxSnap int
	// scan : dernière détection des adresses de l'hôte (démarrage ou à la demande).
	scanMu sync.Mutex
	scan   HostScan
	// run, bootCache : installation du systemctl de remplacement (SetRunner) ; nil : pas d'installation.
	run       Runner
	bootCache string
	// snapLabels : labels ajoutés au prochain snapshot (verrou tenu), par ex.
	// SystemctlLabel après installation du systemctl de remplacement.
	snapLabels map[string]string
	// État de systemctl3.py côté serveur (Paramètres › Général), sous sysMu.
	sysMu                           sync.Mutex
	sysErr, sysLatest, sysLatestErr string
	sysChecked                      time.Time
	// host : ressources de l'hôte Docker, lues une fois (bornes des ressources).
	limMu   sync.Mutex
	host    *docker.HostInfo
	envMem  int     // INSTANCE_MAX_MEMORY_MB (0 : automatique)
	envCPUs float64 // INSTANCE_MAX_CPUS (0 : automatique)
}

// SetWorkRoot autorise les montages de sous-dossiers de dir (chemin absolu sur
// l'hôte Docker) comme volume de travail. Vide : aucun bind possible.
func (m *Manager) SetWorkRoot(dir string) error {
	if dir != "" && (!path.IsAbs(dir) || path.Clean(dir) == "/") {
		return fmt.Errorf("WORK_ROOT %q : chemin absolu attendu, autre que /", dir)
	}
	if dir != "" {
		dir = path.Clean(dir)
	}
	m.workRoot = dir
	return nil
}

// WorkRoot renvoie la racine des montages de l'hôte (vide : désactivé).
func (m *Manager) WorkRoot() string { return m.workRoot }

// resolveWork valide le volume de travail demandé (verrou tenu, liste chargée).
func (m *Manager) resolveWork(name string, w *WorkMount) (*WorkMount, error) {
	if w != nil && w.Type == "bind" && strings.TrimSpace(w.Source) == "" {
		return nil, invalid("dossier de l'hôte manquant")
	}
	if w == nil || strings.TrimSpace(w.Source) == "" {
		w = &WorkMount{Type: "volume", Source: VolumeName(name)} // volume nommé par défaut
	}
	src := strings.TrimSpace(w.Source)
	var out WorkMount
	switch w.Type {
	case "", "volume":
		if !workVolumeRe.MatchString(src) {
			return nil, invalid("volume %q : seuls les volumes de travail laboxpilot-<nom>-work peuvent être repris", src)
		}
		out = WorkMount{Type: "volume", Source: src, Reused: src != VolumeName(name)}
	case "bind":
		if m.workRoot == "" {
			return nil, invalid("montage d'un dossier de l'hôte désactivé (WORK_ROOT non défini)")
		}
		src = strings.Trim(src, "/")
		if !subdirRe.MatchString(src) || strings.Contains("/"+src+"/", "/../") || strings.Contains("/"+src+"/", "/./") {
			return nil, invalid("sous-dossier %q (lettres, chiffres, . _ -, séparés par /, sans ..)", w.Source)
		}
		out = WorkMount{Type: "bind", Source: path.Join(m.workRoot, src)}
	default:
		return nil, invalid("type de volume %q (volume ou bind)", w.Type)
	}
	for _, o := range m.list {
		ow := o.WorkMount()
		if ow.Type == out.Type && (ow.Source == out.Source ||
			out.Type == "bind" && (strings.HasPrefix(ow.Source+"/", out.Source+"/") || strings.HasPrefix(out.Source+"/", ow.Source+"/"))) {
			return nil, invalid("%s déjà monté sur /work par l'instance %q", out.Source, o.Name)
		}
	}
	if out.Type == "volume" && !out.Reused {
		return nil, nil // défaut : rien à enregistrer
	}
	return &out, nil
}

// Open charge (ou crée) la liste des instances de dir. images associe chaque
// distribution (debian, ubuntu...) à son image.
func Open(dir string, eng Engine, images map[string]string) (*Manager, error) {
	m := &Manager{file: filepath.Join(dir, fileName), eng: eng, images: images, now: time.Now}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m, m.reload()
}

// Distros renvoie les distributions disponibles.
func (m *Manager) Distros() []string {
	out := make([]string, 0, len(m.images))
	for d := range m.images {
		out = append(out, d)
	}
	sort.Strings(out)
	return out
}

// reload relit le fichier à chaque opération : la CLI et le serveur le
// partagent, et la date de modification ne suffit pas à détecter un
// changement (deux écritures rapprochées peuvent porter la même).
func (m *Manager) reload() error {
	b, err := os.ReadFile(m.file)
	if errors.Is(err, os.ErrNotExist) {
		m.list = nil
		return nil
	}
	if err != nil {
		return err
	}
	var l []*Instance
	if err := json.Unmarshal(b, &l); err != nil {
		return fmt.Errorf("%s invalide : %w", m.file, err)
	}
	m.list = l
	return nil
}

func (m *Manager) save() error {
	b, err := json.MarshalIndent(m.list, "", " ")
	if err != nil {
		return err
	}
	tmp := m.file + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, m.file)
}

func (m *Manager) find(name string) *Instance {
	for _, i := range m.list {
		if i.Name == name {
			return i
		}
	}
	return nil
}

// Get renvoie l'instance de ce nom.
func (m *Manager) Get(name string) (Instance, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.reload() != nil {
		return Instance{}, false
	}
	if i := m.find(name); i != nil {
		return *i, true
	}
	return Instance{}, false
}

// List renvoie les instances par ordre alphabétique.
func (m *Manager) List() []Instance {
	m.mu.Lock()
	defer m.mu.Unlock()
	_ = m.reload()
	out := make([]Instance, 0, len(m.list))
	for _, i := range m.list {
		out = append(out, *i)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Name < out[b].Name })
	return out
}

// FreeVolumes renvoie les volumes de travail laboxpilot-*-work qui existent sur
// l'hôte Docker sans être montés par une instance (instances supprimées sans
// purge) : ils peuvent être repris à la création.
func (m *Manager) FreeVolumes(ctx context.Context) ([]string, error) {
	names, err := m.eng.ListVolumes(ctx, "laboxpilot-")
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.reload(); err != nil {
		return nil, err
	}
	used := map[string]bool{}
	for _, i := range m.list {
		if w := i.WorkMount(); w.Type == "volume" {
			used[w.Source] = true
		}
	}
	out := []string{}
	for _, n := range names {
		if workVolumeRe.MatchString(n) && !used[n] {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out, nil
}

// isNoSuchImage reconnaît l'erreur de Docker quand l'image du conteneur est absente.
func isNoSuchImage(err error) bool {
	var de *docker.Error
	return errors.As(err, &de) && de.Status == 404 && strings.Contains(strings.ToLower(de.Message), "no such image")
}

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w : %s", ErrInvalid, fmt.Sprintf(format, a...))
}

// Create crée et démarre une instance ; en cas d'échec, ce qui a été créé est retiré.
func (m *Manager) Create(ctx context.Context, name, distro string, o Options) (Instance, error) {
	if !nameRe.MatchString(name) {
		return Instance{}, invalid("nom %q (minuscules, chiffres et tirets, 1 à 31 caractères, commence par une lettre)", name)
	}
	image, ok := m.images[distro]
	if !ok && o.Snapshot == "" {
		return Instance{}, invalid("distribution %q inconnue (disponibles : %v)", distro, m.Distros())
	}
	if o.MemoryMB == 0 {
		o.MemoryMB = 2048
	}
	if o.CPUs == 0 {
		o.CPUs = 2
	}
	if o.Pids == 0 {
		o.Pids = 512
	}
	if err := m.checkResources(ctx, o.MemoryMB, o.CPUs, o.Pids); err != nil {
		return Instance{}, err
	}
	for _, t := range o.Tools {
		if !slices.Contains(KnownTools, t) {
			return Instance{}, invalid("outil inconnu %q (connus : %v)", t, KnownTools)
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.reload(); err != nil {
		return Instance{}, err
	}
	if m.find(name) != nil {
		return Instance{}, ErrExists
	}
	work, err := m.resolveWork(name, o.Work)
	if err != nil {
		return Instance{}, err
	}
	if o.Snapshot != "" {
		s, err := m.findSnapshot(ctx, o.Snapshot)
		if err != nil {
			return Instance{}, err
		}
		image, distro = s.Ref, s.Distro
	}
	inst := &Instance{
		Name: name, Description: o.Description, Owner: o.Owner, Distro: distro, Image: image,
		MemoryMB: o.MemoryMB, CPUs: o.CPUs, Pids: o.Pids, Tools: slices.Clone(o.Tools),
		Root: o.Root, RootCaps: o.Root, Work: work, Forward: o.Forward,
	}
	if err := m.extraConfig(ctx, inst, o); err != nil {
		return Instance{}, err
	}
	labels := map[string]string{"laboxpilot.managed": "true", "laboxpilot.instance": name}
	// Réseau propre sans accès Internet par défaut (internal) ; ouvert ensuite
	// par un administrateur (SetInternet), ou dès la création (Options.Internet).
	if err := m.eng.CreateNetwork(ctx, docker.NetworkSpec{Name: NetworkName(name), Labels: labels, Internal: !o.Internet}); err != nil {
		return Instance{}, err
	}
	rollback := func(container bool) {
		bg := context.WithoutCancel(ctx)
		if container {
			_ = m.eng.RemoveContainer(bg, ContainerName(name), true)
		}
		_ = m.eng.RemoveNetwork(bg, NetworkName(name))
		if work == nil { // volume créé pour l'instance ; jamais un volume repris ni un dossier de l'hôte
			_ = m.eng.RemoveVolume(bg, VolumeName(name))
		}
	}
	if err := m.createContainer(ctx, inst); err != nil {
		rollback(true)
		if isNoSuchImage(err) {
			return Instance{}, fmt.Errorf("%w : %s n'existe pas sur l'hôte Docker. Les images se construisent "+
				"au déploiement (docker compose up -d), ou à la main : docker compose build image-debian image-ubuntu", ErrImageMissing, image)
		}
		return Instance{}, err
	}
	if err := m.eng.StartContainer(ctx, ContainerName(name)); err != nil {
		rollback(true)
		return Instance{}, err
	}
	inst.Created = m.now().UTC()
	m.list = append(m.list, inst)
	if err := m.save(); err != nil {
		m.list = m.list[:len(m.list)-1]
		rollback(true)
		return Instance{}, err
	}
	return *inst, nil
}

// extraConfig valide et pose sur inst les ports, volumes supplémentaires et
// réseaux demandés à la création. Verrou tenu, liste chargée.
func (m *Manager) extraConfig(ctx context.Context, inst *Instance, o Options) error {
	if len(o.Ports) > 0 {
		ports, err := normPorts(o.Ports)
		if err != nil {
			return err
		}
		for _, other := range m.list {
			for _, q := range other.Ports {
				for _, p := range ports {
					if p.clash(q) {
						return invalid("port hôte %d/%s déjà publié par l'instance %q (%s)", p.Host, p.Proto, other.Name, q)
					}
				}
			}
		}
		inst.Ports = ports
	}
	if len(o.Mounts) > 0 {
		mounts, err := m.normMounts(inst, o.Mounts, o.Admin)
		if err != nil {
			return err
		}
		inst.Mounts = mounts
	}
	if len(o.Networks) > 0 {
		managed, err := m.ManagedNetworks(ctx)
		if err != nil {
			return err
		}
		want := []string{}
		for _, n := range o.Networks {
			if n = strings.TrimSpace(n); n != "" && !slices.Contains(want, n) {
				want = append(want, n)
			}
		}
		if len(want) > MaxNetworks {
			return invalid("%d réseaux supplémentaires au plus", MaxNetworks)
		}
		for _, n := range want {
			k := slices.IndexFunc(managed, func(x ManagedNetwork) bool { return x.Name == n })
			if k < 0 {
				return invalid("réseau %q : pas un réseau géré par laBoxPilot", n)
			}
			if managed[k].Instance != "" {
				return invalid("réseau %q : réseau propre de l'instance %s, réservé à elle ; utiliser un réseau partagé", n, managed[k].Instance)
			}
		}
		sort.Strings(want)
		inst.Networks = want
	}
	return nil
}

// ForwardCaps sont les capacités ajoutées quand le routage IP est autorisé :
// NET_ADMIN (routes, iptables/nftables, interfaces) et NET_RAW (iptables,
// ping). Utilisables seulement en root (console root, exec avec as_root).
var ForwardCaps = []string{"NET_ADMIN", "NET_RAW"}

// ForwardSysctls sont les sysctls posés quand le routage IP est autorisé.
var ForwardSysctls = map[string]string{"net.ipv4.ip_forward": "1"}

// spec décrit le conteneur d'une instance.
func spec(i *Instance) docker.Spec {
	s := docker.Spec{
		Image: i.Image, Hostname: i.Name, User: User,
		Cmd: IdleCmd, Env: []string{"LANG=C.UTF-8"},
		Binds:   []string{i.WorkMount().Source + ":" + WorkPath},
		Labels:  map[string]string{"laboxpilot.managed": "true", "laboxpilot.instance": i.Name},
		Network: NetworkName(i.Name), MemoryBytes: int64(i.MemoryMB) << 20, NanoCPUs: int64(i.CPUs * 1e9), PidsLimit: i.Pids,
	}
	if i.RootCaps {
		s.CapAdd = slices.Clone(RootCaps)
		if !i.NoBoot {
			s.User, s.Cmd = RootUser, BootCmd
		}
	}
	if i.Forward {
		s.CapAdd = append(s.CapAdd, ForwardCaps...)
		s.Sysctls = maps.Clone(ForwardSysctls)
	}
	for _, mt := range i.Mounts {
		s.Binds = append(s.Binds, mt.String())
	}
	for _, p := range i.Ports {
		s.Ports = append(s.Ports, docker.PortBinding{IP: p.IP, Host: p.Host, Container: p.Container, Proto: p.Proto})
	}
	return s
}

// createContainer crée le conteneur de i puis le relie à ses réseaux
// supplémentaires (Docker ne prend qu'un réseau à la création selon la
// version de l'API). Le conteneur créé reste en place en cas d'erreur.
func (m *Manager) createContainer(ctx context.Context, i *Instance) error {
	cn := ContainerName(i.Name)
	if _, err := m.eng.CreateContainer(ctx, cn, spec(i)); err != nil {
		return err
	}
	for _, n := range i.Networks {
		if err := m.eng.ConnectNetwork(ctx, n, cn); err != nil {
			return fmt.Errorf("réseau %s : %w", n, err)
		}
	}
	return nil
}

// recreate remplace le conteneur de l'instance par un conteneur décrit par
// next, en remettant le conteneur d'origine (prev) si la création ou le
// démarrage échoue. start : démarrer le nouveau conteneur. À appeler verrou tenu.
func (m *Manager) recreate(ctx context.Context, prev, next *Instance, start bool) error {
	cn := ContainerName(prev.Name)
	if err := m.eng.RemoveContainer(ctx, cn, true); err != nil {
		return err
	}
	restore := func() {
		bg := context.WithoutCancel(ctx)
		_ = m.eng.RemoveContainer(bg, cn, true)
		if rerr := m.createContainer(bg, prev); rerr == nil && start {
			_ = m.eng.StartContainer(bg, cn)
		}
	}
	if err := m.createContainer(ctx, next); err != nil {
		restore()
		return err
	}
	if start {
		if err := m.eng.StartContainer(ctx, cn); err != nil {
			restore()
			return err
		}
	}
	return nil
}

// SetPorts remplace les ports publiés de l'instance. Docker ne modifie pas les
// publications d'un conteneur existant : le conteneur est recréé (/work
// conservé, le reste du système de fichiers repart de l'image) et redémarré
// s'il tournait. Un port hôte déjà publié par une autre instance est refusé ;
// un port pris hors laBoxPilot fait échouer le démarrage, et l'ancien
// conteneur est alors remis. recreated indique si le conteneur a été recréé.
func (m *Manager) SetPorts(ctx context.Context, name string, ports []Port) (inst Instance, recreated bool, err error) {
	ports, err = normPorts(ports)
	if err != nil {
		return Instance{}, false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.must(name); err != nil {
		return Instance{}, false, err
	}
	i := m.find(name)
	if slices.Equal(i.Ports, ports) {
		return *i, false, nil
	}
	for _, o := range m.list {
		if o.Name == name {
			continue
		}
		for _, q := range o.Ports {
			for _, p := range ports {
				if p.clash(q) {
					return *i, false, invalid("port hôte %d/%s déjà publié par l'instance %q (%s)", p.Host, p.Proto, o.Name, q)
				}
			}
		}
	}
	running := true
	if info, ierr := m.eng.Inspect(ctx, ContainerName(name)); ierr == nil {
		running = info.Running
	}
	prev, next := *i, *i
	next.Ports = ports
	if _, err := m.snapshotBefore(ctx, &prev, &next, "avant changement des ports"); err != nil {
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

// Services indique si le conteneur démarre les services activés (lbp-boot en
// root) : il faut les capacités root et que l'option n'ait pas été coupée.
func (i Instance) Services() bool { return i.RootCaps && !i.NoBoot }

// SetServices active ou coupe le démarrage des services (lbp-boot, systemctl
// de remplacement). L'activation donne au conteneur les capacités root
// (RootCaps) s'il ne les a pas, sans autoriser pour autant les commandes root.
// Si le conteneur n'a pas le systemctl de remplacement (image antérieure,
// autre image), laBoxPilot l'installe d'abord selon la distribution (voir
// ServicesPlan) : capacités root ajoutées si besoin (recréation), paquets et
// fichiers en root, puis activation. Le processus principal et son
// utilisateur ne changent pas à chaud : le conteneur est recréé dans les deux
// sens (snapshot automatique), redémarré s'il tournait.
func (m *Manager) SetServices(ctx context.Context, name string, enabled bool) (inst Instance, recreated bool, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.must(name); err != nil {
		return Instance{}, false, err
	}
	i := m.find(name)
	if i.Services() == enabled {
		return *i, false, nil
	}
	running := true
	if info, ierr := m.eng.Inspect(ctx, ContainerName(name)); ierr == nil {
		running = info.Running
	}
	if enabled && m.run != nil {
		plan, err := m.servicesPlan(ctx, i)
		if err != nil {
			return *i, false, err
		}
		if !plan.Supported {
			return *i, false, invalid("systemctl de remplacement impossible sur %s : %s", plan.Distro, plan.Reason)
		}
		if !plan.Installed {
			if !i.RootCaps {
				// Étape 1 : capacités root (apt, dpkg…), services encore coupés.
				prev, next := *i, *i
				next.RootCaps, next.NoBoot = true, true
				if _, err := m.snapshotBefore(ctx, &prev, &next, "avant installation de systemctl (capacités root)"); err != nil {
					return prev, false, err
				}
				i.Image = prev.Image
				if err := m.recreate(ctx, &prev, &next, true); err != nil {
					_ = m.save()
					return prev, false, err
				}
				m.prune(ctx, name)
				*i = next
				recreated = true
				if err := m.save(); err != nil {
					return *i, true, err
				}
			}
			// Étape 2 : installation en root.
			if err := m.install(ctx, name, plan); err != nil {
				return *i, recreated, fmt.Errorf("installation de systemctl dans %q : %w", name, err)
			}
			// Le snapshot suivant (donc le nouveau conteneur) porte le label.
			m.snapLabels = map[string]string{SystemctlLabel: SystemctlName + " (installé par laBoxPilot)"}
			defer func() { m.snapLabels = nil }()
		}
	}
	prev, next := *i, *i
	next.NoBoot = !enabled
	if enabled {
		next.RootCaps = true
	}
	note := "avant activation des services"
	if !enabled {
		note = "avant arrêt des services au démarrage"
	}
	if _, err := m.snapshotBefore(ctx, &prev, &next, note); err != nil {
		return prev, recreated, err
	}
	i.Image = prev.Image // conteneur figé : le garder même si la recréation échoue
	if err := m.recreate(ctx, &prev, &next, running); err != nil {
		_ = m.save()
		return prev, recreated, err
	}
	m.prune(ctx, name)
	*i = next
	if err := m.save(); err != nil {
		return *i, true, err
	}
	return *i, true, nil
}

// SetForward autorise ou interdit le routage IP de l'instance (ip_forward et
// ForwardCaps). Docker ne modifie ni les sysctls ni les capacités d'un
// conteneur existant : le conteneur est recréé dans les deux sens, après un
// snapshot automatique, et redémarré s'il tournait. recreated indique si le
// conteneur a été recréé.
func (m *Manager) SetForward(ctx context.Context, name string, enabled bool) (inst Instance, recreated bool, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.must(name); err != nil {
		return Instance{}, false, err
	}
	i := m.find(name)
	if i.Forward == enabled {
		return *i, false, nil
	}
	running := true
	if info, ierr := m.eng.Inspect(ctx, ContainerName(name)); ierr == nil {
		running = info.Running
	}
	prev, next := *i, *i
	next.Forward = enabled
	note := "avant autorisation du routage IP"
	if !enabled {
		note = "avant retrait du routage IP"
	}
	if _, err := m.snapshotBefore(ctx, &prev, &next, note); err != nil {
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

// SetRoot active ou désactive l'accès root. L'activation sur un conteneur créé
// sans RootCaps le recrée (Docker ne modifie pas les capacités d'un conteneur
// existant) : /work est conservé, le reste du système de fichiers (paquets,
// /home/agent) repart de l'image. La désactivation ne recrée rien. recreated
// indique si le conteneur a été recréé.
func (m *Manager) SetRoot(ctx context.Context, name string, enabled bool) (inst Instance, recreated bool, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.must(name); err != nil {
		return Instance{}, false, err
	}
	i := m.find(name)
	if i.Root == enabled {
		return *i, false, nil
	}
	prev := *i
	if enabled && !i.RootCaps {
		next := *i
		next.Root, next.RootCaps = true, true
		if _, err := m.snapshotBefore(ctx, &prev, &next, "avant activation de l'accès root"); err != nil {
			return *i, false, err
		}
		i.Image = prev.Image // conteneur figé : le garder même si la recréation échoue
		defer m.prune(ctx, name)
		cn := ContainerName(name)
		if err := m.eng.RemoveContainer(ctx, cn, true); err != nil {
			_ = m.save()
			return prev, false, err
		}
		if err := m.createContainer(ctx, &next); err != nil {
			// Remettre le conteneur d'origine pour ne pas laisser l'instance sans conteneur.
			bg := context.WithoutCancel(ctx)
			_ = m.eng.RemoveContainer(bg, cn, true)
			if rerr := m.createContainer(bg, &prev); rerr == nil {
				_ = m.eng.StartContainer(bg, cn)
			}
			_ = m.save()
			return prev, false, err
		}
		// Le conteneur porte désormais RootCaps : l'enregistrer même si le démarrage échoue.
		*i, recreated = next, true
		err = m.eng.StartContainer(ctx, cn)
	} else {
		i.Root = enabled
	}
	if serr := m.save(); serr != nil {
		if !recreated {
			*i = prev
		}
		return *i, recreated, serr
	}
	return *i, recreated, err
}

func (m *Manager) must(name string) error {
	if err := m.reload(); err != nil {
		return err
	}
	if m.find(name) == nil {
		return ErrNotFound
	}
	return nil
}

// Start démarre l'instance.
func (m *Manager) Start(ctx context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.must(name); err != nil {
		return err
	}
	return m.eng.StartContainer(ctx, ContainerName(name))
}

// Stop arrête l'instance (le volume est conservé).
func (m *Manager) Stop(ctx context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.must(name); err != nil {
		return err
	}
	return m.eng.StopContainer(ctx, ContainerName(name))
}

// Status renvoie l'état Docker de l'instance : running, exited, missing...
func (m *Manager) Status(ctx context.Context, name string) (string, error) {
	st, err := m.State(ctx, name)
	return st.Status, err
}

// State décrit le conteneur d'une instance tel que Docker le voit.
type State struct {
	Status    string   // running, exited, missing...
	Packages  []string // paquets installés de base (label de l'image)
	Systemctl string   // systemctl de remplacement et sa version (label de l'image)
	// Boot : le processus principal tourne en root (lbp-boot), donc les
	// services activés repartent au démarrage. Faux pour un conteneur créé
	// avant lbp-boot, même avec l'accès root : il faut le recréer.
	Boot bool
}

// State renvoie l'état Docker de l'instance et ce que déclare son image
// (labels repris par le conteneur, donc ceux de l'image qui l'a créé).
func (m *Manager) State(ctx context.Context, name string) (State, error) {
	if _, ok := m.Get(name); !ok {
		return State{}, ErrNotFound
	}
	info, err := m.eng.Inspect(ctx, ContainerName(name))
	if docker.IsNotFound(err) {
		return State{Status: "missing"}, nil
	}
	if err != nil {
		return State{}, err
	}
	return State{Status: info.Status, Packages: strings.Fields(info.Labels[PackagesLabel]), Systemctl: info.Labels[SystemctlLabel], Boot: info.User == RootUser}, nil
}

// Remove supprime l'instance, son conteneur et son réseau ; avec purge, aussi
// son volume /work (irréversible ; un dossier de l'hôte monté n'est pas touché).
func (m *Manager) Remove(ctx context.Context, name string, purge bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.must(name); err != nil {
		return err
	}
	if err := m.eng.RemoveContainer(ctx, ContainerName(name), true); err != nil {
		return err
	}
	// Les autres instances reliées au réseau isolé de celle-ci en sont détachées
	// (Docker refuse de supprimer un réseau qui a encore des conteneurs).
	own := NetworkName(name)
	detached := false
	for _, o := range m.list {
		if o.Name != name && slices.Contains(o.Networks, own) {
			if err := m.eng.DisconnectNetwork(ctx, own, ContainerName(o.Name)); err != nil {
				return err
			}
			o.Networks = slices.DeleteFunc(o.Networks, func(n string) bool { return n == own })
			if len(o.Networks) == 0 {
				o.Networks = nil
			}
			detached = true
		}
	}
	if detached {
		if err := m.save(); err != nil {
			return err
		}
	}
	if err := m.eng.RemoveNetwork(ctx, own); err != nil {
		return err
	}
	// Purge : le volume nommé seulement ; un dossier de l'hôte n'est jamais effacé.
	if w := m.find(name).WorkMount(); purge && w.Type == "volume" {
		if err := m.eng.RemoveVolume(ctx, w.Source); err != nil {
			return err
		}
	}
	// Purge : aussi les volumes supplémentaires propres à l'instance.
	if purge {
		if err := m.purgeMounts(ctx, m.find(name)); err != nil {
			return err
		}
	}
	// Purge : aussi les snapshots (sauf ceux dont partent d'autres instances).
	// Sans purge, ils restent et permettent de recréer l'instance.
	if purge {
		m.removeSnapshots(ctx, name)
	}
	m.list = slices.DeleteFunc(m.list, func(i *Instance) bool { return i.Name == name })
	return m.save()
}

// ManagedNetwork est un réseau géré par laBoxPilot (label laboxpilot.managed).
type ManagedNetwork struct {
	Name     string `json:"name"`
	Instance string `json:"instance,omitempty"` // instance dont c'est le réseau isolé ; vide : autre réseau géré
	// Shared : réseau partagé (segment créé à part, auquel se branchent des
	// instances) ; Owner : compte qui l'a créé ; Subnet : plage IPv4.
	Shared bool   `json:"shared,omitempty"`
	Owner  string `json:"owner,omitempty"`
	Subnet string `json:"subnet,omitempty"`
	// Internet : sortie autorisée (bridge avec passerelle et NAT) ; faux :
	// réseau internal (ni sortie, ni ports publiés par Docker sur ce réseau).
	Internet bool `json:"internet"`
}

// ManagedNetworks renvoie les réseaux Docker gérés par laBoxPilot, par nom.
func (m *Manager) ManagedNetworks(ctx context.Context) ([]ManagedNetwork, error) {
	nets, err := m.eng.ListNetworks(ctx, ManagedLabel, "true")
	if err != nil {
		return nil, err
	}
	out := make([]ManagedNetwork, 0, len(nets))
	for _, n := range nets {
		out = append(out, ManagedNetwork{Name: n.Name, Instance: n.Labels[InstanceLabel], Internet: !n.Internal,
			Shared: n.Labels[InstanceLabel] == "", Owner: n.Labels[OwnerLabel], Subnet: n.Subnet})
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Name < out[b].Name })
	return out, nil
}

// MaxDescription est la longueur maximale (en caractères) d'une description modifiée.
const MaxDescription = 500

// SetDescription remplace la description de l'instance. Elle n'est connue que
// de laBoxPilot (pas de label Docker) : rien n'est recréé.
func (m *Manager) SetDescription(name, desc string) (Instance, error) {
	desc = strings.TrimSpace(desc)
	if utf8.RuneCountInString(desc) > MaxDescription {
		return Instance{}, invalid("description de %d caractères au plus", MaxDescription)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.must(name); err != nil {
		return Instance{}, err
	}
	i := m.find(name)
	if i.Description == desc {
		return *i, nil
	}
	prev := i.Description
	i.Description = desc
	if err := m.save(); err != nil {
		i.Description = prev
		return *i, err
	}
	return *i, nil
}

// SetNetworks remplace les réseaux supplémentaires de l'instance (en plus de
// son réseau isolé) : chacun doit être un réseau géré par laBoxPilot. Les
// changements sont appliqués à chaud (docker network connect / disconnect),
// sans recréer le conteneur. En cas d'échec, ce qui a été appliqué est défait.
func (m *Manager) SetNetworks(ctx context.Context, name string, nets []string) (Instance, error) {
	want := []string{}
	for _, n := range nets {
		n = strings.TrimSpace(n)
		if n != "" && !slices.Contains(want, n) {
			want = append(want, n)
		}
	}
	sort.Strings(want)
	if len(want) > MaxNetworks {
		return Instance{}, invalid("%d réseaux supplémentaires au plus", MaxNetworks)
	}
	if slices.Contains(want, NetworkName(name)) {
		return Instance{}, invalid("%s est déjà le réseau isolé de l'instance", NetworkName(name))
	}
	managed, err := m.ManagedNetworks(ctx)
	if err != nil {
		return Instance{}, err
	}
	known, owned := map[string]bool{}, map[string]string{}
	for _, n := range managed {
		known[n.Name] = true
		owned[n.Name] = n.Instance
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.must(name); err != nil {
		return Instance{}, err
	}
	i := m.find(name)
	for _, n := range want {
		if slices.Contains(i.Networks, n) {
			continue // rattachement existant : gardé tel quel
		}
		if !known[n] {
			return *i, invalid("réseau %q : pas un réseau géré par laBoxPilot", n)
		}
		// Le réseau propre d'une instance lui est réservé : relier des
		// instances passe par un réseau partagé.
		if o := owned[n]; o != "" {
			return *i, invalid("réseau %q : réseau propre de l'instance %s, réservé à elle ; utiliser un réseau partagé", n, o)
		}
	}
	cn := ContainerName(name)
	var added, removed []string
	undo := func() {
		bg := context.WithoutCancel(ctx)
		for _, n := range added {
			_ = m.eng.DisconnectNetwork(bg, n, cn)
		}
		for _, n := range removed {
			_ = m.eng.ConnectNetwork(bg, n, cn)
		}
	}
	for _, n := range i.Networks {
		if !slices.Contains(want, n) {
			if err := m.eng.DisconnectNetwork(ctx, n, cn); err != nil {
				undo()
				return *i, fmt.Errorf("réseau %s : %w", n, err)
			}
			removed = append(removed, n)
		}
	}
	for _, n := range want {
		if !slices.Contains(i.Networks, n) {
			if err := m.eng.ConnectNetwork(ctx, n, cn); err != nil {
				undo()
				return *i, fmt.Errorf("réseau %s : %w", n, err)
			}
			added = append(added, n)
		}
	}
	prev := i.Networks
	i.Networks = want
	if len(want) == 0 {
		i.Networks = nil
	}
	if err := m.save(); err != nil {
		undo()
		i.Networks = prev
		return *i, err
	}
	return *i, nil
}

// SetInternet autorise ou coupe l'accès Internet d'un réseau géré. Docker ne
// modifie pas l'option internal d'un réseau existant : le réseau est recréé à
// l'identique (labels, plage d'adresses), ses conteneurs en sont détachés puis
// rattachés à chaud (instances arrêtées comprises), dans l'ordre de leurs
// adresses : l'IPAM de Docker attribuant les adresses dans l'ordre, chacun
// retrouve en général la sienne. Pas d'adresse fixe : Docker ne réserve pas
// l'adresse fixe d'un conteneur arrêté, qui pourrait alors ne plus démarrer
// (« Address already in use »). Les connexions établies sur ce réseau sont
// coupées. En cas d'échec, le réseau d'origine est remis.
func (m *Manager) SetInternet(ctx context.Context, network string, allowed bool) (ManagedNetwork, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.reload(); err != nil {
		return ManagedNetwork{}, err
	}
	return m.setInternet(ctx, network, allowed)
}

// setInternet : SetInternet, verrou tenu et liste chargée.
func (m *Manager) setInternet(ctx context.Context, network string, allowed bool) (ManagedNetwork, error) {
	info, err := m.eng.InspectNetwork(ctx, network)
	if err != nil {
		if docker.IsNotFound(err) {
			return ManagedNetwork{}, invalid("réseau %q introuvable", network)
		}
		return ManagedNetwork{}, err
	}
	if info.Labels[ManagedLabel] != "true" {
		return ManagedNetwork{}, invalid("réseau %q : pas un réseau géré par laBoxPilot", network)
	}
	mn := ManagedNetwork{Name: network, Instance: info.Labels[InstanceLabel], Internet: !info.Internal}
	// L'accès Internet ne s'ouvre que sur le réseau propre d'une instance ; un
	// réseau partagé reste interne (on peut seulement couper un accès hérité).
	if allowed && mn.Instance == "" && !mn.Internet {
		return mn, invalid("réseau %q : réseau partagé, toujours interne ; l'accès Internet s'ouvre sur le réseau propre de l'instance", network)
	}
	if mn.Internet == allowed {
		return mn, nil
	}
	// Membres : conteneurs actifs vus par Docker, plus les instances reliées
	// mais arrêtées (absentes de l'inspection du réseau).
	// Ordre de rattachement : conteneurs actifs par adresse croissante, puis
	// les autres par nom.
	ips := map[string]netip.Addr{}
	var members []string
	for _, c := range info.Members {
		members = append(members, c.Name)
		if a, err := netip.ParseAddr(c.IPv4); err == nil {
			ips[c.Name] = a
		}
	}
	for _, i := range m.list {
		cn := ContainerName(i.Name)
		if (NetworkName(i.Name) == network || slices.Contains(i.Networks, network)) && !slices.Contains(members, cn) {
			members = append(members, cn)
		}
	}
	sort.Slice(members, func(a, b int) bool {
		ia, oka := ips[members[a]]
		ib, okb := ips[members[b]]
		if oka != okb {
			return oka
		}
		if oka && ia != ib {
			return ia.Less(ib)
		}
		return members[a] < members[b]
	})
	var detached []string
	attach := func(ctx context.Context, list []string) error {
		for _, cn := range list {
			if err := m.eng.ConnectNetwork(ctx, network, cn); err != nil {
				return fmt.Errorf("%s : %w", cn, err)
			}
		}
		return nil
	}
	restore := func() {
		bg := context.WithoutCancel(ctx)
		_ = m.eng.RemoveNetwork(bg, network)
		if err := m.eng.CreateNetwork(bg, info.NetworkSpec); err == nil {
			_ = attach(bg, detached)
		}
	}
	for _, cn := range members {
		if err := m.eng.DisconnectNetwork(ctx, network, cn); err != nil {
			bg := context.WithoutCancel(ctx)
			_ = attach(bg, detached)
			return mn, fmt.Errorf("%s : %w", cn, err)
		}
		detached = append(detached, cn)
	}
	if err := m.eng.RemoveNetwork(ctx, network); err != nil {
		_ = attach(context.WithoutCancel(ctx), detached)
		return mn, err
	}
	next := info.NetworkSpec
	next.Internal = !allowed
	if err := m.eng.CreateNetwork(ctx, next); err != nil {
		restore()
		return mn, err
	}
	if err := attach(ctx, detached); err != nil {
		restore()
		return mn, err
	}
	mn.Internet = allowed
	return mn, nil
}

// sharedNameRe : nom court d'un réseau partagé (comme un nom d'instance).
var sharedNameRe = nameRe

// SharedNetworkOptions décrit un réseau partagé à créer.
type SharedNetworkOptions struct {
	Name   string // nom court ; le réseau Docker s'appelle SharedPrefix+Name
	Subnet string // plage IPv4 (ex. 10.20.0.0/24) ; vide : choisie par Docker
	Owner  string // compte propriétaire
}

// CreateSharedNetwork crée un réseau partagé : un bridge géré par laBoxPilot,
// propre à aucune instance, auquel les instances se branchent (SetNetworks).
// Toujours interne (sans passerelle ni NAT) : il ne sert qu'aux échanges entre
// instances ; l'accès Internet passe par le réseau propre de chaque instance.
func (m *Manager) CreateSharedNetwork(ctx context.Context, o SharedNetworkOptions) (ManagedNetwork, error) {
	name := strings.TrimPrefix(strings.TrimSpace(o.Name), SharedPrefix)
	if !sharedNameRe.MatchString(name) {
		return ManagedNetwork{}, invalid("nom de réseau %q : lettres minuscules, chiffres et tirets, 1 à 32 caractères, commençant par une lettre", o.Name)
	}
	spec := docker.NetworkSpec{Name: SharedPrefix + name, Internal: true,
		Labels: map[string]string{ManagedLabel: "true", OwnerLabel: o.Owner}}
	if o.Owner == "" {
		delete(spec.Labels, OwnerLabel)
	}
	subnet := strings.TrimSpace(o.Subnet)
	if subnet != "" {
		p, err := netip.ParsePrefix(subnet)
		if err != nil || !p.Addr().Is4() {
			return ManagedNetwork{}, invalid("sous-réseau %q : notation CIDR IPv4 attendue (ex. 10.20.0.0/24)", subnet)
		}
		if p.Bits() < 16 || p.Bits() > 29 {
			return ManagedNetwork{}, invalid("sous-réseau %q : masque entre /16 et /29", subnet)
		}
		if p.Masked() != p {
			return ManagedNetwork{}, invalid("sous-réseau %q : adresse de réseau attendue (%s)", subnet, p.Masked())
		}
		subnet = p.String()
		spec.IPAM = []docker.IPAMPool{{Subnet: subnet, Gateway: p.Addr().Next().String()}}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	managed, err := m.ManagedNetworks(ctx)
	if err != nil {
		return ManagedNetwork{}, err
	}
	if slices.ContainsFunc(managed, func(n ManagedNetwork) bool { return n.Name == spec.Name }) {
		return ManagedNetwork{}, invalid("le réseau %s existe déjà", spec.Name)
	}
	if err := m.eng.CreateNetwork(ctx, spec); err != nil {
		return ManagedNetwork{}, err
	}
	return ManagedNetwork{Name: spec.Name, Shared: true, Owner: o.Owner, Subnet: subnet}, nil
}

// RemoveSharedNetwork supprime un réseau partagé que plus aucun conteneur
// n'utilise (instances arrêtées comprises).
func (m *Manager) RemoveSharedNetwork(ctx context.Context, network string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	info, err := m.eng.InspectNetwork(ctx, network)
	if err != nil {
		if docker.IsNotFound(err) {
			return invalid("réseau %q introuvable", network)
		}
		return err
	}
	if info.Labels[ManagedLabel] != "true" || info.Labels[InstanceLabel] != "" {
		return invalid("réseau %q : pas un réseau partagé géré par laBoxPilot", network)
	}
	var users []string
	for _, i := range m.list {
		if slices.Contains(i.Networks, network) {
			users = append(users, i.Name)
		}
	}
	for _, c := range info.Members {
		if n := strings.TrimPrefix(c.Name, "laboxpilot-"); !slices.Contains(users, n) {
			users = append(users, n)
		}
	}
	if len(users) > 0 {
		sort.Strings(users)
		return invalid("réseau %s encore utilisé par : %s", network, strings.Join(users, ", "))
	}
	return m.eng.RemoveNetwork(ctx, network)
}
