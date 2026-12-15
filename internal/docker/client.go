// Package docker est un client minimal de l'API Docker Engine, écrit sur la
// bibliothèque standard (HTTP sur socket unix ou TCP, par exemple vers un
// docker-socket-proxy). Il ne couvre que ce dont laboxpilot a besoin : réseaux,
// conteneurs, volumes, exec et copie de fichiers.
package docker

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strings"
	"time"
)

// Client parle à l'API Docker.
type Client struct {
	base string
	hc   *http.Client
	dial func(ctx context.Context) (net.Conn, error) // connexion brute (exec interactif) ; nil : non pris en charge
}

// New crée un client pour host : unix:///var/run/docker.sock ou tcp://hôte:2375.
func New(host string) (*Client, error) {
	u, err := url.Parse(host)
	if err != nil {
		return nil, fmt.Errorf("DOCKER_HOST invalide : %w", err)
	}
	switch u.Scheme {
	case "unix":
		sock := u.Path
		tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", sock)
		}}
		return &Client{base: "http://docker", hc: &http.Client{Transport: tr}, dial: func(ctx context.Context) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", sock)
		}}, nil
	case "tcp", "http":
		return &Client{base: "http://" + u.Host, hc: &http.Client{}, dial: func(ctx context.Context) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "tcp", u.Host)
		}}, nil
	}
	return nil, fmt.Errorf("DOCKER_HOST : schéma %q non pris en charge (unix ou tcp)", u.Scheme)
}

// NewWithTransport crée un client sur un transport donné (tests).
func NewWithTransport(rt http.RoundTripper) *Client {
	return &Client{base: "http://docker", hc: &http.Client{Transport: rt}}
}

// Error est une réponse d'erreur de l'API Docker.
type Error struct {
	Status  int
	Message string
}

func (e *Error) Error() string { return fmt.Sprintf("docker : %s (HTTP %d)", e.Message, e.Status) }

// IsNotFound indique une ressource absente (HTTP 404).
func IsNotFound(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Status == http.StatusNotFound
}

func (c *Client) do(ctx context.Context, method, p string, q url.Values, body io.Reader, ctype string) (*http.Response, error) {
	u := c.base + p
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, err
	}
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		var m struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(b, &m)
		if m.Message == "" {
			m.Message = strings.TrimSpace(string(b))
		}
		return nil, &Error{Status: resp.StatusCode, Message: m.Message}
	}
	return resp, nil
}

// call envoie in (JSON) et décode la réponse dans out. Les codes 204 et 304
// (déjà démarré, déjà arrêté) sont des succès sans corps.
func (c *Client) call(ctx context.Context, method, p string, q url.Values, in, out any) error {
	var body io.Reader
	ctype := ""
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body, ctype = bytes.NewReader(b), "application/json"
	}
	resp, err := c.do(ctx, method, p, q, body, ctype)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out != nil && resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusNotModified {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	return nil
}

