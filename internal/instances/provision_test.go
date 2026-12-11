package instances

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vLab-BZH/laboxpilot/internal/docker"
)

func probe(osrel string, has ...string) string {
	return osrel + "\n@@\n" + strings.Join(has, "\n") + "\n"
}

const (
	ubuntuRel = "PRETTY_NAME=\"Ubuntu 24.04.1 LTS\"\nNAME=\"Ubuntu\"\nID=ubuntu\nID_LIKE=debian\n"
	debianRel = "PRETTY_NAME=\"Debian GNU/Linux 13 (trixie)\"\nID=debian\n"
	rockyRel  = "ID=\"rocky\"\nID_LIKE=\"rhel centos fedora\"\nPRETTY_NAME=\"Rocky Linux 9.4\"\n"
	suseRel   = "ID=\"opensuse-leap\"\nID_LIKE=\"suse opensuse\"\n"
	archRel   = "ID=arch\n"
	alpineRel = "ID=alpine\nPRETTY_NAME=\"Alpine Linux v3.20\"\n"
)

func TestPlanFor(t *testing.T) {
	p := planFor(probe(ubuntuRel), false)
	if !p.Supported || p.Installed || p.Family != "debian" || p.Distro != "ubuntu" || p.Pretty != "Ubuntu 24.04.1 LTS" {
		t.Fatalf("ubuntu = %+v", p)
	}
	want := []string{"apt-get update", "DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends python3",
		"dpkg-divert --local --rename --divert /usr/bin/systemctl.systemd --add /usr/bin/systemctl",
		"mkdir -p /etc/systemd/system/multi-user.target.wants /usr/local/sbin"}
	if !slices.Equal(p.Commands, want) || len(p.Files) != 2 {
		t.Fatalf("ubuntu commandes = %q fichiers = %+v", p.Commands, p.Files)
	}
	if !strings.Contains(p.Dockerfile, "ADD --chmod=755 --checksum=sha256:"+SystemctlSHA256) || !strings.Contains(p.Dockerfile, "COPY --chmod=755 common/lbp-boot") {
		t.Fatalf("Dockerfile = %s", p.Dockerfile)
	}
	// python3 déjà là : pas de paquets.
	if p := planFor(probe(ubuntuRel, "python3"), true); slices.ContainsFunc(p.Commands, func(c string) bool { return strings.Contains(c, "apt-get") }) {
		t.Fatalf("python3 présent : %q", p.Commands)
	}
	// Tout est là : rien à faire.
	if p := planFor(probe(debianRel, "python3", "systemctl", "systemctl-file", "lbp-boot"), true); !p.Installed || len(p.Commands) != 0 || len(p.Files) != 0 {
		t.Fatalf("debian installée = %+v", p)
	}
	// Seul lbp-boot manque.
	if p := planFor(probe(debianRel, "python3", "systemctl", "systemctl-file"), true); p.Installed || len(p.Files) != 1 || p.Files[0].Path != BootPath ||
		slices.ContainsFunc(p.Commands, func(c string) bool { return strings.Contains(c, "dpkg-divert") }) {
		t.Fatalf("lbp-boot seul = %+v", p)
	}
	if p := planFor(probe(rockyRel, "dnf", "systemctl-file"), false); p.Family != "rhel" || p.Commands[0] != "dnf install -y python3" || !strings.Contains(p.Commands[1], "mv /usr/bin/systemctl /usr/bin/systemctl.systemd") {
		t.Fatalf("rocky = %+v", p)
	}
	if p := planFor(probe("ID=centos\nID_LIKE=\"rhel fedora\"\n"), false); p.Commands[0] != "yum install -y python3" {
		t.Fatalf("centos sans dnf = %q", p.Commands)
	}
	if p := planFor(probe(suseRel), false); p.Family != "suse" || p.Commands[0] != "zypper --non-interactive install python3" {
		t.Fatalf("suse = %+v", p)
	}
	if p := planFor(probe(archRel), false); p.Family != "arch" || p.Commands[0] != "pacman -Sy --noconfirm python" {
		t.Fatalf("arch = %+v", p)
	}
	if p := planFor(probe(alpineRel), false); p.Supported || !strings.Contains(p.Reason, "OpenRC") {
		t.Fatalf("alpine = %+v", p)
	}
	if p := planFor(probe("ID=gentoo\n"), false); p.Supported || p.Reason == "" {
		t.Fatalf("gentoo = %+v", p)
	}
}

