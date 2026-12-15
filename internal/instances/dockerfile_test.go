package instances

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vLab-BZH/laboxpilot/internal/docker"
)

const testProbe = `PRETTY_NAME="Ubuntu 24.04.1 LTS"
ID=ubuntu
ID_LIKE=debian
VERSION_ID="24.04"
VERSION_CODENAME=noble
@@manual
bash
coreutils
libc6
nginx
python3
tmux
@@dpkg
ii |bash|required|5.2
ii |libc6|optional|2.39
ii |nginx|optional|1.24.0-2ubuntu7
ii |nginx-common|optional|1.24.0-2ubuntu7
ii |python3|optional|3.12.3
ii |tmux|optional|3.4-1
@@history
@present
Commandline: apt-get install -y --no-install-recommends bash coreutils python3
Install: python3:amd64 (3.12.3), libpython3:amd64 (3.12.3, automatic)
Commandline: apt install nginx tmux
Install: nginx:amd64 (1.24.0-2ubuntu7), nginx-common:amd64 (1.24.0-2ubuntu7, automatic), tmux:amd64 (3.4-1)
@@wants
/etc/systemd/system/multi-user.target.wants/nginx.service|nginx-common
/etc/systemd/system/timers.target.wants/apt-daily.timer|apt
/etc/systemd/system/multi-user.target.wants/app.service|
@@passwd
root:x:0:0:root:/root:/bin/bash
agent:x:1000:1000::/home/agent:/bin/bash
bob:x:1001:1001::/home/bob:/bin/sh
nobody:x:65534:65534:nobody:/nonexistent:/usr/sbin/nologin
@@tools
systemctl
lbp-boot
`

func TestRenderDockerfileLive(t *testing.T) {
	var files strings.Builder
	files.WriteString("M /etc/nginx/nginx.conf\nF /etc/systemd/system/app.service\nU /etc/app.key\nL /etc/nginx/sites-enabled/app -> /etc/nginx/sites-available/app\n")
	for i := 0; i < 12; i++ {
		files.WriteString("F /usr/local/lib/python3.12/dist-packages/x/f" + string(rune('a'+i)) + ".py\n")
	}
	in := dfInput{
		Inst:   Instance{Name: "web01", Distro: "ubuntu", RootCaps: true, Ports: []Port{{Host: 8081, Container: 80, Proto: "tcp"}, {Host: 5353, Container: 53, Proto: "udp"}}},
		Labels: map[string]string{PackagesLabel: "bash coreutils python3", SystemctlLabel: SystemctlName},
		Live:   true, Probe: testProbe, Files: files.String(), Deleted: []string{"/etc/motd"},
		Now: time.Date(2026, 12, 15, 11, 0, 0, 0, time.UTC),
	}
	d := renderDockerfile(in).Dockerfile
	for _, want := range []string{
		"FROM ubuntu:24.04\n",
		"(userdel -r ubuntu 2>/dev/null || true)",
		"      bash coreutils python3 \\\n",
		"#   historique : apt install nginx tmux\n",
		"      nginx tmux \\\n",
		"nginx=1.24.0-2ubuntu7",
		"RUN useradd --create-home --uid 1001 --shell /bin/sh bob\n",
		"RUN systemctl enable nginx.service\n",
		"# RUN systemctl enable app.service\n",
		"# COPY etc/nginx/nginx.conf /etc/nginx/nginx.conf    (configuration de paquet modifiée)\n",
		"# COPY etc/app.key /etc/app.key    (illisible en agent)\n",
		"# RUN ln -sfn /etc/nginx/sites-available/app /etc/nginx/sites-enabled/app\n",
		"# COPY usr/local/lib/python3.12/ /usr/local/lib/python3.12/    (12 fichiers)\n",
		"# RUN rm -rf /etc/motd\n",
		`laboxpilot.packages="bash coreutils python3 nginx tmux"`,
		"EXPOSE 80 53/udp\n",
		"USER root\nWORKDIR /work\nCMD [\"/usr/local/sbin/lbp-boot\"]\n",
		`COPY --chmod=755 <<"LBP_BOOT" /usr/local/sbin/lbp-boot`,
	} {
		if !strings.Contains(d, want) {
			t.Errorf("absent : %q\n%s", want, d)
		}
	}
	for _, bad := range []string{"apt-daily", "libc6", "nobody", "uid 1000 --shell /bin/bash bob"} {
		if strings.Contains(d, bad) {
			t.Errorf("présent à tort : %q", bad)
		}
	}
}

