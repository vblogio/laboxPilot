package instances

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/vLab-BZH/laboxpilot/internal/docker"
)

type fakeEngine struct {
	calls     []string
	specs     map[string]docker.Spec
	failStart bool
	createErr error
}

func (f *fakeEngine) rec(s string) { f.calls = append(f.calls, s) }
func (f *fakeEngine) CreateNetwork(_ context.Context, n string, _ map[string]string) error {
	f.rec("net+" + n)
	return nil
}
func (f *fakeEngine) RemoveNetwork(_ context.Context, n string) error { f.rec("net-" + n); return nil }
func (f *fakeEngine) RemoveVolume(_ context.Context, n string) error  { f.rec("vol-" + n); return nil }
func (f *fakeEngine) CreateContainer(_ context.Context, n string, s docker.Spec) (string, error) {
	f.rec("ctr+" + n)
	if f.createErr != nil {
		return "", f.createErr
	}
	if f.specs == nil {
		f.specs = map[string]docker.Spec{}
	}
	f.specs[n] = s
	return "id", nil
}
func (f *fakeEngine) StartContainer(_ context.Context, n string) error {
	f.rec("start " + n)
	if f.failStart {
		return errors.New("boom")
	}
	return nil
}
func (f *fakeEngine) StopContainer(_ context.Context, n string) error { f.rec("stop " + n); return nil }
func (f *fakeEngine) RemoveContainer(_ context.Context, n string, _ bool) error {
	f.rec("ctr-" + n)
	return nil
}
func (f *fakeEngine) Inspect(_ context.Context, n string) (docker.Info, error) {
	return docker.Info{Running: true, Status: "running"}, nil
}

var images = map[string]string{"debian": "laboxpilot/debian:13", "ubuntu": "laboxpilot/ubuntu:24.04"}

func TestCreateAndPersist(t *testing.T) {
	dir := t.TempDir()
	eng := &fakeEngine{}
	m, err := Open(dir, eng, images)
	if err != nil {
		t.Fatal(err)
	}
	inst, err := m.Create(context.Background(), "dev", "debian", Options{Description: "essai"})
	if err != nil {
		t.Fatal(err)
	}
	if inst.Image != "laboxpilot/debian:13" || inst.MemoryMB != 2048 || inst.CPUs != 2 || inst.Pids != 512 {
		t.Fatalf("défauts : %+v", inst)
	}
	want := []string{"net+laboxpilot-dev", "ctr+laboxpilot-dev", "start laboxpilot-dev"}
	if !slices.Equal(eng.calls, want) {
		t.Fatalf("appels = %v", eng.calls)
	}
	s := eng.specs["laboxpilot-dev"]
	if s.User != "agent" || s.Binds[0] != "laboxpilot-dev-work:/work" || s.MemoryBytes != 2048<<20 || s.NanoCPUs != 2e9 {
		t.Fatalf("spec = %+v", s)
	}
	// Un second gestionnaire (la CLI, un autre processus) voit l'instance.
	m2, _ := Open(dir, eng, images)
	if got, ok := m2.Get("dev"); !ok || got.Description != "essai" {
		t.Fatalf("Get = %+v %v", got, ok)
	}
	if _, err := m.Create(context.Background(), "dev", "debian", Options{}); !errors.Is(err, ErrExists) {
		t.Fatalf("err = %v", err)
	}
}

func TestReloadSeesOtherWriter(t *testing.T) {
	dir := t.TempDir()
	a, _ := Open(dir, &fakeEngine{}, images)
	b, _ := Open(dir, &fakeEngine{}, images)
	if _, err := a.Create(context.Background(), "un", "ubuntu", Options{}); err != nil {
		t.Fatal(err)
	}
	if _, ok := b.Get("un"); !ok {
		t.Fatal("b ne voit pas l'instance créée par a")
	}
	if _, err := b.Create(context.Background(), "deux", "ubuntu", Options{}); err != nil {
		t.Fatal(err)
	}
	if len(a.List()) != 2 {
		t.Fatalf("a voit %d instances", len(a.List()))
	}
}