// lbp-boot embarqué = celui des images.
func TestEmbeddedBoot(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "images", "common", "lbp-boot"))
	if errors.Is(err, os.ErrNotExist) {
		t.Skip("images/ absent (build Docker du serveur) : comparaison faite dans le dépôt complet")
	}
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(b, lbpBoot) {
		t.Fatal("internal/instances/boot/lbp-boot diffère de images/common/lbp-boot")
	}
}

type fakeRunner struct {
	probe  string
	execs  []string // utilisateur : commande
	files  map[string][]byte
	failOn string // commande qui échoue
	putErr error
}

func (f *fakeRunner) Exec(_ context.Context, name string, o docker.ExecOpts) (*docker.ExecResult, error) {
	cmd := o.Cmd[len(o.Cmd)-1]
	if cmd == probeScript {
		return &docker.ExecResult{Stdout: f.probe}, nil
	}
	f.execs = append(f.execs, o.User+": "+cmd)
	if f.failOn != "" && strings.Contains(cmd, f.failOn) {
		return &docker.ExecResult{ExitCode: 100, Stderr: "E: Unable to locate package"}, nil
	}
	return &docker.ExecResult{}, nil
}

func (f *fakeRunner) PutFile(_ context.Context, name, file string, data []byte, mode int64, uid, gid int) error {
	if f.putErr != nil {
		return f.putErr
	}
	if f.files == nil {
		f.files = map[string][]byte{}
	}
	f.files[file] = data
	return nil
}

func fakeSystemctl(t *testing.T) {
	data := []byte("#! /usr/bin/python3\n# Guido U. Draheim\n")
	oldFetch, oldSum := fetchSystemctl, systemctlSum
	fetchSystemctl = func(context.Context) ([]byte, error) { return data, nil }
	systemctlSum = sha(data)
	t.Cleanup(func() { fetchSystemctl, systemctlSum = oldFetch, oldSum })
}

func TestSetServicesInstalls(t *testing.T) {
	fakeSystemctl(t)
	ctx := context.Background()
	eng := &fakeEngine{}
	m, _ := Open(t.TempDir(), eng, images)
	cache := t.TempDir()
	run := &fakeRunner{probe: probe(ubuntuRel)}
	m.SetRunner(run, cache)
	if _, err := m.Create(ctx, "u", "ubuntu", Options{}); err != nil {
		t.Fatal(err)
	}
	p, err := m.ServicesPlan(ctx, "u")
	if err != nil || p.Installed || len(p.Commands) != 4 {
		t.Fatalf("plan = %+v %v", p, err)
	}
	eng.calls = nil
	inst, recreated, err := m.SetServices(ctx, "u", true)
	if err != nil || !recreated || !inst.Services() || inst.Root {
		t.Fatalf("SetServices = %+v %v %v", inst, recreated, err)
	}
	// Commandes en root, dans l'ordre, puis vérification.
	if len(run.execs) != 5 || !strings.HasPrefix(run.execs[0], "root: apt-get update") || !strings.Contains(run.execs[4], "--version") {
		t.Fatalf("exec = %q", run.execs)
	}
	if !bytes.Equal(run.files[BootPath], lbpBoot) || !strings.Contains(string(run.files[SystemctlPath]), "Draheim") {
		t.Fatalf("fichiers = %v", run.files)
	}
	// Deux recréations (capacités root, puis lbp-boot), deux snapshots ; le second porte le label.
	commits := 0
	for _, c := range eng.calls {
		if strings.HasPrefix(c, "commit ") {
			commits++
		}
	}
	if commits != 2 {
		t.Fatalf("appels = %q", eng.calls)
	}
	last := eng.imgs[len(eng.imgs)-1]
	if !strings.Contains(last.Labels[SystemctlLabel], SystemctlVersion) || eng.imgs[0].Labels[SystemctlLabel] != "" {
		t.Fatalf("labels = %v / %v", eng.imgs[0].Labels, last.Labels)
	}
	if s := eng.specs["laboxpilot-u"]; s.User != RootUser || !slices.Equal(s.Cmd, BootCmd) {
		t.Fatalf("spec = %+v", s)
	}
	// Cache : pas de second téléchargement.
	if _, err := os.Stat(filepath.Join(cache, "systemctl3-"+SystemctlVersion+".py")); err != nil {
		t.Fatal(err)
	}
}

