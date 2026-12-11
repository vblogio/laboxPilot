package instances

import (
	"context"
	"errors"
	"testing"

	"github.com/vLab-BZH/laboxpilot/internal/docker"
)

// hostEngine : moteur factice avec les ressources de l'hôte et docker update.
type hostEngine struct {
	*fakeEngine
	info    docker.HostInfo
	updates []string
	upErr   error
}

func (h *hostEngine) Info(context.Context) (docker.HostInfo, error) { return h.info, nil }
func (h *hostEngine) UpdateResources(_ context.Context, name string, mem, cpus, pids int64) error {
	if h.upErr != nil {
		return h.upErr
	}
	h.updates = append(h.updates, name)
	return nil
}

func TestLimitsAndSetResources(t *testing.T) {
	ctx := context.Background()
	eng := &hostEngine{fakeEngine: &fakeEngine{}, info: docker.HostInfo{CPUs: 8, MemBytes: 16 << 30}}
	m, _ := Open(t.TempDir(), eng, images)

	l := m.Limits(ctx)
	if l.MaxMemoryMB != 16384*90/100 || l.MaxCPUs != 8 || l.HostMemoryMB != 16384 || l.SetMemoryMB != 0 {
		t.Fatalf("automatique : %+v", l)
	}
	if _, err := m.Create(ctx, "big", "debian", Options{MemoryMB: 16000, CPUs: 1}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("au-delà de 90 %% de la RAM : %v", err)
	}
	if _, err := m.Create(ctx, "web", "debian", Options{MemoryMB: 1024, CPUs: 1}); err != nil {
		t.Fatal(err)
	}

	// Réglage administrateur : plafonné au physique.
	if _, err := m.SetLimits(ctx, 20000, 0); !errors.Is(err, ErrInvalid) {
		t.Fatalf("au-delà du physique : %v", err)
	}
	if _, err := m.SetLimits(ctx, 0, 9); !errors.Is(err, ErrInvalid) {
		t.Fatalf("vCPU au-delà du physique : %v", err)
	}
	if l, err := m.SetLimits(ctx, 4096, 2); err != nil || l.MaxMemoryMB != 4096 || l.MaxCPUs != 2 || l.SetCPUs != 2 {
		t.Fatalf("SetLimits = %+v, %v", l, err)
	}

	// Modification à chaud dans les bornes.
	if _, err := m.SetResources(ctx, "web", 8192, 1, 512); !errors.Is(err, ErrInvalid) {
		t.Fatalf("au-delà du maximum réglé : %v", err)
	}
	inst, err := m.SetResources(ctx, "web", 3072, 2, 1024)
	if err != nil || inst.MemoryMB != 3072 || inst.CPUs != 2 || inst.Pids != 1024 || len(eng.updates) != 1 {
		t.Fatalf("SetResources = %+v, %v, %v", inst, err, eng.updates)
	}
	get := func() Instance { i, _ := m.Get("web"); return i }
	if get().MemoryMB != 3072 {
		t.Fatal("non enregistré")
	}
	// Refus de Docker : rien n'est changé.
	eng.upErr = errors.New("refus")
	if _, err := m.SetResources(ctx, "web", 2048, 2, 1024); err == nil || get().MemoryMB != 3072 {
		t.Fatalf("refus Docker : %v %+v", err, get())
	}

	// Retour à l'automatique.
	if l, err := m.SetLimits(ctx, 0, 0); err != nil || l.MaxMemoryMB != l.AutoMemoryMB {
		t.Fatalf("automatique : %+v %v", l, err)
	}
}

func TestLimitsFromEnv(t *testing.T) {
	ctx := context.Background()
	eng := &hostEngine{fakeEngine: &fakeEngine{}, info: docker.HostInfo{CPUs: 8, MemBytes: 16 << 30}}
	m, _ := Open(t.TempDir(), eng, images)
	if err := m.SetDefaultLimits(100, 0); err == nil {
		t.Fatal("mémoire sous le minimum acceptée")
	}
	// .env au-delà du physique : plafonné.
	if err := m.SetDefaultLimits(32768, 12); err != nil {
		t.Fatal(err)
	}
	if l := m.Limits(ctx); l.MaxMemoryMB != 16384 || l.MaxCPUs != 8 {
		t.Fatalf(".env plafonné : %+v", l)
	}
	// .env remplace l'automatique.
	if err := m.SetDefaultLimits(8192, 4); err != nil {
		t.Fatal(err)
	}
	if l := m.Limits(ctx); l.MaxMemoryMB != 8192 || l.MaxCPUs != 4 || l.DefaultMemoryMB != 8192 || l.EnvCPUs != 4 || l.AutoMemoryMB != 16384*90/100 {
		t.Fatalf(".env : %+v", l)
	}
	// L'interface l'emporte sur le .env, puis on y revient.
	if l, err := m.SetLimits(ctx, 12288, 6); err != nil || l.MaxMemoryMB != 12288 || l.MaxCPUs != 6 || l.DefaultCPUs != 4 {
		t.Fatalf("interface > .env : %+v %v", l, err)
	}
	if l, _ := m.SetLimits(ctx, 0, 0); l.MaxMemoryMB != 8192 || l.MaxCPUs != 4 {
		t.Fatalf("retour au .env : %+v", l)
	}
	// Hôte inconnu : le .env remplace les bornes fixes.
	m2, _ := Open(t.TempDir(), &fakeEngine{}, images)
	_ = m2.SetDefaultLimits(4096, 2)
	if l := m2.Limits(ctx); l.MaxMemoryMB != 4096 || l.MaxCPUs != 2 {
		t.Fatalf("hôte inconnu : %+v", l)
	}
}