func TestRenderDockerfileStopped(t *testing.T) {
	r := renderDockerfile(dfInput{Inst: Instance{Name: "db01", Distro: "debian"}, Labels: map[string]string{PackagesLabel: "bash curl"}, Now: time.Now()})
	if r.Live || len(r.Notes) == 0 {
		t.Fatalf("arrêtée : %+v", r)
	}
	for _, want := range []string{"FROM debian:trixie-slim\n", "bash curl", "USER agent\n", `CMD ["sleep", "infinity"]`} {
		if !strings.Contains(r.Dockerfile, want) {
			t.Errorf("absent : %q\n%s", want, r.Dockerfile)
		}
	}
	if strings.Contains(r.Dockerfile, "systemctl") || strings.Contains(r.Dockerfile, "Paquets ajoutés") {
		t.Errorf("sans systemctl ni inspection attendus :\n%s", r.Dockerfile)
	}
}

// L'image amont devinée quand l'instance est arrêtée doit suivre images/*/Dockerfile.
func TestUpstreamImages(t *testing.T) {
	for distro, img := range UpstreamImages {
		b, err := os.ReadFile(filepath.Join("..", "..", "images", distro, "Dockerfile"))
		if os.IsNotExist(err) {
			t.Skip("images/ absent (build Docker : seuls cmd et internal sont copiés)")
		}
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), "\nFROM "+img+"\n") {
			t.Errorf("images/%s/Dockerfile : FROM %s attendu", distro, img)
		}
	}
}

type fakeDiffRunner struct {
	fakeRunner
	changes []docker.Change
	args    []string
}

func (f *fakeDiffRunner) Changes(context.Context, string) ([]docker.Change, error) {
	return f.changes, nil
}
func (f *fakeDiffRunner) Exec(_ context.Context, _ string, o docker.ExecOpts) (*docker.ExecResult, error) {
	if o.User != User {
		return nil, nil
	}
	if o.Cmd[2] == dfProbe {
		return &docker.ExecResult{Stdout: testProbe}, nil
	}
	f.args = o.Cmd[4:]
	return &docker.ExecResult{Stdout: "F /etc/app.conf\n"}, nil
}

func TestManagerDockerfile(t *testing.T) {
	eng := &fakeEngine{}
	m, err := Open(t.TempDir(), eng, images)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Create(context.Background(), "web01", "ubuntu", Options{}); err != nil {
		t.Fatal(err)
	}
	r := &fakeDiffRunner{changes: []docker.Change{
		{Path: "/etc/app.conf", Kind: 1}, {Path: "/etc/ld.so.cache", Kind: 0}, {Path: "/var/log/x", Kind: 1},
		{Path: "/etc/motd", Kind: 2}, {Path: "/usr/local/sbin/lbp-boot", Kind: 1}}}
	m.SetRunner(r, t.TempDir())
	d, err := m.Dockerfile(context.Background(), "web01")
	if err != nil {
		t.Fatal(err)
	}
	if !d.Live || strings.Join(r.args, " ") != "/etc/app.conf" {
		t.Fatalf("live %v, chemins classés %q", d.Live, r.args)
	}
	if !strings.Contains(d.Dockerfile, "# COPY etc/app.conf /etc/app.conf\n") || !strings.Contains(d.Dockerfile, "# RUN rm -rf /etc/motd\n") {
		t.Errorf("fichiers :\n%s", d.Dockerfile)
	}
	if _, err := m.Dockerfile(context.Background(), "absente"); err == nil {
		t.Error("instance absente acceptée")
	}
}
