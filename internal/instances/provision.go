package instances

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/vLab-BZH/laboxpilot/internal/docker"
)

// Runner exécute des commandes et dépose des fichiers dans le conteneur d'une
// instance (docker.Client). Sert à installer le systemctl de remplacement.
type Runner interface {
	Exec(ctx context.Context, name string, o docker.ExecOpts) (*docker.ExecResult, error)
	PutFile(ctx context.Context, name, file string, data []byte, mode int64, uid, gid int) error
}

// SetRunner permet l'installation du systemctl de remplacement dans les
// conteneurs (activation de systemctl sur une instance dont l'image ne l'a
// pas). cache : dossier où garder systemctl3.py téléchargé et vérifié.
func (m *Manager) SetRunner(r Runner, cache string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.run, m.bootCache = r, cache
}

// docker-systemctl-replacement (Guido U. Draheim, EUPL-1.2) : version figée et
// vérifiée, la même que dans images/*/Dockerfile.
const (
	SystemctlVersion = "1.7.1097"
	SystemctlSHA256  = "5f5a47f321c7a8881dfd01f774106dc4012d664bee238eada86a7112674fea93"
	SystemctlURL     = "https://raw.githubusercontent.com/gdraheim/docker-systemctl-replacement/v" + SystemctlVersion + "/files/docker/systemctl3.py"
	// SystemctlName est la valeur du label SystemctlLabel.
	SystemctlName = "docker-systemctl-replacement " + SystemctlVersion
	// Chemins dans le conteneur.
	SystemctlPath = "/usr/bin/systemctl"
	BootPath      = "/usr/local/sbin/lbp-boot"
)

// lbpBoot : copie de images/common/lbp-boot (test d'égalité).
//
//go:embed boot/lbp-boot
var lbpBoot []byte

// systemctlSum : empreinte attendue (remplaçable dans les tests).
var systemctlSum = SystemctlSHA256

// fetchSystemctl télécharge systemctl3.py (remplaçable dans les tests).
var fetchSystemctl = func(ctx context.Context) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, SystemctlURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 4<<20))
}

// systemctlScript renvoie systemctl3.py, depuis le cache ou téléchargé, après
// vérification de son empreinte. Verrou tenu.
func (m *Manager) systemctlScript(ctx context.Context) ([]byte, error) {
	file := ""
	if m.bootCache != "" {
		file = filepath.Join(m.bootCache, "systemctl3-"+SystemctlVersion+".py")
		if b, err := os.ReadFile(file); err == nil && sha(b) == systemctlSum {
			return b, nil
		}
	}
	b, err := fetchSystemctl(ctx)
	if err != nil {
		return nil, fmt.Errorf("téléchargement de systemctl3.py (%s) : %w", SystemctlURL, err)
	}
	if got := sha(b); got != systemctlSum {
		return nil, fmt.Errorf("systemctl3.py : empreinte sha256 %s, attendu %s", got, systemctlSum)
	}
	if file != "" {
		if err := os.MkdirAll(m.bootCache, 0o700); err == nil {
			_ = os.WriteFile(file, b, 0o600)
		}
	}
	return b, nil
}

// PrefetchSystemctl télécharge et vérifie systemctl3.py dans le cache, au
// démarrage du serveur (après SetRunner), pour qu'il soit prêt à l'activation
// sans téléchargement à ce moment-là. Sans verrou : le téléchargement ne
// bloque pas les autres opérations.
func (m *Manager) PrefetchSystemctl(ctx context.Context) error {
	if m.bootCache == "" {
		return nil
	}
	_, err := m.systemctlScript(ctx)
	m.sysMu.Lock()
	m.sysErr = ""
	if err != nil {
		m.sysErr = err.Error()
	}
	m.sysMu.Unlock()
	return err
}