func TestValidation(t *testing.T) {
	m, _ := Open(t.TempDir(), &fakeEngine{}, images)
	for _, name := range []string{"", "Dev", "1dev", "dev-", "a_b", strings.Repeat("a", 32)} {
		if _, err := m.Create(context.Background(), name, "debian", Options{}); !errors.Is(err, ErrInvalid) {
			t.Errorf("nom %q accepté (err=%v)", name, err)
		}
	}
	if _, err := m.Create(context.Background(), "ok", "arch", Options{}); !errors.Is(err, ErrInvalid) {
		t.Errorf("distribution inconnue acceptée : %v", err)
	}
	if _, err := m.Create(context.Background(), "ok", "debian", Options{MemoryMB: 10}); !errors.Is(err, ErrInvalid) {
		t.Errorf("mémoire trop faible acceptée : %v", err)
	}
	if _, err := m.Create(context.Background(), "ok", "debian", Options{Tools: []string{"rm_rf"}}); !errors.Is(err, ErrInvalid) {
		t.Errorf("outil inconnu accepté : %v", err)
	}
}

func TestCreateRollsBackOnFailure(t *testing.T) {
	dir := t.TempDir()
	eng := &fakeEngine{failStart: true}
	m, _ := Open(dir, eng, images)
	if _, err := m.Create(context.Background(), "dev", "debian", Options{}); err == nil {
		t.Fatal("erreur attendue")
	}
	if !slices.Contains(eng.calls, "ctr-laboxpilot-dev") || !slices.Contains(eng.calls, "net-laboxpilot-dev") {
		t.Fatalf("pas de nettoyage : %v", eng.calls)
	}
	if _, ok := m.Get("dev"); ok {
		t.Fatal("instance enregistrée malgré l'échec")
	}
}