// Ping vérifie que l'API répond.
func (c *Client) Ping(ctx context.Context) error {
	resp, err := c.do(ctx, http.MethodGet, "/_ping", nil, nil, "")
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

// IPAMPool est une plage d'adresses d'un réseau (sous-réseau et passerelle).
type IPAMPool struct {
	Subnet  string `json:"Subnet,omitempty"`
	Gateway string `json:"Gateway,omitempty"`
}

// NetworkSpec décrit un réseau bridge à créer. Internal : aucune sortie
// (pas de passerelle par défaut ni de NAT) ; Docker ne publie pas non plus de
// ports sur un tel réseau. IPAM vide : plage choisie par Docker.
type NetworkSpec struct {
	Name     string
	Labels   map[string]string
	Internal bool
	IPAM     []IPAMPool
}

// CreateNetwork crée un réseau bridge dédié.
func (c *Client) CreateNetwork(ctx context.Context, s NetworkSpec) error {
	body := map[string]any{"Name": s.Name, "Driver": "bridge", "CheckDuplicate": true, "Labels": s.Labels, "Internal": s.Internal}
	if len(s.IPAM) > 0 {
		body["IPAM"] = map[string]any{"Driver": "default", "Config": s.IPAM}
	}
	return c.call(ctx, http.MethodPost, "/networks/create", nil, body, nil)
}

// NetworkMember est un conteneur actif sur un réseau (adresse IPv4 sans masque).
type NetworkMember struct {
	Name string
	IPv4 string
}

// NetworkInfo est l'état d'un réseau : sa description et ses conteneurs
// actifs (Docker ne liste pas les conteneurs arrêtés qui y sont reliés).
type NetworkInfo struct {
	NetworkSpec
	Members []NetworkMember
}

// InspectNetwork décrit un réseau.
func (c *Client) InspectNetwork(ctx context.Context, name string) (NetworkInfo, error) {
	var out struct {
		Name     string            `json:"Name"`
		Internal bool              `json:"Internal"`
		Labels   map[string]string `json:"Labels"`
		IPAM     struct {
			Config []IPAMPool `json:"Config"`
		} `json:"IPAM"`
		Containers map[string]struct {
			Name        string `json:"Name"`
			IPv4Address string `json:"IPv4Address"`
		} `json:"Containers"`
	}
	if err := c.call(ctx, http.MethodGet, "/networks/"+url.PathEscape(name), nil, nil, &out); err != nil {
		return NetworkInfo{}, err
	}
	info := NetworkInfo{NetworkSpec: NetworkSpec{Name: out.Name, Labels: out.Labels, Internal: out.Internal, IPAM: out.IPAM.Config}}
	for _, m := range out.Containers {
		ip, _, _ := strings.Cut(m.IPv4Address, "/")
		info.Members = append(info.Members, NetworkMember{Name: m.Name, IPv4: ip})
	}
	sort.Slice(info.Members, func(a, b int) bool { return info.Members[a].Name < info.Members[b].Name })
	return info, nil
}

// RemoveNetwork supprime un réseau (absent : sans erreur).
func (c *Client) RemoveNetwork(ctx context.Context, name string) error {
	err := c.call(ctx, http.MethodDelete, "/networks/"+url.PathEscape(name), nil, nil, nil)
	if IsNotFound(err) {
		return nil
	}
	return err
}

// Network est un réseau Docker (nom, labels, sortie coupée ou non, premier
// sous-réseau IPv4).
type Network struct {
	Name     string
	Labels   map[string]string
	Internal bool
	Subnet   string
}

// ListNetworks renvoie les réseaux portant le label key=value.
func (c *Client) ListNetworks(ctx context.Context, key, value string) ([]Network, error) {
	f, _ := json.Marshal(map[string][]string{"label": {key + "=" + value}})
	var out []struct {
		Name     string            `json:"Name"`
		Labels   map[string]string `json:"Labels"`
		Internal bool              `json:"Internal"`
		IPAM     struct {
			Config []IPAMPool `json:"Config"`
		} `json:"IPAM"`
	}
	if err := c.call(ctx, http.MethodGet, "/networks", url.Values{"filters": {string(f)}}, nil, &out); err != nil {
		return nil, err
	}
	nets := make([]Network, 0, len(out))
	for _, n := range out {
		if n.Labels[key] == value { // contrôle du filtre côté client
			nw := Network{Name: n.Name, Labels: n.Labels, Internal: n.Internal}
			for _, p := range n.IPAM.Config {
				if strings.Contains(p.Subnet, ".") {
					nw.Subnet = p.Subnet
					break
				}
			}
			nets = append(nets, nw)
		}
	}
	return nets, nil
}

// Container est un conteneur listé (nom sans « / », labels, état).
type Container struct {
	Name   string
	Labels map[string]string
	State  string // running, exited, created...
}

// ListContainers renvoie les conteneurs (arrêtés compris) portant le label key=value.
func (c *Client) ListContainers(ctx context.Context, key, value string) ([]Container, error) {
	f, _ := json.Marshal(map[string][]string{"label": {key + "=" + value}})
	var out []struct {
		Names  []string          `json:"Names"`
		Labels map[string]string `json:"Labels"`
		State  string            `json:"State"`
	}
	if err := c.call(ctx, http.MethodGet, "/containers/json", url.Values{"all": {"1"}, "filters": {string(f)}}, nil, &out); err != nil {
		return nil, err
	}
	list := make([]Container, 0, len(out))
	for _, ct := range out {
		if ct.Labels[key] != value || len(ct.Names) == 0 { // contrôle du filtre côté client
			continue
		}
		list = append(list, Container{Name: strings.TrimPrefix(ct.Names[0], "/"), Labels: ct.Labels, State: ct.State})
	}
	return list, nil
}

// ConnectNetwork relie un conteneur (démarré ou non) à un réseau ; déjà relié : sans erreur.
func (c *Client) ConnectNetwork(ctx context.Context, network, container string) error {
	err := c.call(ctx, http.MethodPost, "/networks/"+url.PathEscape(network)+"/connect", nil,
		map[string]any{"Container": container}, nil)
	var de *Error
	if errors.As(err, &de) && de.Status == http.StatusForbidden && strings.Contains(de.Message, "already exists") {
		return nil
	}
	return err
}

// DisconnectNetwork détache un conteneur d'un réseau ; réseau ou conteneur absent : sans erreur.
func (c *Client) DisconnectNetwork(ctx context.Context, network, container string) error {
	err := c.call(ctx, http.MethodPost, "/networks/"+url.PathEscape(network)+"/disconnect", nil,
		map[string]any{"Container": container, "Force": true}, nil)
	if IsNotFound(err) {
		return nil
	}
	var de *Error
	if errors.As(err, &de) && strings.Contains(de.Message, "is not connected") {
		return nil
	}
	return err
}

// RemoveVolume supprime un volume (absent : sans erreur).
func (c *Client) RemoveVolume(ctx context.Context, name string) error {
	err := c.call(ctx, http.MethodDelete, "/volumes/"+url.PathEscape(name), nil, nil, nil)
	if IsNotFound(err) {
		return nil
	}
	return err
}

// ListVolumes renvoie les noms des volumes dont le nom commence par prefix.
func (c *Client) ListVolumes(ctx context.Context, prefix string) ([]string, error) {
	q := url.Values{}
	if prefix != "" {
		f, _ := json.Marshal(map[string][]string{"name": {prefix}})
		q.Set("filters", string(f))
	}
	var out struct {
		Volumes []struct {
			Name string `json:"Name"`
		} `json:"Volumes"`
	}
	if err := c.call(ctx, http.MethodGet, "/volumes", q, nil, &out); err != nil {
		return nil, err
	}
	names := make([]string, 0, len(out.Volumes))
	for _, v := range out.Volumes {
		if strings.HasPrefix(v.Name, prefix) { // le filtre de Docker cherche une sous-chaîne
			names = append(names, v.Name)
		}
	}
	return names, nil
}

// Spec décrit un conteneur d'instance.
type Spec struct {
	Image       string
	Hostname    string
	User        string
	Cmd         []string
	Env         []string
	Binds       []string // volume:/chemin
	Labels      map[string]string
	Network     string
	MemoryBytes int64
	NanoCPUs    int64
	PidsLimit   int64
	CapAdd      []string
	Sysctls     map[string]string // sysctls réseau du conteneur (ex. net.ipv4.ip_forward)
	Ports       []PortBinding     // ports publiés sur l'hôte
}

// PortBinding publie un port du conteneur sur l'hôte.
type PortBinding struct {
	IP        string
	Host      int
	Container int
	Proto     string // tcp ou udp
}

// Durcissement appliqué à tout conteneur d'instance (repris tel quel par le
// docker-compose équivalent affiché dans l'interface).
var (
	CapDrop     = []string{"ALL"}
	SecurityOpt = []string{"no-new-privileges:true"}
)

const (
	RestartPolicy = "unless-stopped"
	LogDriver     = "json-file"
	LogMaxSize    = "10m"
	LogMaxFile    = "3"
	WorkingDir    = "/work"
)

// CreateContainer crée (sans démarrer) un conteneur durci : toutes les
// capacités retirées sauf CapAdd, no-new-privileges, init, limites de
// ressources, journaux bornés, redémarrage avec l'hôte.
func (c *Client) CreateContainer(ctx context.Context, name string, s Spec) (string, error) {
	host := map[string]any{
		"Binds":         s.Binds,
		"Memory":        s.MemoryBytes,
		"MemorySwap":    MemorySwap(s.MemoryBytes),
		"NanoCpus":      s.NanoCPUs,
		"PidsLimit":     s.PidsLimit,
		"CapDrop":       CapDrop,
		"CapAdd":        s.CapAdd,
		"SecurityOpt":   SecurityOpt,
		"NetworkMode":   s.Network,
		"Init":          true,
		"RestartPolicy": map[string]any{"Name": RestartPolicy},
		"LogConfig":     map[string]any{"Type": LogDriver, "Config": map[string]string{"max-size": LogMaxSize, "max-file": LogMaxFile}},
	}
	if len(s.Sysctls) > 0 {
		host["Sysctls"] = s.Sysctls
	}
	var exposed map[string]struct{}
	if len(s.Ports) > 0 {
		exposed = map[string]struct{}{}
		bindings := map[string][]map[string]string{}
		for _, p := range s.Ports {
			k := fmt.Sprintf("%d/%s", p.Container, p.Proto)
			exposed[k] = struct{}{}
			bindings[k] = append(bindings[k], map[string]string{"HostIp": p.IP, "HostPort": fmt.Sprint(p.Host)})
		}
		host["PortBindings"] = bindings
	}
	body := map[string]any{
		"Image": s.Image, "Hostname": s.Hostname, "User": s.User, "WorkingDir": WorkingDir,
		"Cmd": s.Cmd, "Env": s.Env, "Labels": s.Labels, "HostConfig": host,
	}
	if exposed != nil {
		body["ExposedPorts"] = exposed
	}
	var out struct {
		ID string `json:"Id"`
	}
	err := c.call(ctx, http.MethodPost, "/containers/create", url.Values{"name": {name}}, body, &out)
	return out.ID, err
}

// MemorySwap donne la limite mémoire + swap d'un conteneur : le double de sa
// mémoire, comme docker run --memory sans --memory-swap. Posée explicitement
// pour que UpdateResources puisse la suivre (Docker refuse une mémoire
// supérieure à la limite mémoire + swap en place).
func MemorySwap(memory int64) int64 { return 2 * memory }

// UpdateResources change à chaud les limites d'un conteneur (docker update) :
// mémoire (et mémoire + swap), vCPU, processus. Ni recréation ni redémarrage.
func (c *Client) UpdateResources(ctx context.Context, name string, memory, nanoCPUs, pids int64) error {
	body := map[string]any{"Memory": memory, "MemorySwap": MemorySwap(memory), "NanoCpus": nanoCPUs, "PidsLimit": pids}
	return c.call(ctx, http.MethodPost, "/containers/"+url.PathEscape(name)+"/update", nil, body, nil)
}

// StartContainer démarre un conteneur (déjà démarré : sans erreur).
func (c *Client) StartContainer(ctx context.Context, name string) error {
	return c.call(ctx, http.MethodPost, "/containers/"+url.PathEscape(name)+"/start", nil, nil, nil)
}

// StopContainer arrête un conteneur (déjà arrêté : sans erreur).
func (c *Client) StopContainer(ctx context.Context, name string) error {
	return c.call(ctx, http.MethodPost, "/containers/"+url.PathEscape(name)+"/stop", url.Values{"t": {"10"}}, nil, nil)
}

// RemoveContainer supprime un conteneur sans toucher à ses volumes nommés
// (absent : sans erreur).
func (c *Client) RemoveContainer(ctx context.Context, name string, force bool) error {
	q := url.Values{"v": {"0"}}
	if force {
		q.Set("force", "1")
	}
	err := c.call(ctx, http.MethodDelete, "/containers/"+url.PathEscape(name), q, nil, nil)
	if IsNotFound(err) {
		return nil
	}
	return err
}

// Info est l'état d'un conteneur.
type Info struct {
	Running bool
	Status  string
	User    string            // utilisateur du processus principal
	Labels  map[string]string // labels du conteneur, ceux de son image compris
}

// Inspect renvoie l'état d'un conteneur ; IsNotFound si absent.
func (c *Client) Inspect(ctx context.Context, name string) (Info, error) {
	var out struct {
		State struct {
			Running bool   `json:"Running"`
			Status  string `json:"Status"`
		} `json:"State"`
		Config struct {
			User   string            `json:"User"`
			Labels map[string]string `json:"Labels"`
		} `json:"Config"`
	}
	if err := c.call(ctx, http.MethodGet, "/containers/"+url.PathEscape(name)+"/json", nil, nil, &out); err != nil {
		return Info{}, err
	}
	return Info{Running: out.State.Running, Status: out.State.Status, User: out.Config.User, Labels: out.Config.Labels}, nil
}

// ExecOpts décrit une commande à lancer dans un conteneur (sans TTY).
type ExecOpts struct {
	Cmd       []string
	User      string
	WorkDir   string
	Env       []string
	MaxOutput int // octets conservés par flux (le reste est lu et jeté)
}

// ExecResult est le résultat d'une commande.
type ExecResult struct {
	Stdout    string
	Stderr    string
	ExitCode  int
	Truncated bool
}

// Exec lance une commande dans le conteneur et attend sa fin.
func (c *Client) Exec(ctx context.Context, name string, o ExecOpts) (*ExecResult, error) {
	var created struct {
		ID string `json:"Id"`
	}
	err := c.call(ctx, http.MethodPost, "/containers/"+url.PathEscape(name)+"/exec", nil, map[string]any{
		"AttachStdout": true, "AttachStderr": true, "Tty": false,
		"Cmd": o.Cmd, "User": o.User, "WorkingDir": o.WorkDir, "Env": o.Env,
	}, &created)
	if err != nil {
		return nil, err
	}
	b, _ := json.Marshal(map[string]any{"Detach": false, "Tty": false})
	resp, err := c.do(ctx, http.MethodPost, "/exec/"+created.ID+"/start", nil, bytes.NewReader(b), "application/json")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	limit := o.MaxOutput
	if limit <= 0 {
		limit = 256 << 10
	}
	stdout, stderr, truncated, err := demux(resp.Body, limit)
	if err != nil {
		return nil, err
	}
	res := &ExecResult{Stdout: string(stdout), Stderr: string(stderr), Truncated: truncated}
	for i := 0; i < 40; i++ {
		var st struct {
			Running  bool `json:"Running"`
			ExitCode int  `json:"ExitCode"`
		}
		if err := c.call(ctx, http.MethodGet, "/exec/"+created.ID+"/json", nil, nil, &st); err != nil {
			return nil, err
		}
		if !st.Running {
			res.ExitCode = st.ExitCode
			return res, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	return nil, errors.New("docker : la commande ne se termine pas")
}

// demux lit le flux multiplexé de Docker (en-têtes de 8 octets) et garde au
// plus limit octets par flux ; le surplus est lu et jeté pour ne pas bloquer
// le processus.
func demux(r io.Reader, limit int) (stdout, stderr []byte, truncated bool, err error) {
	var hdr [8]byte
	for {
		if _, err = io.ReadFull(r, hdr[:]); err != nil {
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				err = nil
			}
			return
		}
		n := int64(binary.BigEndian.Uint32(hdr[4:]))
		var dst *[]byte
		switch hdr[0] {
		case 1:
			dst = &stdout
		case 2:
			dst = &stderr
		}
		if dst == nil {
			if _, err = io.CopyN(io.Discard, r, n); err != nil {
				return
			}
			continue
		}
		take := int64(limit - len(*dst))
		if take < 0 {
			take = 0
		}
		if take > n {
			take = n
		}
		if take > 0 {
			buf := make([]byte, take)
			if _, err = io.ReadFull(r, buf); err != nil {
				return
			}
			*dst = append(*dst, buf...)
		}
		if n > take {
			truncated = true
			if _, err = io.CopyN(io.Discard, r, n-take); err != nil {
				return
			}
		}
	}
}

// PutFile écrit un fichier (propriétaire uid:gid) dans le conteneur ; le
// dossier parent doit exister.
func (c *Client) PutFile(ctx context.Context, name, file string, data []byte, mode int64, uid, gid int) error {
	dir, base := path.Split(file)
	if base == "" {
		return errors.New("nom de fichier vide")
	}
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err := tw.WriteHeader(&tar.Header{Name: base, Mode: mode, Size: int64(len(data)), Uid: uid, Gid: gid, ModTime: time.Now()}); err != nil {
		return err
	}
	if _, err := tw.Write(data); err != nil {
		return err
	}
	if err := tw.Close(); err != nil {
		return err
	}
	resp, err := c.do(ctx, http.MethodPut, "/containers/"+url.PathEscape(name)+"/archive",
		url.Values{"path": {path.Clean(dir)}, "noOverwriteDirNonDir": {"1"}}, &buf, "application/x-tar")
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

// ErrNotRegular : le chemin n'est pas un fichier ordinaire.
var ErrNotRegular = errors.New("ce n'est pas un fichier ordinaire")

// ErrTooLarge : le fichier dépasse la taille permise.
var ErrTooLarge = errors.New("fichier trop volumineux")

// GetFile lit un fichier ordinaire du conteneur (au plus max octets).
func (c *Client) GetFile(ctx context.Context, name, file string, max int64) ([]byte, error) {
	resp, err := c.do(ctx, http.MethodGet, "/containers/"+url.PathEscape(name)+"/archive",
		url.Values{"path": {file}}, nil, "")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	tr := tar.NewReader(resp.Body)
	h, err := tr.Next()
	if err != nil {
		return nil, err
	}
	if h.Typeflag != tar.TypeReg {
		return nil, ErrNotRegular
	}
	if h.Size > max {
		return nil, ErrTooLarge
	}
	return io.ReadAll(io.LimitReader(tr, max+1))
}

// Change est une modification du système de fichiers d'un conteneur par
// rapport à son image (docker diff) : Kind 0 modifié, 1 ajouté, 2 supprimé.
type Change struct {
	Path string `json:"Path"`
	Kind int    `json:"Kind"`
}

// Changes liste les modifications du système de fichiers d'un conteneur par
// rapport à son image (GET /containers/{name}/changes, comme docker diff).
func (c *Client) Changes(ctx context.Context, name string) ([]Change, error) {
	var out []Change
	err := c.call(ctx, http.MethodGet, "/containers/"+url.PathEscape(name)+"/changes", nil, nil, &out)
	return out, err
}

// Stats est l'usage instantané d'un conteneur.
type Stats struct {
	MemBytes  int64   // mémoire utilisée, hors cache de pages inactif
	MemLimit  int64   // limite vue par le noyau
	CPUs      float64 // processeurs consommés (1.5 = un cœur et demi)
	OnlineCPU int
}

// Stats lit l'usage d'un conteneur (GET /containers/{name}/stats?stream=false :
// Docker prend deux mesures à une seconde d'intervalle environ).
func (c *Client) Stats(ctx context.Context, name string) (Stats, error) {
	type cpu struct {
		Usage struct {
			Total uint64 `json:"total_usage"`
		} `json:"cpu_usage"`
		System uint64 `json:"system_cpu_usage"`
		Online int    `json:"online_cpus"`
	}
	var out struct {
		CPU    cpu `json:"cpu_stats"`
		PreCPU cpu `json:"precpu_stats"`
		Mem    struct {
			Usage int64            `json:"usage"`
			Limit int64            `json:"limit"`
			Stats map[string]int64 `json:"stats"`
		} `json:"memory_stats"`
	}
	if err := c.call(ctx, http.MethodGet, "/containers/"+url.PathEscape(name)+"/stats", url.Values{"stream": {"false"}}, nil, &out); err != nil {
		return Stats{}, err
	}
	return statsFrom(out.CPU.Usage.Total, out.PreCPU.Usage.Total, out.CPU.System, out.PreCPU.System, out.CPU.Online,
		out.Mem.Usage, out.Mem.Limit, out.Mem.Stats), nil
}

// statsFrom applique le calcul de « docker stats » : part du temps système
// consommée par le conteneur, rapportée au nombre de processeurs ; mémoire
// sans le cache inactif (inactive_file en cgroup v2, total_inactive_file en v1).
func statsFrom(cpuTotal, preTotal, sys, preSys uint64, online int, mem, limit int64, ms map[string]int64) Stats {
	s := Stats{MemLimit: limit, OnlineCPU: online}
	if sys > preSys && cpuTotal >= preTotal && online > 0 {
		s.CPUs = float64(cpuTotal-preTotal) / float64(sys-preSys) * float64(online)
	}
	cache := ms["inactive_file"]
	if v, ok := ms["total_inactive_file"]; ok {
		cache = v
	}
	if cache < mem {
		mem -= cache
	}
	s.MemBytes = mem
	return s
}

// HostInfo décrit les ressources de l'hôte Docker.
type HostInfo struct {
	CPUs     int
	MemBytes int64
	// Moteur Docker (fenêtre « À propos ») : version, système et noyau de l'hôte.
	ServerVersion   string
	OperatingSystem string
	KernelVersion   string
	Architecture    string
	StorageDriver   string
}

// Info lit les ressources de l'hôte (GET /info ; INFO=1 sur docker-socket-proxy).
func (c *Client) Info(ctx context.Context) (HostInfo, error) {
	var out struct {
		NCPU            int    `json:"NCPU"`
		MemTotal        int64  `json:"MemTotal"`
		ServerVersion   string `json:"ServerVersion"`
		OperatingSystem string `json:"OperatingSystem"`
		KernelVersion   string `json:"KernelVersion"`
		Architecture    string `json:"Architecture"`
		Driver          string `json:"Driver"`
	}
	if err := c.call(ctx, http.MethodGet, "/info", nil, nil, &out); err != nil {
		return HostInfo{}, err
	}
	return HostInfo{CPUs: out.NCPU, MemBytes: out.MemTotal, ServerVersion: out.ServerVersion,
		OperatingSystem: out.OperatingSystem, KernelVersion: out.KernelVersion,
		Architecture: out.Architecture, StorageDriver: out.Driver}, nil
}

// --- Images (snapshots d'instance) -----------------------------------------------------------

// Commit fige le système de fichiers d'un conteneur (couche inscriptible) en une
// image repo:tag portant labels, comme « docker commit ». Le conteneur est mis
// en pause le temps de la copie. Les volumes (/work) ne sont pas inclus.
// Docker complète la configuration envoyée (Labels) avec celle du conteneur
// (Cmd, Entrypoint, Env, User...), qui est donc conservée dans l'image.
//
// Repli : avec le magasin d'images containerd (Docker 29), le commit échoue
// (« content digest ... not found ») quand le contenu de l'image d'origine du
// conteneur a été purgé, par exemple après une reconstruction de l'image de
// base au déploiement. Le système de fichiers est alors exporté et réimporté
// en une image à une seule couche (docker export | docker import), avec la
// configuration du conteneur. Un refus du proxy (403) n'est pas rattrapé.
func (c *Client) Commit(ctx context.Context, container, repo, tag string, labels map[string]string) (string, error) {
	q := url.Values{"container": {container}, "repo": {repo}, "tag": {tag}, "pause": {"1"}}
	var out struct {
		ID string `json:"Id"`
	}
	err := c.call(ctx, http.MethodPost, "/commit", q, map[string]any{"Labels": labels}, &out)
	var de *Error
	if err == nil || !errors.As(err, &de) || de.Status == http.StatusForbidden || de.Status == http.StatusNotFound && IsNoSuchContainer(err) {
		return out.ID, err
	}
	id, ierr := c.exportImport(ctx, container, repo, tag, labels)
	if ierr != nil {
		return "", fmt.Errorf("%w ; repli export/import : %w", err, ierr)
	}
	return id, nil
}

// IsNoSuchContainer : conteneur absent (et non contenu d'image manquant).
func IsNoSuchContainer(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Status == http.StatusNotFound && strings.Contains(strings.ToLower(e.Message), "no such container")
}

// exportImport fige le conteneur comme Commit, sans dépendre de l'image
// d'origine : export du système de fichiers (conteneur en pause s'il tourne)
// envoyé en flux, sans copie intermédiaire, à l'import d'une nouvelle image.
// Point d'entrée, commande, utilisateur, dossier et environnement du
// conteneur sont reposés sur l'image, ainsi que ses labels et ceux du snapshot.
func (c *Client) exportImport(ctx context.Context, container, repo, tag string, labels map[string]string) (string, error) {
	var ins struct {
		State struct {
			Running bool `json:"Running"`
			Paused  bool `json:"Paused"`
		} `json:"State"`
		Config struct {
			User       string            `json:"User"`
			Env        []string          `json:"Env"`
			Cmd        []string          `json:"Cmd"`
			Entrypoint []string          `json:"Entrypoint"`
			WorkingDir string            `json:"WorkingDir"`
			Labels     map[string]string `json:"Labels"`
		} `json:"Config"`
	}
	cp := "/containers/" + url.PathEscape(container)
	if err := c.call(ctx, http.MethodGet, cp+"/json", nil, nil, &ins); err != nil {
		return "", err
	}
	all := map[string]string{}
	for k, v := range ins.Config.Labels {
		all[k] = v
	}
	for k, v := range labels {
		all[k] = v
	}
	q := url.Values{"fromSrc": {"-"}, "repo": {repo}, "tag": {tag}, "changes": importChanges(ins.Config.User, ins.Config.WorkingDir, ins.Config.Env, ins.Config.Entrypoint, ins.Config.Cmd, all)}

	if ins.State.Running && !ins.State.Paused {
		if err := c.call(ctx, http.MethodPost, cp+"/pause", nil, nil, nil); err == nil {
			defer func() { _ = c.call(context.WithoutCancel(ctx), http.MethodPost, cp+"/unpause", nil, nil, nil) }()
		}
	}
	exp, err := c.do(ctx, http.MethodGet, cp+"/export", nil, nil, "")
	if err != nil {
		return "", err
	}
	defer exp.Body.Close()
	resp, err := c.do(ctx, http.MethodPost, "/images/create", q, exp.Body, "application/x-tar")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	// Réponse : flux JSON de progression ; une erreur peut arriver dans le flux avec un statut 200.
	dec := json.NewDecoder(resp.Body)
	for {
		var m struct {
			Status string `json:"status"`
			Error  string `json:"error"`
		}
		if err := dec.Decode(&m); err == io.EOF {
			break
		} else if err != nil {
			return "", err
		}
		if m.Error != "" {
			return "", &Error{Status: http.StatusInternalServerError, Message: m.Error}
		}
	}
	var img struct {
		ID string `json:"Id"`
	}
	if err := c.call(ctx, http.MethodGet, "/images/"+imagePath(repo+":"+tag)+"/json", nil, nil, &img); err != nil {
		return "", err
	}
	return img.ID, nil
}

// importChanges traduit la configuration d'un conteneur en instructions
// Dockerfile pour l'import (paramètre changes de POST /images/create).
func importChanges(user, workdir string, env, entrypoint, cmd []string, labels map[string]string) []string {
	var ch []string
	if user != "" {
		ch = append(ch, "USER "+user)
	}
	if workdir != "" {
		ch = append(ch, "WORKDIR "+workdir)
	}
	for _, e := range env {
		if k, v, ok := strings.Cut(e, "="); ok && k != "" {
			ch = append(ch, "ENV "+k+"="+dfQuote(v))
		}
	}
	if len(entrypoint) > 0 {
		b, _ := json.Marshal(entrypoint)
		ch = append(ch, "ENTRYPOINT "+string(b))
	}
	if len(cmd) > 0 {
		b, _ := json.Marshal(cmd)
		ch = append(ch, "CMD "+string(b))
	}
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		ch = append(ch, "LABEL "+dfQuote(k)+"="+dfQuote(labels[k]))
	}
	return ch
}

// dfQuote met une valeur entre guillemets doubles pour une instruction Dockerfile.
func dfQuote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(s) + `"`
}

// Image est une image locale.
type Image struct {
	ID       string            `json:"Id"`
	RepoTags []string          `json:"RepoTags"`
	Created  int64             `json:"Created"` // secondes Unix
	Size     int64             `json:"Size"`    // image complète, couches parentes comprises
	Labels   map[string]string `json:"Labels"`
}

// ListImages renvoie les images portant tous les labels donnés (clé=valeur).
func (c *Client) ListImages(ctx context.Context, labels ...string) ([]Image, error) {
	f, _ := json.Marshal(map[string][]string{"label": labels})
	var out []Image
	if err := c.call(ctx, http.MethodGet, "/images/json", url.Values{"filters": {string(f)}}, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// LayerSize renvoie la taille de la dernière couche de l'image (ce que la
// dernière étape, ici le commit, a ajouté).
func (c *Client) LayerSize(ctx context.Context, ref string) (int64, error) {
	var out []struct {
		Size int64 `json:"Size"`
	}
	if err := c.call(ctx, http.MethodGet, "/images/"+imagePath(ref)+"/history", nil, nil, &out); err != nil {
		return 0, err
	}
	if len(out) == 0 {
		return 0, nil
	}
	return out[0].Size, nil
}

// RemoveImage supprime le tag ref, et l'image si plus rien ne la référence
// (absente : sans erreur). Docker refuse (HTTP 409) si un conteneur l'utilise.
func (c *Client) RemoveImage(ctx context.Context, ref string) error {
	err := c.call(ctx, http.MethodDelete, "/images/"+imagePath(ref), nil, nil, nil)
	if IsNotFound(err) {
		return nil
	}
	return err
}

// imagePath échappe une référence d'image pour l'URL en gardant les « / » du
// dépôt (Docker les attend tels quels, comme le client docker).
func imagePath(ref string) string { return strings.ReplaceAll(url.PathEscape(ref), "%2F", "/") }

// RunHostNet lance un conteneur jetable dans l'espace réseau de l'hôte
// (NetworkMode host), sans capacités, utilisateur nobody, système de fichiers
// en lecture seule, attend sa fin et renvoie sa sortie (bornée à 1 Mio). Il
// sert à lire /proc/net de l'hôte, que laBoxPilot ne voit pas depuis son
// propre conteneur. Le conteneur est supprimé dans tous les cas.
func (c *Client) RunHostNet(ctx context.Context, name, image string, cmd []string) (string, error) {
	_ = c.RemoveContainer(ctx, name, true) // reste d'un appel interrompu
	body := map[string]any{
		"Image": image, "User": "65534:65534", "Cmd": cmd, "Tty": true,
		"Labels": map[string]string{"laboxpilot.managed": "true", "laboxpilot.role": "host-probe"},
		"HostConfig": map[string]any{
			"NetworkMode":    "host",
			"CapDrop":        CapDrop,
			"SecurityOpt":    SecurityOpt,
			"ReadonlyRootfs": true,
			"Memory":         64 << 20,
			"PidsLimit":      16,
		},
	}
	if err := c.call(ctx, http.MethodPost, "/containers/create", url.Values{"name": {name}}, body, nil); err != nil {
		return "", err
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		_ = c.RemoveContainer(ctx, name, true)
	}()
	if err := c.StartContainer(ctx, name); err != nil {
		return "", err
	}
	var st struct {
		StatusCode int `json:"StatusCode"`
	}
	if err := c.call(ctx, http.MethodPost, "/containers/"+url.PathEscape(name)+"/wait", nil, nil, &st); err != nil {
		return "", err
	}
	resp, err := c.do(ctx, http.MethodGet, "/containers/"+url.PathEscape(name)+"/logs", url.Values{"stdout": {"1"}, "stderr": {"1"}}, nil, "")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	out := strings.ReplaceAll(string(b), "\r\n", "\n")
	if st.StatusCode != 0 {
		return out, fmt.Errorf("sonde réseau de l'hôte : code de sortie %d", st.StatusCode)
	}
	return out, nil
}
