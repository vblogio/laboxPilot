package instances

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/bits"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Adresses d'exposition : en plus de 127.0.0.1 (hôte seulement) et 0.0.0.0
// (toutes les interfaces), un administrateur nomme des adresses IP de l'hôte
// (« LAN » 192.168.1.10) proposées pour publier un port sur une seule
// interface. Liste conservée dans DATA_DIR/host-addresses.json.

// HostAddr est une adresse IP de l'hôte nommée par un administrateur.
type HostAddr struct {
	Name string `json:"name"`
	IP   string `json:"ip"`
}

// DetectedAddr est une adresse IP vue sur une interface de l'hôte.
type DetectedAddr struct {
	IP     string `json:"ip"`
	Iface  string `json:"iface"`
	Bridge bool   `json:"bridge"` // pont Docker (docker0, br-…)
}

// HostScan est le résultat de la dernière détection des adresses de l'hôte,
// lancée au démarrage de laBoxPilot puis à la demande.
type HostScan struct {
	Detected []DetectedAddr `json:"detected"`
	At       time.Time      `json:"at,omitzero"`
	Error    string         `json:"error,omitempty"`
}

// LastHostScan renvoie la dernière détection (vide si aucune n'a encore abouti).
func (m *Manager) LastHostScan() HostScan {
	m.scanMu.Lock()
	defer m.scanMu.Unlock()
	sc := m.scan
	if sc.Detected == nil {
		sc.Detected = []DetectedAddr{}
	}
	return sc
}

// MaxHostAddrs borne la liste des adresses nommées.
const MaxHostAddrs = 32

const hostAddrFile = "host-addresses.json"

// hostProbe lit /proc/net de l'hôte depuis un conteneur jetable en réseau host.
type hostProbe interface {
	RunHostNet(ctx context.Context, name, image string, cmd []string) (string, error)
}

func (m *Manager) hostAddrPath() string { return filepath.Join(filepath.Dir(m.file), hostAddrFile) }

// HostAddrs renvoie les adresses nommées.
func (m *Manager) HostAddrs() ([]HostAddr, error) {
	b, err := os.ReadFile(m.hostAddrPath())
	if errors.Is(err, os.ErrNotExist) {
		return []HostAddr{}, nil
	}
	if err != nil {
		return nil, err
	}
	var out []HostAddr
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("%s : %w", hostAddrFile, err)
	}
	return out, nil
}

// SetHostAddrs valide et enregistre la liste des adresses nommées.
func (m *Manager) SetHostAddrs(in []HostAddr) ([]HostAddr, error) {
	if len(in) > MaxHostAddrs {
		return nil, invalid("%d adresses au plus", MaxHostAddrs)
	}
	out := make([]HostAddr, 0, len(in))
	names, ips := map[string]bool{}, map[string]bool{}
	for _, a := range in {
		a.Name = strings.TrimSpace(a.Name)
		ip := net.ParseIP(strings.TrimSpace(a.IP))
		switch {
		case a.Name == "" || len([]rune(a.Name)) > 32:
			return nil, invalid("nom d'adresse %q (1 à 32 caractères)", a.Name)
		case ip == nil:
			return nil, invalid("adresse IP %q", a.IP)
		case ip.IsUnspecified() || ip.Equal(net.IPv4(127, 0, 0, 1)):
			return nil, invalid("%s est déjà proposée d'office", ip)
		case names[strings.ToLower(a.Name)]:
			return nil, invalid("nom %q en double", a.Name)
		case ips[ip.String()]:
			return nil, invalid("adresse %s en double", ip)
		}
		a.IP = ip.String()
		names[strings.ToLower(a.Name)], ips[a.IP] = true, true
		out = append(out, a)
	}
	b, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return nil, err
	}
	tmp := m.hostAddrPath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return nil, err
	}
	return out, os.Rename(tmp, m.hostAddrPath())
}

