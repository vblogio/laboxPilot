package instances

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

func snapManager(t *testing.T) (*Manager, *fakeEngine) {
	t.Helper()
	eng := &fakeEngine{}
	m, err := Open(t.TempDir(), eng, images)
	if err != nil {
		t.Fatal(err)
	}
	clock := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	m.now = func() time.Time { clock = clock.Add(time.Second); return clock }
	if _, err := m.Create(context.Background(), "dev", "debian", Options{Owner: "u1"}); err != nil {
		t.Fatal(err)
	}
	return m, eng
}

func TestSnapshotCreateRestore(t *testing.T) {
	ctx := context.Background()
	m, eng := snapManager(t)
	s, err := m.CreateSnapshot(ctx, "dev", "  avant essai  ")
	if err != nil {
		t.Fatal(err)
	}
	if s.Instance != "dev" || s.Kind != SnapshotManual || s.Note != "avant essai" || s.Owner != "u1" || s.Distro != "debian" ||
		!strings.HasPrefix(s.Ref, "laboxpilot-snap/dev:20261210-") {
		t.Fatalf("snapshot = %+v", s)
	}
	if _, err := m.CreateSnapshot(ctx, "dev", strings.Repeat("x", MaxNoteLen+1)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("note trop longue : %v", err)
	}
	// Restauration : snapshot auto de l'état courant, puis conteneur recréé depuis le snapshot.
	eng.calls = nil
	inst, err := m.RestoreSnapshot(ctx, "dev", s.Ref)
	if err != nil {
		t.Fatal(err)
	}
	if inst.Image != s.Ref || eng.specs["laboxpilot-dev"].Image != s.Ref {
		t.Fatalf("image = %s / %s", inst.Image, eng.specs["laboxpilot-dev"].Image)
	}
	if got := afterCommit(t, eng.calls); !slices.Equal(got, []string{"ctr-laboxpilot-dev", "ctr+laboxpilot-dev", "start laboxpilot-dev"}) {
		t.Fatalf("appels = %v", got)
	}
	list, _ := m.Snapshots(ctx, "dev")
	if len(list) != 2 || list[0].Kind != SnapshotAuto || !strings.Contains(list[0].Note, s.Tag) || !slices.Equal(list[1].UsedBy, []string{"dev"}) {
		t.Fatalf("liste = %+v", list)
	}
	// Snapshot en cours d'utilisation : suppression refusée ; l'autre est supprimable.
	if err := m.DeleteSnapshot(ctx, s.Ref); !errors.Is(err, ErrInvalid) {
		t.Fatalf("suppression d'un snapshot utilisé : %v", err)
	}
	if err := m.DeleteSnapshot(ctx, list[0].Ref); err != nil {
		t.Fatal(err)
	}
	if _, err := m.RestoreSnapshot(ctx, "dev", "laboxpilot/debian:13"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("image hors snapshots : %v", err)
	}
}

func TestSnapshotBeforePortsKeepsPackages(t *testing.T) {
	ctx := context.Background()
	m, eng := snapManager(t)
	inst, _, err := m.SetPorts(ctx, "dev", []Port{{Host: 8080, Container: 80}})
	if err != nil {
		t.Fatal(err)
	}
	if !IsSnapshotRef(inst.Image) || eng.specs["laboxpilot-dev"].Image != inst.Image {
		t.Fatalf("le nouveau conteneur doit partir du snapshot : %s", eng.specs["laboxpilot-dev"].Image)
	}
	// Commit impossible : la recréation n'a pas lieu (les paquets ne sont pas perdus).
	eng.commitErr = errors.New("refus")
	eng.calls = nil
	if _, _, err := m.SetPorts(ctx, "dev", nil); err == nil || len(eng.calls) != 1 {
		t.Fatalf("err = %v, appels = %v", err, eng.calls)
	}
	if got, _ := m.Get("dev"); len(got.Ports) != 1 {
		t.Fatalf("ports modifiés malgré l'échec : %+v", got.Ports)
	}
}

func TestSnapshotLimitAndPrune(t *testing.T) {
	ctx := context.Background()
	m, _ := snapManager(t)
	m.SetMaxSnapshots(2)
	// Deux recréations : deux snapshots auto, le plus ancien n'est plus utilisé.
	for _, p := range [][]Port{{{Host: 8080, Container: 80}}, nil, {{Host: 8081, Container: 80}}} {
		if _, _, err := m.SetPorts(ctx, "dev", p); err != nil {
			t.Fatal(err)
		}
	}
	list, _ := m.Snapshots(ctx, "dev")
	if len(list) != 2 || len(list[0].UsedBy) != 1 {
		t.Fatalf("purge des auto : %+v", list)
	}
	// Manuel au maximum : l'auto non utilisé fait place.
	if _, err := m.CreateSnapshot(ctx, "dev", "a"); err != nil {
		t.Fatal(err)
	}
	list, _ = m.Snapshots(ctx, "dev")
	if len(list) != 2 || list[0].Kind != SnapshotManual || len(list[1].UsedBy) != 1 {
		t.Fatalf("après manuel : %+v", list)
	}
	// Plus rien de supprimable : refus.
	if _, err := m.CreateSnapshot(ctx, "dev", "b"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("limite : %v", err)
	}
}

func TestSnapshotCloneAndPurge(t *testing.T) {
	ctx := context.Background()
	m, eng := snapManager(t)
	s, err := m.CreateSnapshot(ctx, "dev", "")
	if err != nil {
		t.Fatal(err)
	}
	clone, err := m.Create(ctx, "copie", "", Options{Snapshot: s.Ref})
	if err != nil {
		t.Fatal(err)
	}
	if clone.Image != s.Ref || clone.Distro != "debian" || eng.specs["laboxpilot-copie"].Image != s.Ref {
		t.Fatalf("clone = %+v", clone)
	}
	if _, err := m.Create(ctx, "x", "", Options{Snapshot: "laboxpilot-snap/dev:inconnu"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("snapshot inconnu : %v", err)
	}
	// Suppression sans purge : snapshots gardés ; avec purge : supprimés sauf celui du clone.
	if _, err := m.CreateSnapshot(ctx, "dev", ""); err != nil {
		t.Fatal(err)
	}
	if err := m.Remove(ctx, "dev", true); err != nil {
		t.Fatal(err)
	}
	all, _ := m.AllSnapshots(ctx)
	if len(all) != 1 || all[0].Ref != s.Ref || !slices.Equal(all[0].UsedBy, []string{"copie"}) {
		t.Fatalf("après purge : %+v", all)
	}
	if err := m.Remove(ctx, "copie", false); err != nil {
		t.Fatal(err)
	}
	if all, _ := m.AllSnapshots(ctx); len(all) != 1 || len(all[0].UsedBy) != 0 {
		t.Fatalf("sans purge : %+v", all)
	}
}
