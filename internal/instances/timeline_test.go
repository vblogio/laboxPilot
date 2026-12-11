package instances

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/vLab-BZH/laboxpilot/internal/docker"
)

func planItem(p RestorePlan, key string) RestoreItem { return p.item(key) }

func TestTimelineFullRestore(t *testing.T) {
	ctx := context.Background()
	m, eng := snapManager(t)
	eng.networks = []docker.Network{
		{Name: "laboxpilot-dev", Labels: map[string]string{ManagedLabel: "true", InstanceLabel: "dev"}, Internal: true},
		{Name: "lbpnet-lab", Labels: map[string]string{ManagedLabel: "true", OwnerLabel: "u1"}, Internal: true, Subnet: "10.20.0.0/24"},
	}
	if _, err := m.SetNetworks(ctx, "dev", []string{"lbpnet-lab"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.SetPorts(ctx, "dev", []Port{{Host: 8080, Container: 80}}); err != nil {
		t.Fatal(err)
	}
	s, err := m.CreateSnapshot(ctx, "dev", "référence")
	if err != nil {
		t.Fatal(err)
	}
	c := s.Config
	if c == nil || len(c.Ports) != 1 || len(c.Networks) != 1 || c.Networks[0].Subnet != "10.20.0.0/24" || c.Networks[0].Owner != "u1" ||
		c.Internet == nil || *c.Internet || c.MemoryMB != 2048 {
		t.Fatalf("config enregistrée = %+v", c)
	}
	// Changements depuis : ports retirés, routage IP, réseau partagé détaché puis supprimé.
	if _, _, err := m.SetPorts(ctx, "dev", nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.SetForward(ctx, "dev", true); err != nil {
		t.Fatal(err)
	}
	if _, err := m.SetNetworks(ctx, "dev", nil); err != nil {
		t.Fatal(err)
	}
	eng.networks = eng.networks[:1]

	p, err := m.RestorePlan(ctx, "dev", s.Ref)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Full || !planItem(p, "ports").Changed || !planItem(p, "forward").Changed || planItem(p, "resources").Changed ||
		!planItem(p, "net:lbpnet-lab").Missing || planItem(p, "internet").Changed {
		t.Fatalf("plan = %+v", p.Items)
	}
	// Changements réservés aux administrateurs (ports, routage IP).
	if _, err := m.RestoreFull(ctx, "dev", s.Ref, RestoreOptions{User: "u1"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("restauration non admin : %v", err)
	}
	eng.calls, eng.netSpecs = nil, nil
	res, err := m.RestoreFull(ctx, "dev", s.Ref, RestoreOptions{Admin: true, RecreateNetworks: true, Start: true})
	if err != nil {
		t.Fatal(err)
	}
	i := res.Instance
	if i.Image != s.Ref || len(i.Ports) != 1 || i.Forward || !slices.Equal(i.Networks, []string{"lbpnet-lab"}) || res.Auto == "" {
		t.Fatalf("instance restaurée = %+v (%+v)", i, res)
	}
	if len(eng.netSpecs) != 1 || eng.netSpecs[0].Name != "lbpnet-lab" || !eng.netSpecs[0].Internal ||
		eng.netSpecs[0].IPAM[0].Subnet != "10.20.0.0/24" || eng.netSpecs[0].Labels[OwnerLabel] != "u1" {
		t.Fatalf("réseau recréé = %+v", eng.netSpecs)
	}
	sp := eng.specs["laboxpilot-dev"]
	if slices.Contains(sp.CapAdd, "NET_ADMIN") || len(sp.Ports) != 1 || !slices.Contains(eng.calls, "conn lbpnet-lab laboxpilot-dev") {
		t.Fatalf("conteneur = %+v, appels = %v", sp, eng.calls)
	}
	if !slices.Equal(res.Recreated, []string{"lbpnet-lab"}) || !slices.Contains(res.Applied, "ports") || !slices.Contains(res.Applied, "forward") {
		t.Fatalf("résultat = %+v", res)
	}
	// Le snapshot auto pris avant porte l'état d'avant (routage IP) : on peut revenir.
	auto, err := m.RestorePlan(ctx, "dev", res.Auto)
	if err != nil || !auto.Snapshot.Config.Forward || !planItem(auto, "forward").Changed {
		t.Fatalf("snapshot auto = %+v, %v", auto.Snapshot.Config, err)
	}
}

func TestTimelineMissingNetworkSkipped(t *testing.T) {
	ctx := context.Background()
	m, eng := snapManager(t)
	eng.networks = []docker.Network{{Name: "lbpnet-lab", Labels: map[string]string{ManagedLabel: "true"}, Internal: true}}
	if _, err := m.SetNetworks(ctx, "dev", []string{"lbpnet-lab"}); err != nil {
		t.Fatal(err)
	}
	s, err := m.CreateSnapshot(ctx, "dev", "")
	if err != nil {
		t.Fatal(err)
	}
	eng.networks = nil
	if _, err := m.SetNetworks(ctx, "dev", nil); err != nil {
		t.Fatal(err)
	}
	// Utilisateur, sans recréation : instance restaurée sans le réseau.
	res, err := m.RestoreFull(ctx, "dev", s.Ref, RestoreOptions{User: "u1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Instance.Networks) != 0 || !slices.Contains(res.Skipped, "net:lbpnet-lab") {
		t.Fatalf("résultat = %+v", res)
	}
	// Recréation d'un réseau sans propriétaire : administrateurs seulement.
	if _, err := m.RestoreFull(ctx, "dev", s.Ref, RestoreOptions{User: "u1", RecreateNetworks: true}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("recréation non admin : %v", err)
	}
}

func TestTimelineLegacySnapshot(t *testing.T) {
	ctx := context.Background()
	m, eng := snapManager(t)
	s, err := m.CreateSnapshot(ctx, "dev", "")
	if err != nil {
		t.Fatal(err)
	}
	delete(eng.imgs[len(eng.imgs)-1].Labels, SnapshotConfigLabel) // snapshot d'avant le time navigator
	if _, _, err := m.SetPorts(ctx, "dev", []Port{{Host: 8080, Container: 80}}); err != nil {
		t.Fatal(err)
	}
	p, err := m.RestorePlan(ctx, "dev", s.Ref)
	if err != nil || p.Full || len(p.Items) != 1 || !strings.Contains(strings.Join(p.Notes, " "), "seul le système de fichiers") {
		t.Fatalf("plan = %+v, %v", p, err)
	}
	res, err := m.RestoreFull(ctx, "dev", s.Ref, RestoreOptions{User: "u1"})
	if err != nil || res.Instance.Image != s.Ref || len(res.Instance.Ports) != 1 {
		t.Fatalf("fichiers seuls : %+v, %v", res.Instance, err)
	}
}

func TestTimelinePortClash(t *testing.T) {
	ctx := context.Background()
	m, _ := snapManager(t)
	if _, _, err := m.SetPorts(ctx, "dev", []Port{{Host: 8080, Container: 80}}); err != nil {
		t.Fatal(err)
	}
	s, _ := m.CreateSnapshot(ctx, "dev", "")
	if _, _, err := m.SetPorts(ctx, "dev", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Create(ctx, "web", "debian", Options{}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.SetPorts(ctx, "web", []Port{{Host: 8080, Container: 80}}); err != nil {
		t.Fatal(err)
	}
	p, _ := m.RestorePlan(ctx, "dev", s.Ref)
	if it := planItem(p, "ports"); !it.Blocking || !strings.Contains(it.Warning, "web") {
		t.Fatalf("conflit de port = %+v", it)
	}
	if _, err := m.RestoreFull(ctx, "dev", s.Ref, RestoreOptions{Admin: true}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("restauration bloquée attendue : %v", err)
	}
}

func TestTimelineRestoreToNewInstance(t *testing.T) {
	ctx := context.Background()
	m, eng := snapManager(t)
	eng.networks = []docker.Network{
		{Name: "laboxpilot-dev", Labels: map[string]string{ManagedLabel: "true", InstanceLabel: "dev"}},
		{Name: "lbpnet-lab", Labels: map[string]string{ManagedLabel: "true"}, Internal: true},
	}
	if _, _, err := m.SetPorts(ctx, "dev", []Port{{Host: 8080, Container: 80}}); err != nil {
		t.Fatal(err)
	}
	s, _ := m.CreateSnapshot(ctx, "dev", "")
	// Port hôte déjà publié par l'instance d'origine : refusé.
	if _, err := m.Create(ctx, "copie", "", Options{Snapshot: s.Ref, Ports: s.Config.Ports}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("conflit de port : %v", err)
	}
	// Réseau propre d'une autre instance : refusé.
	if _, err := m.Create(ctx, "copie", "", Options{Snapshot: s.Ref, Networks: []string{"laboxpilot-dev"}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("réseau propre : %v", err)
	}
	eng.netSpecs = nil
	inst, err := m.Create(ctx, "copie", "", Options{Snapshot: s.Ref, Description: "essai", Forward: true, Internet: true,
		Ports: []Port{{Host: 8081, Container: 80}}, Networks: []string{"lbpnet-lab"}, Admin: true})
	if err != nil {
		t.Fatal(err)
	}
	sp := eng.specs["laboxpilot-copie"]
	if inst.Image != s.Ref || !inst.Forward || len(inst.Ports) != 1 || !slices.Equal(inst.Networks, []string{"lbpnet-lab"}) ||
		!slices.Contains(sp.CapAdd, "NET_ADMIN") || len(sp.Ports) != 1 || len(eng.netSpecs) != 1 || eng.netSpecs[0].Internal {
		t.Fatalf("instance = %+v, spec = %+v, réseaux = %+v", inst, sp, eng.netSpecs)
	}
}