func TestSetServicesInstallFails(t *testing.T) {
	fakeSystemctl(t)
	ctx := context.Background()
	eng := &fakeEngine{}
	m, _ := Open(t.TempDir(), eng, images)
	run := &fakeRunner{probe: probe(ubuntuRel), failOn: "apt-get install"}
	m.SetRunner(run, "")
	if _, err := m.Create(ctx, "u", "ubuntu", Options{}); err != nil {
		t.Fatal(err)
	}
	inst, recreated, err := m.SetServices(ctx, "u", true)
	if err == nil || !strings.Contains(err.Error(), "Unable to locate package") || !recreated {
		t.Fatalf("err = %v recreated = %v", err, recreated)
	}
	// État cohérent : capacités root données, systemctl coupé, conteneur en agent.
	if inst.Services() || !inst.RootCaps || !inst.NoBoot {
		t.Fatalf("inst = %+v", inst)
	}
	if got, _ := m.Get("u"); got.Services() || !got.RootCaps {
		t.Fatalf("persisté = %+v", got)
	}
	if s := eng.specs["laboxpilot-u"]; s.User != User || !slices.Equal(s.Cmd, IdleCmd) {
		t.Fatalf("spec = %+v", s)
	}
}

func TestSetServicesUnsupported(t *testing.T) {
	ctx := context.Background()
	eng := &fakeEngine{}
	m, _ := Open(t.TempDir(), eng, images)
	m.SetRunner(&fakeRunner{probe: probe(alpineRel)}, "")
	if _, err := m.Create(ctx, "a", "debian", Options{}); err != nil {
		t.Fatal(err)
	}
	eng.calls = nil
	if _, _, err := m.SetServices(ctx, "a", true); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "OpenRC") {
		t.Fatalf("err = %v", err)
	}
	if len(eng.calls) != 0 {
		t.Fatalf("rien ne doit bouger : %q", eng.calls)
	}
}

// Déjà installé (image récente) : une seule recréation, aucune commande.
func TestSetServicesAlreadyInstalled(t *testing.T) {
	ctx := context.Background()
	eng := &fakeEngine{}
	m, _ := Open(t.TempDir(), eng, images)
	run := &fakeRunner{probe: probe(debianRel, "python3", "systemctl", "systemctl-file", "lbp-boot")}
	m.SetRunner(run, "")
	if _, err := m.Create(ctx, "d", "debian", Options{}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.SetServices(ctx, "d", true); err != nil || len(run.execs) != 0 || len(run.files) != 0 {
		t.Fatalf("err = %v exec = %q", err, run.execs)
	}
}

func TestPrefetchSystemctl(t *testing.T) {
	fakeSystemctl(t)
	m, _ := Open(t.TempDir(), &fakeEngine{}, images)
	cache := t.TempDir()
	m.SetRunner(&fakeRunner{}, cache)
	if err := m.PrefetchSystemctl(context.Background()); err != nil {
		t.Fatal(err)
	}
	// Ensuite, plus de téléchargement : le cache suffit.
	fetchSystemctl = func(context.Context) ([]byte, error) { return nil, errors.New("pas de réseau") }
	if _, err := m.systemctlScript(context.Background()); err != nil {
		t.Fatalf("cache non utilisé : %v", err)
	}
}

func TestSystemctlStatus(t *testing.T) {
	fakeSystemctl(t)
	old := latestSystemctl
	latestSystemctl = func(context.Context) (string, error) { return "1.7.2000", nil }
	t.Cleanup(func() { latestSystemctl = old })
	m, _ := Open(t.TempDir(), &fakeEngine{}, images)
	cache := t.TempDir()
	m.SetRunner(&fakeRunner{}, cache)
	if st := m.SystemctlStatus(); st.Cached || st.Valid {
		t.Fatalf("avant récupération : %+v", st)
	}
	st := m.CheckSystemctl(context.Background())
	if !st.Cached || !st.Valid || st.Latest != "1.7.2000" || st.Checked.IsZero() {
		t.Fatalf("après vérification : %+v", st)
	}
	// Fichier abîmé : signalé, puis réparé par la vérification.
	if err := os.WriteFile(st.File, []byte("abîmé"), 0o600); err != nil {
		t.Fatal(err)
	}
	if st := m.SystemctlStatus(); !st.Cached || st.Valid {
		t.Fatalf("fichier abîmé : %+v", st)
	}
	if st := m.CheckSystemctl(context.Background()); !st.Valid {
		t.Fatalf("non réparé : %+v", st)
	}
}