// SystemctlStatus est l'état de systemctl3.py côté serveur (Paramètres › Général).
type SystemctlStatus struct {
	Version string `json:"version"`          // version figée dans laBoxPilot
	URL     string `json:"url"`              // source
	SHA256  string `json:"sha256"`           // empreinte attendue
	File    string `json:"file,omitempty"`   // fichier en cache
	Cached  bool   `json:"cached"`           // présent dans le cache
	Valid   bool   `json:"valid"`            // empreinte conforme : utilisable
	Actual  string `json:"actual,omitempty"` // empreinte du fichier en cache
	Size    int64  `json:"size,omitempty"`
	// Fetched : date du fichier en cache (récupération).
	Fetched time.Time `json:"fetched,omitempty"`
	// Error : dernier échec de récupération (démarrage ou vérification).
	Error string `json:"error,omitempty"`
	// Latest : dernière version publiée en amont (vérification à la demande) ;
	// LatestError si elle n'a pas pu être lue.
	Latest      string    `json:"latest,omitempty"`
	LatestError string    `json:"latestError,omitempty"`
	Checked     time.Time `json:"checked,omitempty"`
}

// SystemctlStatus lit l'état du cache et vérifie l'empreinte du fichier.
func (m *Manager) SystemctlStatus() SystemctlStatus {
	st := SystemctlStatus{Version: SystemctlVersion, URL: SystemctlURL, SHA256: systemctlSum}
	m.sysMu.Lock()
	st.Error, st.Latest, st.LatestError, st.Checked = m.sysErr, m.sysLatest, m.sysLatestErr, m.sysChecked
	m.sysMu.Unlock()
	if m.bootCache == "" {
		st.Error = "installation de systemctl désactivée sur ce serveur"
		return st
	}
	st.File = filepath.Join(m.bootCache, "systemctl3-"+SystemctlVersion+".py")
	fi, err := os.Stat(st.File)
	if err != nil {
		return st
	}
	b, err := os.ReadFile(st.File)
	if err != nil {
		st.Error = err.Error()
		return st
	}
	st.Cached, st.Size, st.Fetched, st.Actual = true, fi.Size(), fi.ModTime(), sha(b)
	st.Valid = st.Actual == systemctlSum
	return st
}

// latestSystemctl lit la dernière version publiée de docker-systemctl-replacement
// (API GitHub ; remplaçable dans les tests).
var latestSystemctl = func(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com/repos/gdraheim/docker-systemctl-replacement/releases/latest", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GitHub : HTTP %d", resp.StatusCode)
	}
	var out struct {
		Tag string `json:"tag_name"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return "", err
	}
	return strings.TrimPrefix(out.Tag, "v"), nil
}

// CheckSystemctl vérifie le cache (récupère à nouveau le fichier s'il manque ou
// si son empreinte ne correspond pas) et lit la dernière version publiée.
func (m *Manager) CheckSystemctl(ctx context.Context) SystemctlStatus {
	if m.bootCache != "" {
		_ = m.PrefetchSystemctl(ctx)
	}
	latest, err := latestSystemctl(ctx)
	m.sysMu.Lock()
	m.sysLatest, m.sysLatestErr, m.sysChecked = latest, "", m.now()
	if err != nil {
		m.sysLatestErr = err.Error()
	}
	m.sysMu.Unlock()
	return m.SystemctlStatus()
}

func sha(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

// ServicesPlan décrit ce que l'activation de systemctl fera dans le conteneur
// d'une instance : distribution détectée, commandes lancées en root dans
// l'ordre, fichiers déposés par laBoxPilot, et l'équivalent Dockerfile.
type ServicesPlan struct {
	Distro    string `json:"distro"`           // ID de /etc/os-release
	Pretty    string `json:"pretty,omitempty"` // PRETTY_NAME
	Family    string `json:"family,omitempty"` // debian, rhel, suse, arch
	Supported bool   `json:"supported"`
	Reason    string `json:"reason,omitempty"` // pourquoi ce n'est pas pris en charge
	// Installed : systemctl de remplacement et lbp-boot déjà présents, rien à installer.
	Installed bool       `json:"installed"`
	RootCaps  bool       `json:"rootCaps"` // capacités root déjà données au conteneur
	Commands  []string   `json:"commands"` // lancées en root, dans l'ordre (sh -c)
	Files     []PlanFile `json:"files"`    // déposés par laBoxPilot après les commandes
	// Dockerfile : les mêmes étapes, à reprendre dans une image.
	Dockerfile string `json:"dockerfile"`
}

// PlanFile est un fichier déposé dans le conteneur.
type PlanFile struct {
	Path   string `json:"path"`
	Source string `json:"source"`
	SHA256 string `json:"sha256"`
}

// probeScript lit /etc/os-release et ce qui est déjà en place (en agent : rien
// n'est modifié).
const probeScript = `cat /etc/os-release 2>/dev/null || cat /usr/lib/os-release 2>/dev/null
echo "@@"
command -v python3 >/dev/null 2>&1 && echo python3
grep -q Draheim ` + SystemctlPath + ` 2>/dev/null && echo systemctl
[ -e ` + SystemctlPath + ` ] && echo systemctl-file
[ -x ` + BootPath + ` ] && echo lbp-boot
command -v dnf >/dev/null 2>&1 && echo dnf
true`

// osRelease analyse /etc/os-release (clé=valeur, valeurs éventuellement entre guillemets).
func osRelease(s string) map[string]string {
	out := map[string]string{}
	for _, l := range strings.Split(s, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(l), "=")
		if !ok || strings.HasPrefix(k, "#") {
			continue
		}
		out[k] = strings.Trim(v, `"'`)
	}
	return out
}

