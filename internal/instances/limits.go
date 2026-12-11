package instances

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/vLab-BZH/laboxpilot/internal/docker"
)

// Bornes réglables des ressources d'une instance. Les maximums par défaut
// viennent de l'hôte Docker (GET /info, laBoxPilot tourne en conteneur) :
// mémoire physique moins HostReservePct % laissés à l'hôte et à laBoxPilot,
// et tous les vCPU. Un administrateur peut les abaisser ou les relever,
// jamais au-delà du physique. Réglage dans DATA_DIR/resource-limits.json.
// Précédence : réglage de l'interface > .env (INSTANCE_MAX_MEMORY_MB,
// INSTANCE_MAX_CPUS) > automatique.

// HostReservePct : part de la mémoire de l'hôte gardée hors des instances
// dans le maximum par défaut.
const HostReservePct = 10

const limitsFile = "resource-limits.json"

// ResourceLimits décrit les bornes en vigueur et d'où elles viennent.
type ResourceLimits struct {
	MinMemoryMB int     `json:"minMemoryMB"`
	MaxMemoryMB int     `json:"maxMemoryMB"`
	MinCPUs     float64 `json:"minCPUs"`
	MaxCPUs     float64 `json:"maxCPUs"`
	MinPids     int64   `json:"minPids"`
	MaxPids     int64   `json:"maxPids"`
	// Réglage de l'administrateur (0 : automatique).
	SetMemoryMB int     `json:"setMaxMemoryMB"`
	SetCPUs     float64 `json:"setMaxCPUs"`
	// Hôte Docker (0 : inconnu) et maximums automatiques qui en découlent.
	HostMemoryMB int     `json:"hostMemoryMB"`
	HostCPUs     int     `json:"hostCPUs"`
	AutoMemoryMB int     `json:"autoMaxMemoryMB"`
	AutoCPUs     float64 `json:"autoMaxCPUs"`
	// Valeurs du .env (0 : non renseignées) et maximums appliqués sans réglage
	// de l'interface (.env, sinon automatique).
	EnvMemoryMB     int     `json:"envMaxMemoryMB"`
	EnvCPUs         float64 `json:"envMaxCPUs"`
	DefaultMemoryMB int     `json:"defaultMaxMemoryMB"`
	DefaultCPUs     float64 `json:"defaultMaxCPUs"`
}

type limitsConf struct {
	MaxMemoryMB int     `json:"maxMemoryMB,omitempty"`
	MaxCPUs     float64 `json:"maxCPUs,omitempty"`
}

// hostInfoer : ressources de l'hôte (docker.Client).
type hostInfoer interface {
	Info(ctx context.Context) (docker.HostInfo, error)
}

// resourceUpdater : changement à chaud des limites d'un conteneur (docker.Client).
type resourceUpdater interface {
	UpdateResources(ctx context.Context, name string, memory, nanoCPUs, pids int64) error
}

// hostInfo lit (une fois) les ressources de l'hôte Docker.
func (m *Manager) hostInfo(ctx context.Context) (docker.HostInfo, bool) {
	m.limMu.Lock()
	defer m.limMu.Unlock()
	if m.host != nil {
		return *m.host, true
	}
	hi, ok := m.eng.(hostInfoer)
	if !ok {
		return docker.HostInfo{}, false
	}
	info, err := hi.Info(ctx)
	if err != nil || info.MemBytes <= 0 || info.CPUs <= 0 {
		return docker.HostInfo{}, false
	}
	m.host = &info
	return info, true
}

// SetDefaultLimits fixe les maximums lus dans le .env (0 : automatique). Ils
// remplacent le calcul automatique, plafonnés au physique de l'hôte, et cèdent
// devant un réglage fait dans l'interface.
func (m *Manager) SetDefaultLimits(maxMemoryMB int, maxCPUs float64) error {
	switch {
	case maxMemoryMB < 0 || (maxMemoryMB > 0 && maxMemoryMB < MinMemoryMB):
		return fmt.Errorf("INSTANCE_MAX_MEMORY_MB : au moins %d Mo (vide ou 0 : automatique)", MinMemoryMB)
	case math.IsNaN(maxCPUs) || maxCPUs < 0 || (maxCPUs > 0 && maxCPUs < MinCPUs):
		return fmt.Errorf("INSTANCE_MAX_CPUS : au moins %g (vide ou 0 : automatique)", float64(MinCPUs))
	}
	m.limMu.Lock()
	m.envMem, m.envCPUs = maxMemoryMB, maxCPUs
	m.limMu.Unlock()
	return nil
}

func (m *Manager) limitsPath() string { return filepath.Join(filepath.Dir(m.file), limitsFile) }

func (m *Manager) readLimitsConf() (limitsConf, error) {
	var c limitsConf
	b, err := os.ReadFile(m.limitsPath())
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, fmt.Errorf("%s : %w", limitsFile, err)
	}
	return c, nil
}