func TestRemove(t *testing.T) {
	eng := &fakeEngine{}
	m, _ := Open(t.TempDir(), eng, images)
	_, _ = m.Create(context.Background(), "dev", "debian", Options{})
	eng.calls = nil
	if err := m.Remove(context.Background(), "dev", false); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(eng.calls, "vol-laboxpilot-dev-work") {
		t.Fatal("le volume ne doit pas être supprimé sans purge")
	}
	if _, ok := m.Get("dev"); ok {
		t.Fatal("instance toujours listée")
	}
	_, _ = m.Create(context.Background(), "dev", "debian", Options{})
	eng.calls = nil
	_ = m.Remove(context.Background(), "dev", true)
	if !slices.Contains(eng.calls, "vol-laboxpilot-dev-work") {
		t.Fatal("purge sans suppression du volume")
	}
	if err := m.Remove(context.Background(), "absente", false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestToolEnabled(t *testing.T) {
	i := Instance{}
	if !i.ToolEnabled("exec") || i.ToolEnabled("docker") {
		t.Fatal("défauts incorrects")
	}
	i.Tools = []string{"read_file"}
	if i.ToolEnabled("exec") || !i.ToolEnabled("read_file") {
		t.Fatal("liste explicite ignorée")
	}
}

func TestCreateImageMissing(t *testing.T) {
	eng := &fakeEngine{createErr: &docker.Error{Status: 404, Message: "No such image: laboxpilot/debian:13"}}
	m, err := Open(t.TempDir(), eng, images)
	if err != nil {
		t.Fatal(err)
	}
	_, err = m.Create(context.Background(), "dev", "debian", Options{})
	if !errors.Is(err, ErrImageMissing) {
		t.Fatalf("attendu ErrImageMissing, obtenu %v", err)
	}
	if !strings.Contains(err.Error(), "laboxpilot/debian:13") {
		t.Errorf("message sans le nom de l'image : %v", err)
	}
	if !slices.Contains(eng.calls, "net-"+NetworkName("dev")) {
		t.Errorf("réseau non retiré : %v", eng.calls)
	}
	if len(m.List()) != 0 {
		t.Errorf("instance conservée malgré l'échec")
	}
	// Une autre erreur 404 n'est pas confondue avec une image absente.
	eng.createErr = &docker.Error{Status: 404, Message: "network not found"}
	if _, err = m.Create(context.Background(), "dev", "debian", Options{}); errors.Is(err, ErrImageMissing) || err == nil {
		t.Fatalf("erreur inattendue : %v", err)
	}
}

func TestRootOption(t *testing.T) {
	ctx := context.Background()
	eng := &fakeEngine{}
	m, _ := Open(t.TempDir(), eng, images)
	// Par défaut : aucune capacité.
	if _, err := m.Create(ctx, "sans", "debian", Options{}); err != nil {
		t.Fatal(err)
	}
	if s := eng.specs["laboxpilot-sans"]; len(s.CapAdd) != 0 || s.User != "agent" {
		t.Fatalf("spec par défaut = %+v", s)
	}
	// Création avec accès root : capacités, utilisateur par défaut inchangé.
	inst, err := m.Create(ctx, "avec", "debian", Options{Root: true})
	if err != nil || !inst.Root || !inst.RootCaps {
		t.Fatalf("Create = %+v %v", inst, err)
	}
	if s := eng.specs["laboxpilot-avec"]; !slices.Equal(s.CapAdd, RootCaps) || s.User != "agent" {
		t.Fatalf("spec root = %+v", s)
	}

	// Activation ensuite : le conteneur est recréé avec les capacités.
	eng.calls = nil
	inst, recreated, err := m.SetRoot(ctx, "sans", true)
	if err != nil || !recreated || !inst.Root || !inst.RootCaps {
		t.Fatalf("SetRoot(true) = %+v %v %v", inst, recreated, err)
	}
	want := []string{"ctr-laboxpilot-sans", "ctr+laboxpilot-sans", "start laboxpilot-sans"}
	if !slices.Equal(eng.calls, want) || !slices.Equal(eng.specs["laboxpilot-sans"].CapAdd, RootCaps) {
		t.Fatalf("appels = %v, spec = %+v", eng.calls, eng.specs["laboxpilot-sans"])
	}
	// Désactivation : rien n'est recréé, les capacités restent mais root est refusé.
	eng.calls = nil
	inst, recreated, err = m.SetRoot(ctx, "sans", false)
	if err != nil || recreated || inst.Root || !inst.RootCaps || len(eng.calls) != 0 {
		t.Fatalf("SetRoot(false) = %+v %v %v %v", inst, recreated, err, eng.calls)
	}
	// Réactivation : capacités déjà là, pas de recréation.
	inst, recreated, err = m.SetRoot(ctx, "sans", true)
	if err != nil || recreated || !inst.Root || len(eng.calls) != 0 {
		t.Fatalf("SetRoot(true) bis = %+v %v %v %v", inst, recreated, err, eng.calls)
	}
	if got, _ := m.Get("sans"); !got.Root {
		t.Fatalf("non persisté : %+v", got)
	}
	if _, _, err := m.SetRoot(ctx, "absente", true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestSetRootRestoresOnCreateFailure(t *testing.T) {
	ctx := context.Background()
	eng := &fakeEngine{}
	m, _ := Open(t.TempDir(), eng, images)
	if _, err := m.Create(ctx, "dev", "debian", Options{}); err != nil {
		t.Fatal(err)
	}
	eng.createErr = errors.New("refus")
	if _, _, err := m.SetRoot(ctx, "dev", true); err == nil {
		t.Fatal("erreur attendue")
	}
	if got, _ := m.Get("dev"); got.Root || got.RootCaps {
		t.Fatalf("état modifié malgré l'échec : %+v", got)
	}
}