// planFor construit le plan à partir de la sortie de probeScript.
func planFor(out string, rootCaps bool) ServicesPlan {
	rel, found, _ := strings.Cut(out, "@@")
	has := strings.Fields(found)
	osr := osRelease(rel)
	p := ServicesPlan{Distro: osr["ID"], Pretty: osr["PRETTY_NAME"], RootCaps: rootCaps, Commands: []string{}, Files: []PlanFile{}}
	ids := append([]string{osr["ID"]}, strings.Fields(osr["ID_LIKE"])...)
	in := func(names ...string) bool {
		return slices.ContainsFunc(ids, func(id string) bool { return slices.Contains(names, id) })
	}
	switch {
	case in("alpine"):
		p.Reason = "Alpine utilise OpenRC : ses paquets ne fournissent pas d'unit files systemd, le systemctl de remplacement n'aurait rien à démarrer."
	case in("debian", "ubuntu"):
		p.Family = "debian"
	case in("rhel", "fedora", "centos"):
		p.Family = "rhel"
	case in("suse", "opensuse", "sles"):
		p.Family = "suse"
	case in("arch"):
		p.Family = "arch"
	case p.Distro == "":
		p.Reason = "distribution inconnue : /etc/os-release absent."
	default:
		p.Reason = fmt.Sprintf("distribution %q non prise en charge (Debian, Ubuntu, Fedora/RHEL et dérivées, openSUSE, Arch).", p.Distro)
	}
	p.Supported = p.Family != ""
	hasSC, hasBoot := slices.Contains(has, "systemctl"), slices.Contains(has, "lbp-boot")
	p.Installed = hasSC && hasBoot
	if !p.Supported {
		return p
	}
	var pkg, divert []string
	switch p.Family {
	case "debian":
		pkg = []string{"apt-get update", "DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends python3"}
		divert = []string{"dpkg-divert --local --rename --divert /usr/bin/systemctl.systemd --add " + SystemctlPath}
	case "rhel":
		mgr := "yum"
		if slices.Contains(has, "dnf") {
			mgr = "dnf"
		}
		pkg = []string{mgr + " install -y python3"}
	case "suse":
		pkg = []string{"zypper --non-interactive install python3"}
	case "arch":
		pkg = []string{"pacman -Sy --noconfirm python"}
	}
	if divert == nil {
		// Pas de dpkg-divert : le vrai systemctl, s'il existe, est mis de côté.
		divert = []string{"if [ -e " + SystemctlPath + " ] && ! grep -q Draheim " + SystemctlPath + "; then mv " + SystemctlPath + " /usr/bin/systemctl.systemd; fi"}
	}
	dirs := "mkdir -p /etc/systemd/system/multi-user.target.wants /usr/local/sbin"
	files := []PlanFile{
		{Path: SystemctlPath, Source: "systemctl3.py " + SystemctlVersion + " (" + SystemctlURL + ")", SHA256: SystemctlSHA256},
		{Path: BootPath, Source: "lbp-boot (images/common/lbp-boot de laBoxPilot)", SHA256: sha(lbpBoot)},
	}
	df := []string{"RUN " + strings.Join(append(append(slices.Clone(pkg), divert...), dirs), " \\\n && "),
		"ADD --chmod=755 --checksum=sha256:" + SystemctlSHA256 + " \\\n    " + SystemctlURL + " \\\n    " + SystemctlPath,
		"COPY --chmod=755 common/lbp-boot " + BootPath,
		`LABEL ` + SystemctlLabel + `="` + SystemctlName + `"`}
	p.Dockerfile = strings.Join(df, "\n")
	if p.Installed {
		return p
	}
	if !slices.Contains(has, "python3") {
		p.Commands = append(p.Commands, pkg...)
	}
	if !hasSC {
		p.Commands = append(p.Commands, divert...)
	}
	p.Commands = append(p.Commands, dirs)
	if !hasSC {
		p.Files = append(p.Files, files[0])
	}
	if !hasBoot {
		p.Files = append(p.Files, files[1])
	}
	return p
}