// Limits renvoie les bornes en vigueur : réglage de l'interface, sinon .env,
// sinon automatique (hôte connu) ou bornes fixes du code (hôte inconnu).
// Toujours plafonnées au physique de l'hôte quand il est connu.
func (m *Manager) Limits(ctx context.Context) ResourceLimits {
	l := ResourceLimits{MinMemoryMB: MinMemoryMB, MaxMemoryMB: MaxMemoryMB, MinCPUs: MinCPUs, MaxCPUs: MaxCPUs,
		MinPids: MinPids, MaxPids: MaxPids}
	conf, _ := m.readLimitsConf()
	l.SetMemoryMB, l.SetCPUs = conf.MaxMemoryMB, conf.MaxCPUs
	m.limMu.Lock()
	l.EnvMemoryMB, l.EnvCPUs = m.envMem, m.envCPUs
	m.limMu.Unlock()
	memCap, cpuCap := math.MaxInt, math.Inf(1)
	if hi, ok := m.hostInfo(ctx); ok {
		l.HostMemoryMB, l.HostCPUs = int(hi.MemBytes>>20), hi.CPUs
		l.AutoMemoryMB = max(MinMemoryMB, l.HostMemoryMB*(100-HostReservePct)/100)
		l.AutoCPUs = float64(hi.CPUs)
		l.MaxMemoryMB, l.MaxCPUs = l.AutoMemoryMB, l.AutoCPUs
		memCap, cpuCap = l.HostMemoryMB, l.AutoCPUs
	}
	if l.EnvMemoryMB > 0 {
		l.MaxMemoryMB = min(l.EnvMemoryMB, memCap)
	}
	if l.EnvCPUs > 0 {
		l.MaxCPUs = min(l.EnvCPUs, cpuCap)
	}
	l.DefaultMemoryMB, l.DefaultCPUs = l.MaxMemoryMB, l.MaxCPUs
	if conf.MaxMemoryMB > 0 {
		l.MaxMemoryMB = min(conf.MaxMemoryMB, memCap)
	}
	if conf.MaxCPUs > 0 {
		l.MaxCPUs = min(conf.MaxCPUs, cpuCap)
	}
	return l
}

// SetLimits enregistre les maximums choisis par un administrateur (0 :
// automatique). Ils restent entre le minimum et le physique de l'hôte.
func (m *Manager) SetLimits(ctx context.Context, maxMemoryMB int, maxCPUs float64) (ResourceLimits, error) {
	memCap, cpuCap := MaxMemoryMB, float64(MaxCPUs)
	if hi, ok := m.hostInfo(ctx); ok {
		memCap, cpuCap = int(hi.MemBytes>>20), float64(hi.CPUs)
	}
	switch {
	case maxMemoryMB != 0 && (maxMemoryMB < MinMemoryMB || maxMemoryMB > memCap):
		return ResourceLimits{}, invalid("mémoire maximale entre %d et %d Mo (physique de l'hôte), 0 pour automatique", MinMemoryMB, memCap)
	case maxCPUs != 0 && (maxCPUs < MinCPUs || maxCPUs > cpuCap || math.IsNaN(maxCPUs)):
		return ResourceLimits{}, invalid("vCPU maximum entre %g et %g (physique de l'hôte), 0 pour automatique", float64(MinCPUs), cpuCap)
	}
	b, err := json.MarshalIndent(limitsConf{MaxMemoryMB: maxMemoryMB, MaxCPUs: maxCPUs}, "", "  ")
	if err != nil {
		return ResourceLimits{}, err
	}
	tmp := m.limitsPath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return ResourceLimits{}, err
	}
	if err := os.Rename(tmp, m.limitsPath()); err != nil {
		return ResourceLimits{}, err
	}
	return m.Limits(ctx), nil
}

// checkResources valide mémoire, vCPU et processus contre les bornes en vigueur.
func (m *Manager) checkResources(ctx context.Context, mem int, cpus float64, pids int64) error {
	l := m.Limits(ctx)
	switch {
	case mem < l.MinMemoryMB || mem > l.MaxMemoryMB:
		return invalid("mémoire entre %d et %d Mo", l.MinMemoryMB, l.MaxMemoryMB)
	case math.IsNaN(cpus) || cpus < l.MinCPUs || cpus > l.MaxCPUs:
		return invalid("vCPU entre %s et %s", fmtNum(l.MinCPUs), fmtNum(l.MaxCPUs))
	case pids < l.MinPids || pids > l.MaxPids:
		return invalid("processus entre %d et %d", l.MinPids, l.MaxPids)
	}
	return nil
}

func fmtNum(f float64) string { return strings.Replace(fmt.Sprintf("%g", f), ".", ",", 1) }

// SetResources change à chaud la mémoire, les vCPU et la limite de processus
// d'une instance (docker update), sans recréer ni redémarrer le conteneur.
// Docker refuse une mémoire inférieure à ce que le conteneur utilise déjà.
func (m *Manager) SetResources(ctx context.Context, name string, mem int, cpus float64, pids int64) (Instance, error) {
	if err := m.checkResources(ctx, mem, cpus, pids); err != nil {
		return Instance{}, err
	}
	up, ok := m.eng.(resourceUpdater)
	if !ok {
		return Instance{}, invalid("modification à chaud non disponible avec ce moteur")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.must(name); err != nil {
		return Instance{}, err
	}
	i := m.find(name)
	if i.MemoryMB == mem && i.CPUs == cpus && i.Pids == pids {
		return *i, nil
	}
	if err := up.UpdateResources(ctx, ContainerName(name), int64(mem)<<20, int64(math.Round(cpus*1e9)), pids); err != nil {
		return *i, err
	}
	i.MemoryMB, i.CPUs, i.Pids = mem, cpus, pids
	return *i, m.save()
}