// DetectHostAddrs liste les adresses IP des interfaces de l'hôte. laBoxPilot
// tourne dans un conteneur et ne voit que ses propres interfaces : la liste est
// lue dans /proc/net par un conteneur jetable lancé en réseau host (image
// d'instance, sans capacités, nobody, lecture seule).
func (m *Manager) DetectHostAddrs(ctx context.Context) ([]DetectedAddr, error) {
	p, ok := m.eng.(hostProbe)
	if !ok {
		return nil, invalid("détection non disponible avec ce moteur")
	}
	img := m.images["debian"]
	if img == "" {
		for _, d := range m.Distros() {
			img = m.images[d]
			break
		}
	}
	if img == "" {
		return nil, invalid("aucune image d'instance pour lancer la sonde")
	}
	out, err := p.RunHostNet(ctx, "laboxpilot-host-probe", img,
		[]string{"sh", "-c", "cat /proc/net/fib_trie; echo @@ROUTE; cat /proc/net/route; echo @@INET6; cat /proc/net/if_inet6 2>/dev/null; true"})
	m.scanMu.Lock()
	defer m.scanMu.Unlock()
	if err != nil {
		m.scan.Error = err.Error() // la liste précédente reste valable
		return nil, err
	}
	list := parseHostAddrs(out)
	m.scan = HostScan{Detected: list, At: m.now().UTC()}
	return list, nil
}

// parseHostAddrs lit la sortie de la sonde : adresses locales IPv4 de
// fib_trie (interface déduite de la table de routage), adresses IPv6 globales
// de if_inet6. Boucle locale et interfaces veth (côté hôte des conteneurs)
// écartées ; ponts Docker gardés mais signalés, en fin de liste.
func parseHostAddrs(out string) []DetectedAddr {
	fib, rest, _ := strings.Cut(out, "@@ROUTE")
	route, inet6, _ := strings.Cut(rest, "@@INET6")

	type rt struct {
		iface      string
		dest, mask uint32
	}
	var routes []rt
	for _, l := range strings.Split(route, "\n") {
		f := strings.Fields(l)
		if len(f) < 8 || f[0] == "Iface" {
			continue
		}
		// Valeurs __be32 affichées en entier natif (%08X) : relues telles quelles et
		// comparées à l'adresse lue dans le même ordre (hôte little-endian).
		d, err1 := strconv.ParseUint(f[1], 16, 32)
		mk, err2 := strconv.ParseUint(f[7], 16, 32)
		if err1 != nil || err2 != nil {
			continue
		}
		routes = append(routes, rt{f[0], uint32(d), uint32(mk)})
	}
	ifaceOf := func(ip net.IP) string {
		v4 := ip.To4()
		if v4 == nil {
			return ""
		}
		x := binary.LittleEndian.Uint32(v4)
		best, longest := "", -1
		for _, r := range routes {
			if x&r.mask == r.dest&r.mask {
				if n := bits.OnesCount32(r.mask); n > longest {
					best, longest = r.iface, n
				}
			}
		}
		return best
	}

	seen := map[string]bool{}
	var list []DetectedAddr
	add := func(ip net.IP, iface string) {
		if ip == nil || ip.IsLoopback() || iface == "lo" || strings.HasPrefix(iface, "veth") || seen[ip.String()] {
			return
		}
		seen[ip.String()] = true
		list = append(list, DetectedAddr{IP: ip.String(), Iface: iface,
			Bridge: strings.HasPrefix(iface, "docker") || strings.HasPrefix(iface, "br-")})
	}

	lines := strings.Split(fib, "\n")
	for k := 1; k < len(lines); k++ {
		if !strings.Contains(lines[k], "/32 host LOCAL") {
			continue
		}
		f := strings.Fields(lines[k-1])
		if len(f) == 2 && f[0] == "|--" {
			ip := net.ParseIP(f[1])
			add(ip, ifaceOf(ip))
		}
	}
	for _, l := range strings.Split(inet6, "\n") {
		f := strings.Fields(l)
		if len(f) < 6 || len(f[0]) != 32 || f[3] != "00" { // portée globale seulement
			continue
		}
		b, err := hex.DecodeString(f[0])
		if err != nil {
			continue
		}
		add(net.IP(b), f[5])
	}
	sort.SliceStable(list, func(i, j int) bool { return !list[i].Bridge && list[j].Bridge })
	return list
}
