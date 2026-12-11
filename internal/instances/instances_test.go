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
	calls      []string
	specs      map[string]docker.Spec
	failStart  bool
	createErr  error
	volumes    []string
	networks   []docker.Network
	connErr    error
	netSpecs   []docker.NetworkSpec // réseaux créés
	netInfo    map[string]docker.NetworkInfo
	netErr     error // échec de la création suivante d'un réseau
	containers []docker.Container
	fakeImages
}

func (f *fakeEngine) ListNetworks(_ context.Context, k, v string) ([]docker.Network, error) {
	return f.networks, nil
}
func (f *fakeEngine) ListContainers(_ context.Context, k, v string) ([]docker.Container, error) {
	return f.containers, nil
}
func (f *fakeEngine) ConnectNetwork(_ context.Context, n, c string) error {
	f.rec("conn " + n + " " + c)
	return f.connErr
}
func (f *fakeEngine) DisconnectNetwork(_ context.Context, n, c string) error {
	f.rec("disc " + n + " " + c)
	return nil
}

func (f *fakeEngine) rec(s string) { f.calls = append(f.calls, s) }
func (f *fakeEngine) CreateNetwork(_ context.Context, s docker.NetworkSpec) error {
	f.rec("net+" + s.Name)
	if f.netErr != nil {
		err := f.netErr
		f.netErr = nil
		return err
	}
	f.netSpecs = append(f.netSpecs, s)
	return nil
}
func (f *fakeEngine) InspectNetwork(_ context.Context, n string) (docker.NetworkInfo, error) {
	if i, ok := f.netInfo[n]; ok {
		return i, nil
	}
	return docker.NetworkInfo{}, &docker.Error{Status: 404, Message: "absent"}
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
func (f *fakeEngine) ListVolumes(_ context.Context, prefix string) ([]string, error) {
	return f.volumes, nil
}
func (f *fakeEngine) Inspect(_ context.Context, n string) (docker.Info, error) {
	return docker.Info{Running: true, Status: "running", User: f.specs[n].User, Labels: map[string]string{
		PackagesLabel: "bash  python3 nodejs ", SystemctlLabel: "docker-systemctl-replacement 1.7.1097"}}, nil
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
	if s := eng.specs["laboxpilot-sans"]; len(s.CapAdd) != 0 || s.User != "agent" || !slices.Equal(s.Cmd, IdleCmd) {
		t.Fatalf("spec par défaut = %+v", s)
	}
	// Création avec accès root : capacités, utilisateur par défaut inchangé.
	inst, err := m.Create(ctx, "avec", "debian", Options{Root: true})
	if err != nil || !inst.Root || !inst.RootCaps {
		t.Fatalf("Create = %+v %v", inst, err)
	}
	if s := eng.specs["laboxpilot-avec"]; !slices.Equal(s.CapAdd, RootCaps) || s.User != "root" || !slices.Equal(s.Cmd, BootCmd) {
		t.Fatalf("spec root = %+v", s)
	}

	// Activation ensuite : le conteneur est recréé avec les capacités.
	eng.calls = nil
	inst, recreated, err := m.SetRoot(ctx, "sans", true)
	if err != nil || !recreated || !inst.Root || !inst.RootCaps {
		t.Fatalf("SetRoot(true) = %+v %v %v", inst, recreated, err)
	}
	want := []string{"ctr-laboxpilot-sans", "ctr+laboxpilot-sans", "start laboxpilot-sans"}
	if !slices.Equal(afterCommit(t, eng.calls), want) || !slices.Equal(eng.specs["laboxpilot-sans"].CapAdd, RootCaps) {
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

func TestSetPorts(t *testing.T) {
	ctx := context.Background()
	eng := &fakeEngine{}
	m, _ := Open(t.TempDir(), eng, images)
	for _, n := range []string{"web", "db"} {
		if _, err := m.Create(ctx, n, "debian", Options{}); err != nil {
			t.Fatal(err)
		}
	}
	eng.calls = nil
	inst, recreated, err := m.SetPorts(ctx, "web", []Port{{Host: 8080, Container: 80}, {IP: "0.0.0.0", Host: 5353, Container: 53, Proto: "UDP"}})
	if err != nil || !recreated {
		t.Fatalf("SetPorts = %+v %v %v", inst, recreated, err)
	}
	want := []Port{{IP: "0.0.0.0", Host: 5353, Container: 53, Proto: "udp"}, {IP: "127.0.0.1", Host: 8080, Container: 80, Proto: "tcp"}}
	if !slices.Equal(inst.Ports, want) {
		t.Fatalf("ports = %+v", inst.Ports)
	}
	if !slices.Equal(afterCommit(t, eng.calls), []string{"ctr-laboxpilot-web", "ctr+laboxpilot-web", "start laboxpilot-web"}) {
		t.Fatalf("appels = %v", eng.calls)
	}
	if got := eng.specs["laboxpilot-web"].Ports; len(got) != 2 || got[1].Host != 8080 || got[1].IP != "127.0.0.1" {
		t.Fatalf("spec ports = %+v", got)
	}
	if got, _ := m.Get("web"); !slices.Equal(got.Ports, want) {
		t.Fatalf("non persisté : %+v", got)
	}
	// Même liste : rien n'est recréé.
	eng.calls = nil
	if _, recreated, err := m.SetPorts(ctx, "web", want); err != nil || recreated || len(eng.calls) != 0 {
		t.Fatalf("idempotence : %v %v %v", recreated, err, eng.calls)
	}
	// Conflits avec une autre instance : même adresse, ou 0.0.0.0 contre une adresse précise.
	for _, p := range []Port{{Host: 8080, Container: 80}, {IP: "0.0.0.0", Host: 8080, Container: 81}, {IP: "10.0.0.1", Host: 5353, Container: 53, Proto: "udp"}} {
		if _, _, err := m.SetPorts(ctx, "db", []Port{p}); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "web") {
			t.Fatalf("%v : err = %v", p, err)
		}
	}
	// Pas de conflit : autre protocole, ou autre adresse précise.
	if _, _, err := m.SetPorts(ctx, "db", []Port{{Host: 8080, Container: 80, Proto: "udp"}, {IP: "10.0.0.1", Host: 8081, Container: 80}}); err != nil {
		t.Fatal(err)
	}
	// Retrait de tous les ports.
	if inst, recreated, err := m.SetPorts(ctx, "web", nil); err != nil || !recreated || len(inst.Ports) != 0 || len(eng.specs["laboxpilot-web"].Ports) != 0 {
		t.Fatalf("retrait : %+v %v %v", inst, recreated, err)
	}
}

func TestSetPortsValidation(t *testing.T) {
	ctx := context.Background()
	m, _ := Open(t.TempDir(), &fakeEngine{}, images)
	if _, err := m.Create(ctx, "dev", "debian", Options{}); err != nil {
		t.Fatal(err)
	}
	bad := [][]Port{
		{{Host: 0, Container: 80}},
		{{Host: 80, Container: 70000}},
		{{Host: 80, Container: 80, Proto: "sctp"}},
		{{IP: "localhost", Host: 80, Container: 80}},
		{{Host: 80, Container: 80}, {Host: 80, Container: 81}},
		{{IP: "0.0.0.0", Host: 80, Container: 80}, {Host: 80, Container: 81}},
	}
	for _, ports := range bad {
		if _, _, err := m.SetPorts(ctx, "dev", ports); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%v : err = %v", ports, err)
		}
	}
	if _, _, err := m.SetPorts(ctx, "absente", nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
	if s := (Port{IP: "::1", Host: 8080, Container: 80, Proto: "tcp"}).String(); s != "[::1]:8080:80/tcp" {
		t.Fatalf("String = %q", s)
	}
}

func TestSetPortsRestoresOnStartFailure(t *testing.T) {
	ctx := context.Background()
	eng := &fakeEngine{}
	m, _ := Open(t.TempDir(), eng, images)
	if _, err := m.Create(ctx, "dev", "debian", Options{}); err != nil {
		t.Fatal(err)
	}
	eng.failStart = true // port déjà pris sur l'hôte : Docker refuse au démarrage
	if _, _, err := m.SetPorts(ctx, "dev", []Port{{Host: 22, Container: 22}}); err == nil {
		t.Fatal("erreur attendue")
	}
	if got, _ := m.Get("dev"); len(got.Ports) != 0 {
		t.Fatalf("état modifié malgré l'échec : %+v", got)
	}
	if len(eng.specs["laboxpilot-dev"].Ports) != 0 {
		t.Fatalf("conteneur d'origine non remis : %+v", eng.specs["laboxpilot-dev"])
	}
}

func TestParsePort(t *testing.T) {
	for in, want := range map[string]Port{
		"8080:80":             {Host: 8080, Container: 80},
		"0.0.0.0:5353:53/udp": {IP: "0.0.0.0", Host: 5353, Container: 53, Proto: "udp"},
		"[::1]:8443:443/tcp":  {IP: "::1", Host: 8443, Container: 443, Proto: "tcp"},
	} {
		if got, err := ParsePort(in); err != nil || got != want {
			t.Fatalf("%s : %+v %v", in, got, err)
		}
	}
	for _, in := range []string{"80", "a:80", "1.2.3.4:x:80"} {
		if _, err := ParsePort(in); err == nil {
			t.Fatalf("%s : erreur attendue", in)
		}
	}
}

func TestWorkMount(t *testing.T) {
	ctx := context.Background()
	eng := &fakeEngine{volumes: []string{"laboxpilot-old-work", "laboxpilot-a-work", "laboxpilot-data", "laboxpilot-x-work"}}
	m, _ := Open(t.TempDir(), eng, images)
	if _, err := m.Create(ctx, "a", "debian", Options{}); err != nil {
		t.Fatal(err)
	}
	if got := eng.specs["laboxpilot-a"].Binds[0]; got != "laboxpilot-a-work:/work" {
		t.Fatalf("défaut : %s", got)
	}
	free, err := m.FreeVolumes(ctx)
	if err != nil || !slices.Equal(free, []string{"laboxpilot-old-work", "laboxpilot-x-work"}) {
		t.Fatalf("FreeVolumes = %v %v", free, err)
	}
	// Reprise d'un volume libre.
	b, err := m.Create(ctx, "b", "debian", Options{Work: &WorkMount{Type: "volume", Source: "laboxpilot-old-work"}})
	if err != nil || b.Work == nil || !b.Work.Reused || eng.specs["laboxpilot-b"].Binds[0] != "laboxpilot-old-work:/work" {
		t.Fatalf("reprise : %+v %v", b, err)
	}
	if !strings.Contains(b.Compose(), "external: true") {
		t.Fatal("compose : volume repris non externe")
	}
	// Refus : volume déjà monté, volume hors laboxpilot-*-work, nom par défaut d'une autre instance repris.
	for _, w := range []*WorkMount{{Source: "laboxpilot-old-work"}, {Source: "laboxpilot-a-work"}, {Source: "laboxpilot-data"}, {Source: "mysql-data"}} {
		if _, err := m.Create(ctx, "c", "debian", Options{Work: w}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%+v : err = %v", w, err)
		}
	}
	// Une instance « old » ne peut plus prendre son volume par défaut : il est monté par b.
	if _, err := m.Create(ctx, "old", "debian", Options{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("old : err = %v", err)
	}
	// Bind : refusé sans WORK_ROOT, puis sous la racine seulement.
	if _, err := m.Create(ctx, "c", "debian", Options{Work: &WorkMount{Type: "bind", Source: "projets/c"}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bind sans racine : %v", err)
	}
	if err := m.SetWorkRoot("relatif"); err == nil {
		t.Fatal("racine relative acceptée")
	}
	if err := m.SetWorkRoot("/srv/labox/"); err != nil {
		t.Fatal(err)
	}
	for _, src := range []string{"../etc", "a/../../etc", "/", "a/./b", ".cache", "a b"} {
		if _, err := m.Create(ctx, "c", "debian", Options{Work: &WorkMount{Type: "bind", Source: src}}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("bind %q : err = %v", src, err)
		}
	}
	c, err := m.Create(ctx, "c", "debian", Options{Work: &WorkMount{Type: "bind", Source: "/projets/c/"}})
	if err != nil || c.Work.Source != "/srv/labox/projets/c" || eng.specs["laboxpilot-c"].Binds[0] != "/srv/labox/projets/c:/work" {
		t.Fatalf("bind : %+v %v", c, err)
	}
	if cc := c.Compose(); !strings.Contains(cc, "- /srv/labox/projets/c:/work  # dossier") || strings.Contains(cc, "\nvolumes:") {
		t.Fatalf("compose bind :\n%s", cc)
	}
	// Dossier imbriqué dans un dossier déjà monté : refusé.
	if _, err := m.Create(ctx, "d", "debian", Options{Work: &WorkMount{Type: "bind", Source: "projets"}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bind parent : %v", err)
	}
	// Purge : jamais le dossier de l'hôte ; le volume repris, oui.
	eng.calls = nil
	if err := m.Remove(ctx, "c", true); err != nil || slices.ContainsFunc(eng.calls, func(s string) bool { return strings.HasPrefix(s, "vol-") }) {
		t.Fatalf("purge bind : %v %v", err, eng.calls)
	}
	eng.calls = nil
	if err := m.Remove(ctx, "b", true); err != nil || !slices.Contains(eng.calls, "vol-laboxpilot-old-work") {
		t.Fatalf("purge volume repris : %v %v", err, eng.calls)
	}
}

func TestSetNetworks(t *testing.T) {
	eng := &fakeEngine{networks: []docker.Network{
		{Name: "laboxpilot-a", Labels: map[string]string{ManagedLabel: "true", InstanceLabel: "a"}},
		{Name: "laboxpilot-b", Labels: map[string]string{ManagedLabel: "true", InstanceLabel: "b"}},
		{Name: "lbpnet-commun", Labels: map[string]string{ManagedLabel: "true"}},
	}}
	m, _ := Open(t.TempDir(), eng, images)
	ctx := context.Background()
	m.Create(ctx, "a", "debian", Options{})
	m.Create(ctx, "b", "debian", Options{})
	// Le réseau propre d'une autre instance est refusé : réseau partagé seulement.
	if _, err := m.SetNetworks(ctx, "a", []string{"laboxpilot-b"}); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "réservé") {
		t.Fatalf("réseau propre d'une autre instance : %v", err)
	}
	if _, err := m.SetNetworks(ctx, "a", []string{"bridge"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("réseau non géré : %v", err)
	}
	if _, err := m.SetNetworks(ctx, "a", []string{"laboxpilot-a"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("propre réseau : %v", err)
	}
	eng.calls = nil
	inst, err := m.SetNetworks(ctx, "a", []string{"lbpnet-commun", " lbpnet-commun"})
	if err != nil || !slices.Equal(inst.Networks, []string{"lbpnet-commun"}) || !slices.Equal(eng.calls, []string{"conn lbpnet-commun laboxpilot-a"}) {
		t.Fatalf("ajout : %+v %v %v", inst, err, eng.calls)
	}
	// Recréation (ports) : le conteneur est relié de nouveau au réseau supplémentaire.
	eng.calls = nil
	if _, _, err := m.SetPorts(ctx, "a", []Port{{Host: 8080, Container: 80}}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(eng.calls, "conn lbpnet-commun laboxpilot-a") {
		t.Fatalf("recréation sans réseau supplémentaire : %v", eng.calls)
	}
	if c := inst.Compose(); !strings.Contains(c, "  extra1:\n    name: lbpnet-commun\n    external: true") {
		t.Fatalf("compose :\n%s", c)
	}
	// Échec de connexion : rien n'est enregistré.
	eng.connErr = errors.New("refus")
	if _, err := m.SetNetworks(ctx, "b", []string{"lbpnet-commun"}); err == nil {
		t.Fatal("erreur attendue")
	}
	if i, _ := m.Get("b"); len(i.Networks) != 0 {
		t.Fatalf("b : %+v", i)
	}
	eng.connErr = nil
	// Rattachement hérité au réseau propre d'une autre instance (avant les
	// réseaux partagés) : gardé tel quel ; supprimer b en détache a.
	m.find("a").Networks = []string{"laboxpilot-b"}
	m.save()
	if i, err := m.SetNetworks(ctx, "a", []string{"laboxpilot-b"}); err != nil || !slices.Equal(i.Networks, []string{"laboxpilot-b"}) {
		t.Fatalf("hérité gardé : %+v %v", i, err)
	}
	eng.calls = nil
	if err := m.Remove(ctx, "b", false); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(eng.calls, []string{"ctr-laboxpilot-b", "disc laboxpilot-b laboxpilot-a", "net-laboxpilot-b"}) {
		t.Fatalf("appels : %v", eng.calls)
	}
	if i, _ := m.Get("a"); len(i.Networks) != 0 {
		t.Fatalf("a : %+v", i)
	}
}

func TestState(t *testing.T) {
	eng := &fakeEngine{}
	m, err := Open(t.TempDir(), eng, images)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Create(context.Background(), "dev", "debian", Options{}); err != nil {
		t.Fatal(err)
	}
	st, err := m.State(context.Background(), "dev")
	if err != nil || st.Status != "running" || !slices.Equal(st.Packages, []string{"bash", "python3", "nodejs"}) ||
		st.Systemctl != "docker-systemctl-replacement 1.7.1097" || st.Boot {
		t.Fatalf("State = %+v, %v", st, err)
	}
	if _, err := m.Create(context.Background(), "srv", "debian", Options{Root: true}); err != nil {
		t.Fatal(err)
	}
	if st, _ := m.State(context.Background(), "srv"); !st.Boot {
		t.Fatalf("State root = %+v", st)
	}
	if _, err := m.State(context.Background(), "absente"); err != ErrNotFound {
		t.Fatalf("err = %v", err)
	}
}

func TestCreateInternalNetwork(t *testing.T) {
	eng := &fakeEngine{}
	m, _ := Open(t.TempDir(), eng, images)
	if _, err := m.Create(context.Background(), "a", "debian", Options{}); err != nil {
		t.Fatal(err)
	}
	if len(eng.netSpecs) != 1 || eng.netSpecs[0].Name != "laboxpilot-a" || !eng.netSpecs[0].Internal {
		t.Fatalf("réseau propre sans accès Internet attendu : %+v", eng.netSpecs)
	}
}

func TestSetInternet(t *testing.T) {
	eng := &fakeEngine{networks: []docker.Network{{Name: "laboxpilot-a", Labels: map[string]string{ManagedLabel: "true", InstanceLabel: "a"}}}}
	m, _ := Open(t.TempDir(), eng, images)
	ctx := context.Background()
	m.Create(ctx, "a", "debian", Options{})
	m.Create(ctx, "b", "debian", Options{})
	m.Create(ctx, "c", "debian", Options{})
	// b et c reliées au réseau de a (rattachement hérité).
	m.find("b").Networks = []string{"laboxpilot-a"}
	m.find("c").Networks = []string{"laboxpilot-a"}
	m.save()
	spec := docker.NetworkSpec{Name: "laboxpilot-a", Internal: true,
		Labels: map[string]string{ManagedLabel: "true", InstanceLabel: "a"},
		IPAM:   []docker.IPAMPool{{Subnet: "172.20.0.0/16", Gateway: "172.20.0.1"}}}
	// a et b actifs (b avant a dans la plage), c arrêtée : absente de l'inspection.
	eng.netInfo = map[string]docker.NetworkInfo{"laboxpilot-a": {NetworkSpec: spec, Members: []docker.NetworkMember{
		{Name: "laboxpilot-a", IPv4: "172.20.0.10"}, {Name: "laboxpilot-b", IPv4: "172.20.0.3"}}}}
	eng.calls, eng.netSpecs = nil, nil
	n, err := m.SetInternet(ctx, "laboxpilot-a", true)
	if err != nil || !n.Internet || n.Instance != "a" {
		t.Fatalf("%+v %v", n, err)
	}
	want := []string{
		"disc laboxpilot-a laboxpilot-b", "disc laboxpilot-a laboxpilot-a", "disc laboxpilot-a laboxpilot-c",
		"net-laboxpilot-a", "net+laboxpilot-a",
		"conn laboxpilot-a laboxpilot-b", "conn laboxpilot-a laboxpilot-a", "conn laboxpilot-a laboxpilot-c",
	}
	if !slices.Equal(eng.calls, want) {
		t.Fatalf("appels :\n%v\nattendu :\n%v", eng.calls, want)
	}
	if s := eng.netSpecs[0]; s.Internal || s.IPAM[0].Subnet != "172.20.0.0/16" || s.Labels[InstanceLabel] != "a" {
		t.Fatalf("réseau recréé : %+v", s)
	}
	// Déjà dans l'état demandé : rien n'est fait.
	eng.calls = nil
	if n, err := m.SetInternet(ctx, "laboxpilot-a", false); err != nil || n.Internet || len(eng.calls) != 0 {
		t.Fatalf("%+v %v %v", n, err, eng.calls)
	}
	// Échec de la recréation : le réseau d'origine est remis et les conteneurs rattachés.
	eng.calls, eng.netSpecs = nil, nil
	eng.netErr = errors.New("refus")
	if _, err := m.SetInternet(ctx, "laboxpilot-a", true); err == nil {
		t.Fatal("erreur attendue")
	}
	if len(eng.netSpecs) != 1 || !eng.netSpecs[0].Internal || !slices.Contains(eng.calls, "conn laboxpilot-a laboxpilot-c") {
		t.Fatalf("restauration : %+v %v", eng.netSpecs, eng.calls)
	}
	// Réseau inconnu ou non géré.
	if _, err := m.SetInternet(ctx, "bridge", true); !errors.Is(err, ErrInvalid) {
		t.Fatalf("inconnu : %v", err)
	}
	eng.netInfo["autre"] = docker.NetworkInfo{NetworkSpec: docker.NetworkSpec{Name: "autre", Internal: true}}
	if _, err := m.SetInternet(ctx, "autre", true); !errors.Is(err, ErrInvalid) {
		t.Fatalf("non géré : %v", err)
	}
}

func TestSetForward(t *testing.T) {
	ctx := context.Background()
	eng := &fakeEngine{}
	m, _ := Open(t.TempDir(), eng, images)
	if _, err := m.Create(ctx, "edge", "debian", Options{}); err != nil {
		t.Fatal(err)
	}
	// Autorisation : recréation avec sysctl et capacités réseau.
	eng.calls = nil
	inst, recreated, err := m.SetForward(ctx, "edge", true)
	if err != nil || !recreated || !inst.Forward {
		t.Fatalf("SetForward(true) = %+v %v %v", inst, recreated, err)
	}
	s := eng.specs["laboxpilot-edge"]
	if !slices.Equal(s.CapAdd, ForwardCaps) || s.Sysctls["net.ipv4.ip_forward"] != "1" || s.User != "agent" {
		t.Fatalf("spec = %+v", s)
	}
	if !slices.Contains(eng.calls, "ctr+laboxpilot-edge") || !slices.Contains(eng.calls, "start laboxpilot-edge") {
		t.Fatalf("appels = %v", eng.calls)
	}
	c := inst.Compose()
	if !strings.Contains(c, "net.ipv4.ip_forward: \"1\"") || !strings.Contains(c, "NET_ADMIN") {
		t.Fatalf("compose :\n%s", c)
	}
	// Sans changement : rien n'est recréé.
	eng.calls = nil
	if _, recreated, err := m.SetForward(ctx, "edge", true); err != nil || recreated || len(eng.calls) != 0 {
		t.Fatalf("idempotence : %v %v %v", recreated, err, eng.calls)
	}
	// Avec root : les deux jeux de capacités.
	if _, _, err := m.SetRoot(ctx, "edge", true); err != nil {
		t.Fatal(err)
	}
	if s := eng.specs["laboxpilot-edge"]; !slices.Equal(s.CapAdd, append(slices.Clone(RootCaps), ForwardCaps...)) {
		t.Fatalf("spec root+forward = %+v", s)
	}
	// Retrait : recréation sans sysctl ni NET_ADMIN.
	inst, recreated, err = m.SetForward(ctx, "edge", false)
	if err != nil || !recreated || inst.Forward {
		t.Fatalf("SetForward(false) = %+v %v %v", inst, recreated, err)
	}
	if s := eng.specs["laboxpilot-edge"]; len(s.Sysctls) != 0 || slices.Contains(s.CapAdd, "NET_ADMIN") {
		t.Fatalf("spec après retrait = %+v", s)
	}
	if got, _ := m.Get("edge"); got.Forward {
		t.Fatalf("non persisté : %+v", got)
	}
	if _, _, err := m.SetForward(ctx, "absente", true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestSharedNetworks(t *testing.T) {
	eng := &fakeEngine{}
	m, _ := Open(t.TempDir(), eng, images)
	ctx := context.Background()
	for _, bad := range []SharedNetworkOptions{{Name: "Bad"}, {Name: ""}, {Name: "ok", Subnet: "10.0.0.1/24"},
		{Name: "ok", Subnet: "10.0.0.0/30"}, {Name: "ok", Subnet: "fd00::/64"}, {Name: "ok", Subnet: "x"}} {
		if _, err := m.CreateSharedNetwork(ctx, bad); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%+v : %v", bad, err)
		}
	}
	n, err := m.CreateSharedNetwork(ctx, SharedNetworkOptions{Name: "back", Subnet: "10.20.0.0/24", Owner: "u1"})
	if err != nil || n.Name != "lbpnet-back" || n.Internet || !n.Shared || n.Subnet != "10.20.0.0/24" {
		t.Fatalf("%+v %v", n, err)
	}
	s := eng.netSpecs[len(eng.netSpecs)-1]
	if !s.Internal || s.Labels[OwnerLabel] != "u1" || s.Labels[InstanceLabel] != "" || s.IPAM[0].Gateway != "10.20.0.1" {
		t.Fatalf("spec : %+v", s)
	}
	// Toujours interne : pas d'accès Internet sur un réseau partagé.
	eng.netInfo = map[string]docker.NetworkInfo{"lbpnet-back": {NetworkSpec: s}}
	if _, err := m.SetInternet(ctx, "lbpnet-back", true); !errors.Is(err, ErrInvalid) {
		t.Fatalf("internet partagé : %v", err)
	}
	// Déjà existant.
	eng.networks = []docker.Network{{Name: "lbpnet-back", Labels: s.Labels, Internal: true, Subnet: "10.20.0.0/24"}}
	if _, err := m.CreateSharedNetwork(ctx, SharedNetworkOptions{Name: "back"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("doublon : %v", err)
	}
	nets, _ := m.ManagedNetworks(ctx)
	if len(nets) != 1 || !nets[0].Shared || nets[0].Owner != "u1" || nets[0].Subnet != "10.20.0.0/24" {
		t.Fatalf("liste : %+v", nets)
	}
	// Suppression refusée tant qu'une instance y est branchée.
	m.Create(ctx, "a", "debian", Options{})
	if _, err := m.SetNetworks(ctx, "a", []string{"lbpnet-back"}); err != nil {
		t.Fatal(err)
	}
	eng.netInfo = map[string]docker.NetworkInfo{"lbpnet-back": {NetworkSpec: s},
		"laboxpilot-a": {NetworkSpec: docker.NetworkSpec{Name: "laboxpilot-a", Labels: map[string]string{ManagedLabel: "true", InstanceLabel: "a"}}}}
	if err := m.RemoveSharedNetwork(ctx, "lbpnet-back"); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "a") {
		t.Fatalf("utilisé : %v", err)
	}
	if err := m.RemoveSharedNetwork(ctx, "laboxpilot-a"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("réseau propre : %v", err)
	}
	m.SetNetworks(ctx, "a", nil)
	eng.calls = nil
	if err := m.RemoveSharedNetwork(ctx, "lbpnet-back"); err != nil || !slices.Equal(eng.calls, []string{"net-lbpnet-back"}) {
		t.Fatalf("suppression : %v %v", err, eng.calls)
	}
}

func TestSetDescription(t *testing.T) {
	ctx := context.Background()
	eng := &fakeEngine{}
	m, _ := Open(t.TempDir(), eng, images)
	if _, err := m.Create(ctx, "dev", "debian", Options{Description: "avant"}); err != nil {
		t.Fatal(err)
	}
	eng.calls = nil
	inst, err := m.SetDescription("dev", "  serveur web de test  ")
	if err != nil || inst.Description != "serveur web de test" || len(eng.calls) != 0 {
		t.Fatalf("SetDescription = %+v %v %v", inst, err, eng.calls)
	}
	if got, _ := m.Get("dev"); got.Description != "serveur web de test" {
		t.Fatalf("non persisté : %+v", got)
	}
	if _, err := m.SetDescription("dev", strings.Repeat("é", MaxDescription+1)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("trop longue : %v", err)
	}
	if inst, err := m.SetDescription("dev", ""); err != nil || inst.Description != "" {
		t.Fatalf("vidage : %+v %v", inst, err)
	}
	if _, err := m.SetDescription("absente", "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestSetServices(t *testing.T) {
	ctx := context.Background()
	eng := &fakeEngine{}
	m, _ := Open(t.TempDir(), eng, images)
	if _, err := m.Create(ctx, "svc", "debian", Options{}); err != nil {
		t.Fatal(err)
	}
	// Activation sans accès root : capacités root et lbp-boot, commandes root toujours refusées.
	inst, recreated, err := m.SetServices(ctx, "svc", true)
	if err != nil || !recreated || !inst.Services() || !inst.RootCaps || inst.Root {
		t.Fatalf("SetServices(true) = %+v %v %v", inst, recreated, err)
	}
	if s := eng.specs["laboxpilot-svc"]; s.User != RootUser || !slices.Equal(s.Cmd, BootCmd) || !slices.Equal(s.CapAdd, RootCaps) {
		t.Fatalf("spec = %+v", s)
	}
	eng.calls = nil
	if _, recreated, err := m.SetServices(ctx, "svc", true); err != nil || recreated || len(eng.calls) != 0 {
		t.Fatalf("idempotence : %v %v %v", recreated, err, eng.calls)
	}
	// Coupure : attente en agent, capacités gardées (paquets installés en root).
	inst, recreated, err = m.SetServices(ctx, "svc", false)
	if err != nil || !recreated || inst.Services() || !inst.NoBoot || !inst.RootCaps {
		t.Fatalf("SetServices(false) = %+v %v %v", inst, recreated, err)
	}
	if s := eng.specs["laboxpilot-svc"]; s.User != User || !slices.Equal(s.Cmd, IdleCmd) || !slices.Equal(s.CapAdd, RootCaps) {
		t.Fatalf("spec sans services = %+v", s)
	}
	// Root ensuite : pas de recréation (capacités déjà là), services toujours coupés.
	eng.calls = nil
	if inst, recreated, err := m.SetRoot(ctx, "svc", true); err != nil || recreated || inst.Services() {
		t.Fatalf("SetRoot = %+v %v %v", inst, recreated, err)
	}
	if got, _ := m.Get("svc"); !got.NoBoot {
		t.Fatalf("non persisté : %+v", got)
	}
	if _, _, err := m.SetServices(ctx, "absente", true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}