// ServicesPlan détecte la distribution du conteneur et ce que l'activation de
// systemctl y installera. Le conteneur doit tourner (détection par exec, en
// agent, sans rien modifier).
func (m *Manager) ServicesPlan(ctx context.Context, name string) (ServicesPlan, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.must(name); err != nil {
		return ServicesPlan{}, err
	}
	return m.servicesPlan(ctx, m.find(name))
}

// errNotRunning : la détection demande un conteneur démarré.
var errNotRunning = errors.New("conteneur arrêté")

func (m *Manager) servicesPlan(ctx context.Context, i *Instance) (ServicesPlan, error) {
	if m.run == nil {
		return ServicesPlan{}, invalid("installation de systemctl indisponible sur ce serveur")
	}
	info, err := m.eng.Inspect(ctx, ContainerName(i.Name))
	if err != nil {
		return ServicesPlan{}, err
	}
	if !info.Running {
		return ServicesPlan{}, fmt.Errorf("%w : démarrer l'instance %q : laBoxPilot y détecte la distribution et ce qu'il faut installer (%w)", ErrInvalid, i.Name, errNotRunning)
	}
	res, err := m.run.Exec(ctx, ContainerName(i.Name), docker.ExecOpts{Cmd: []string{"/bin/sh", "-c", probeScript}, User: User, MaxOutput: 64 << 10})
	if err != nil {
		return ServicesPlan{}, fmt.Errorf("détection de la distribution : %w", err)
	}
	return planFor(res.Stdout, i.RootCaps), nil
}

// install exécute le plan en root dans le conteneur (capacités root requises),
// puis vérifie le résultat. Verrou tenu.
func (m *Manager) install(ctx context.Context, name string, p ServicesPlan) error {
	c := ContainerName(name)
	// systemctl3.py d'abord : un téléchargement impossible ne laisse rien à moitié fait.
	var script []byte
	if slices.ContainsFunc(p.Files, func(f PlanFile) bool { return f.Path == SystemctlPath }) {
		b, err := m.systemctlScript(ctx)
		if err != nil {
			return err
		}
		script = b
	}
	for _, cmd := range p.Commands {
		res, err := m.run.Exec(ctx, c, docker.ExecOpts{Cmd: []string{"/bin/sh", "-c", cmd}, User: RootUser, MaxOutput: 16 << 10})
		if err != nil {
			return fmt.Errorf("%s : %w", cmd, err)
		}
		if res.ExitCode != 0 {
			return fmt.Errorf("%s : code de sortie %d : %s", cmd, res.ExitCode, tail(res.Stderr+res.Stdout, 600))
		}
	}
	for _, f := range p.Files {
		data := lbpBoot
		if f.Path == SystemctlPath {
			data = script
		}
		if err := m.run.PutFile(ctx, c, f.Path, data, 0o755, 0, 0); err != nil {
			return fmt.Errorf("copie de %s : %w", f.Path, err)
		}
	}
	res, err := m.run.Exec(ctx, c, docker.ExecOpts{Cmd: []string{"/bin/sh", "-c",
		"grep -q Draheim " + SystemctlPath + " && [ -x " + BootPath + " ] && python3 -c 'import sys' && " + SystemctlPath + " --version"}, User: RootUser, MaxOutput: 4 << 10})
	if err != nil {
		return fmt.Errorf("vérification : %w", err)
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("vérification après installation : code %d : %s", res.ExitCode, tail(res.Stderr+res.Stdout, 600))
	}
	return nil
}

func tail(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		s = "…" + s[len(s)-n:]
	}
	return s
}
