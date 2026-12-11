package instances

import (
	"context"
	"slices"
	"testing"

	"github.com/vLab-BZH/laboxpilot/internal/docker"
)

func TestOrphansAndPurge(t *testing.T) {
	ctx := context.Background()
	m, eng := snapManager(t)
	if _, err := m.Create(ctx, "old", "debian", Options{}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CreateSnapshot(ctx, "old", "garde"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CreateSnapshot(ctx, "dev", ""); err != nil {
		t.Fatal(err)
	}
	if err := m.Remove(ctx, "old", false); err != nil {
		t.Fatal(err)
	}
	eng.volumes = []string{"laboxpilot-dev-work", "laboxpilot-dev-data", "laboxpilot-old-work", "laboxpilot-old-cache"}
	eng.networks = []docker.Network{
		{Name: "laboxpilot-dev", Labels: map[string]string{ManagedLabel: "true", InstanceLabel: "dev"}},
		{Name: "laboxpilot-ghost", Labels: map[string]string{ManagedLabel: "true", InstanceLabel: "ghost"}},
		{Name: "lbpnet-vide", Labels: map[string]string{ManagedLabel: "true"}},
	}
	eng.netInfo = map[string]docker.NetworkInfo{"lbpnet-vide": {}}
	eng.containers = []docker.Container{
		{Name: "laboxpilot-dev", Labels: map[string]string{ManagedLabel: "true", InstanceLabel: "dev"}},
		{Name: "laboxpilot-ghost", Labels: map[string]string{ManagedLabel: "true", InstanceLabel: "ghost"}, State: "exited"},
		{Name: "laboxpilot-image-debian-1", Labels: map[string]string{ManagedLabel: "true"}},
	}
	list, err := m.Orphans(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, o := range list {
		got = append(got, o.Kind+":"+o.Name)
	}
	want := []string{"container:laboxpilot-ghost", "volume:laboxpilot-old-cache", "volume:laboxpilot-old-work",
		"network:laboxpilot-ghost", "shared:lbpnet-vide"}
	if len(list) != 6 || list[1].Kind != OrphanSnapshot || list[1].Instance != "old" || !slices.Equal(slices.Delete(slices.Clone(got), 1, 2), want) {
		t.Fatalf("orphelins = %v", got)
	}
	snap := list[1].Name
	eng.calls = nil
	res, err := m.Purge(ctx, []OrphanRef{{OrphanSnapshot, snap}, {OrphanVolume, "laboxpilot-dev-data"}, {OrphanContainer, "laboxpilot-ghost"}})
	if err != nil {
		t.Fatal(err)
	}
	if !res[0].OK || res[1].OK || !res[2].OK || !slices.Contains(eng.calls, "rmi "+snap) || slices.Contains(eng.calls, "vol-laboxpilot-dev-data") {
		t.Fatalf("purge = %+v, appels = %v", res, eng.calls)
	}
}
