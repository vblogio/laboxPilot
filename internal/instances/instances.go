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
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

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
// bascule vers l'utilisateur _apt, setcap des paquets comme iputils-ping).
// Elles ne servent qu'aux commandes lancées en root : l'utilisateur « agent »
// n'en hérite pas, et no-new-privileges reste en place (sudo et les binaires
// setuid n'élèvent pas les droits).
var RootCaps = []string{"CHOWN", "DAC_OVERRIDE", "FOWNER", "FSETID", "SETUID", "SETGID", "SETFCAP", "KILL", "AUDIT_WRITE"}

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
	Image       string   `json:"image"`
	MemoryMB    int      `json:"memoryMB"`
	CPUs        float64  `json:"cpus"`
	Pids        int64    `json:"pids"`
	Tools       []string `json:"tools,omitempty"` // vide : outils par défaut
	// Root autorise les commandes en root (console et outil exec) ; activé par un administrateur.
	Root bool `json:"root,omitempty"`
	// RootCaps : le conteneur a été créé avec RootCaps. Il le reste quand Root
	// est désactivé (pour ne pas perdre les paquets installés) ; sans commande
	// root, ces capacités ne sont atteignables par personne.
	RootCaps bool      `json:"rootCaps,omitempty"`
	Created  time.Time `json:"created"`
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
	CreateNetwork(ctx context.Context, name string, labels map[string]string) error
	RemoveNetwork(ctx context.Context, name string) error
	RemoveVolume(ctx context.Context, name string) error
	CreateContainer(ctx context.Context, name string, s docker.Spec) (string, error)
	StartContainer(ctx context.Context, name string) error
	StopContainer(ctx context.Context, name string) error
	RemoveContainer(ctx context.Context, name string, force bool) error
	Inspect(ctx context.Context, name string) (docker.Info, error)
}

// Options de création ; les valeurs nulles prennent les défauts.
type Options struct {
	Description string
	Owner       string
	MemoryMB    int
	CPUs        float64
	Pids        int64
	Tools       []string
	Root        bool // accès root (apt install...) ; à réserver aux administrateurs côté interface
}

// Manager gère la liste des instances.
type Manager struct {
	mu     sync.Mutex
	file   string
	list   []*Instance
	eng    Engine
	images map[string]string // distribution -> image
	now    func() time.Time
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
	if !ok {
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
	switch {
	case o.MemoryMB < 256 || o.MemoryMB > 262144:
		return Instance{}, invalid("mémoire entre 256 et 262144 Mo")
	case o.CPUs < 0.1 || o.CPUs > 128:
		return Instance{}, invalid("CPU entre 0,1 et 128")
	case o.Pids < 32 || o.Pids > 65536:
		return Instance{}, invalid("processus entre 32 et 65536")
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
	inst := &Instance{
		Name: name, Description: o.Description, Owner: o.Owner, Distro: distro, Image: image,
		MemoryMB: o.MemoryMB, CPUs: o.CPUs, Pids: o.Pids, Tools: slices.Clone(o.Tools),
		Root: o.Root, RootCaps: o.Root,
	}
	labels := map[string]string{"laboxpilot.managed": "true", "laboxpilot.instance": name}
	if err := m.eng.CreateNetwork(ctx, NetworkName(name), labels); err != nil {
		return Instance{}, err
	}
	rollback := func(container bool) {
		bg := context.WithoutCancel(ctx)
		if container {
			_ = m.eng.RemoveContainer(bg, ContainerName(name), true)
		}
		_ = m.eng.RemoveNetwork(bg, NetworkName(name))
		_ = m.eng.RemoveVolume(bg, VolumeName(name))
	}
	if _, err := m.eng.CreateContainer(ctx, ContainerName(name), spec(inst)); err != nil {
		rollback(false)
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

// spec décrit le conteneur d'une instance.
func spec(i *Instance) docker.Spec {
	s := docker.Spec{
		Image: i.Image, Hostname: i.Name, User: User,
		Cmd: []string{"sleep", "infinity"}, Env: []string{"LANG=C.UTF-8"},
		Binds:   []string{VolumeName(i.Name) + ":/work"},
		Labels:  map[string]string{"laboxpilot.managed": "true", "laboxpilot.instance": i.Name},
		Network: NetworkName(i.Name), MemoryBytes: int64(i.MemoryMB) << 20, NanoCPUs: int64(i.CPUs * 1e9), PidsLimit: i.Pids,
	}
	if i.RootCaps {
		s.CapAdd = slices.Clone(RootCaps)
	}
	return s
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
		cn := ContainerName(name)
		if err := m.eng.RemoveContainer(ctx, cn, true); err != nil {
			return prev, false, err
		}
		if _, err := m.eng.CreateContainer(ctx, cn, spec(&next)); err != nil {
			// Remettre le conteneur d'origine pour ne pas laisser l'instance sans conteneur.
			bg := context.WithoutCancel(ctx)
			if _, rerr := m.eng.CreateContainer(bg, cn, spec(&prev)); rerr == nil {
				_ = m.eng.StartContainer(bg, cn)
			}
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
	if _, ok := m.Get(name); !ok {
		return "", ErrNotFound
	}
	info, err := m.eng.Inspect(ctx, ContainerName(name))
	if docker.IsNotFound(err) {
		return "missing", nil
	}
	if err != nil {
		return "", err
	}
	return info.Status, nil
}

// Remove supprime l'instance, son conteneur et son réseau ; avec purge, aussi
// son volume /work (irréversible).
func (m *Manager) Remove(ctx context.Context, name string, purge bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.must(name); err != nil {
		return err
	}
	if err := m.eng.RemoveContainer(ctx, ContainerName(name), true); err != nil {
		return err
	}
	if err := m.eng.RemoveNetwork(ctx, NetworkName(name)); err != nil {
		return err
	}
	if purge {
		if err := m.eng.RemoveVolume(ctx, VolumeName(name)); err != nil {
			return err
		}
	}
	m.list = slices.DeleteFunc(m.list, func(i *Instance) bool { return i.Name == name })
	return m.save()
}
