package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"gitea.vlab.bzh/vLab-BZH/vBlogLib/auth"
	"github.com/vLab-BZH/laboxpilot/internal/audit"
	"github.com/vLab-BZH/laboxpilot/internal/docker"
	"github.com/vLab-BZH/laboxpilot/internal/instances"
	"github.com/vLab-BZH/laboxpilot/internal/recordings"
	"github.com/vLab-BZH/laboxpilot/internal/tokens"
)

// fakeEngine simule Docker : un conteneur existe, démarré ou non.
type fakeEngine struct {
	mu      sync.Mutex
	running map[string]bool
	images  []docker.Image
	nets    []docker.NetworkSpec // réseaux partagés créés
}

func (f *fakeEngine) CreateNetwork(_ context.Context, s docker.NetworkSpec) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if strings.HasPrefix(s.Name, "lbpnet-") {
		f.nets = append(f.nets, s)
	}
	return nil
}
func (f *fakeEngine) InspectNetwork(_ context.Context, n string) (docker.NetworkInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.nets {
		if s.Name == n {
			return docker.NetworkInfo{NetworkSpec: s}, nil
		}
	}
	return docker.NetworkInfo{NetworkSpec: docker.NetworkSpec{Name: n, Internal: true,
		Labels: map[string]string{"laboxpilot.managed": "true", "laboxpilot.instance": strings.TrimPrefix(n, "laboxpilot-")}}}, nil
}
func (f *fakeEngine) RemoveNetwork(_ context.Context, n string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nets = slices.DeleteFunc(f.nets, func(s docker.NetworkSpec) bool { return s.Name == n })
	return nil
}
func (f *fakeEngine) RemoveVolume(context.Context, string) error { return nil }
func (f *fakeEngine) CreateContainer(_ context.Context, name string, _ docker.Spec) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.running[name] = false
	return name, nil
}
func (f *fakeEngine) StartContainer(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.running[name] = true
	return nil
}
func (f *fakeEngine) StopContainer(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.running[name] = false
	return nil
}
func (f *fakeEngine) RemoveContainer(_ context.Context, name string, _ bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.running, name)
	return nil
}
func (f *fakeEngine) ListContainers(context.Context, string, string) ([]docker.Container, error) {
	return nil, nil
}
func (f *fakeEngine) ListVolumes(context.Context, string) ([]string, error) {
	return []string{"laboxpilot-ancienne-work", "laboxpilot-web-work", "laboxpilot-data", "autre-work"}, nil
}
func (f *fakeEngine) ListNetworks(context.Context, string, string) ([]docker.Network, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []docker.Network{{Name: "laboxpilot-partage", Labels: map[string]string{"laboxpilot.managed": "true"}}}
	for c := range f.running {
		n := strings.TrimPrefix(c, "laboxpilot-")
		out = append(out, docker.Network{Name: c, Labels: map[string]string{"laboxpilot.managed": "true", "laboxpilot.instance": n}})
	}
	for _, s := range f.nets {
		out = append(out, docker.Network{Name: s.Name, Labels: s.Labels, Internal: s.Internal})
	}
	return out, nil
}
func (f *fakeEngine) ConnectNetwork(context.Context, string, string) error    { return nil }
func (f *fakeEngine) DisconnectNetwork(context.Context, string, string) error { return nil }
func (f *fakeEngine) Inspect(_ context.Context, name string) (docker.Info, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	up, ok := f.running[name]
	if !ok {
		return docker.Info{}, &docker.Error{Status: 404, Message: "absent"}
	}
	if up {
		return docker.Info{Running: true, Status: "running"}, nil
	}
	return docker.Info{Status: "exited"}, nil
}

// memServer évite d'ouvrir un port : les requêtes appellent le gestionnaire en mémoire.
type memServer struct {
	URL string
	h   http.Handler
}

type memTransport struct{ h http.Handler }

func (m memTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	r.RemoteAddr = "192.0.2.1:1234"
	m.h.ServeHTTP(rec, r)
	return rec.Result(), nil
}

// client est un navigateur minimal : un cookie de session par utilisateur.
type client struct {
	t   *testing.T
	url string
	c   *http.Client
}

var handlers = map[string]http.Handler{}

func newClient(t *testing.T, url string) *client {
	jar, _ := cookiejar.New(nil)
	return &client{t: t, url: url, c: &http.Client{Jar: jar, Transport: memTransport{handlers[url]}}}
}

func (c *client) do(method, path string, body any, hdr ...string) (int, []byte) {
	c.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, c.url+path, rd)
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := c.c.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out
}

func (c *client) want(code int, method, path string, body any) []byte {
	c.t.Helper()
	got, out := c.do(method, path, body)
	if got != code {
		c.t.Fatalf("%s %s : %d, attendu %d (%s)", method, path, got, code, out)
	}
	return out
}

func setup(t *testing.T) (*memServer, *Server) {
	t.Helper()
	dir := t.TempDir()
	eng := &fakeEngine{running: map[string]bool{}}
	mgr, err := instances.Open(dir, eng, map[string]string{"debian": "img:debian"})
	if err != nil {
		t.Fatal(err)
	}
	tk, err := tokens.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	accounts, err := auth.OpenAccounts(dir)
	if err != nil {
		t.Fatal(err)
	}
	af := filepath.Join(dir, "audit", "audit.jsonl")
	al, err := audit.Open(af)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { al.Close() })
	secret, _ := auth.LoadSecret("", dir)
	a := auth.New(&auth.Auth{Accounts: accounts, Sessions: auth.NewSessions(secret, 0, false), Local: true,
		Registration: func() string { return "closed" }})
	recs, err := recordings.Open(filepath.Join(dir, "recordings"))
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Instances: mgr, Tokens: tk, Audit: al, AuditFile: af, Auth: a, Accounts: accounts,
		Mode: "local", Version: "test", PublicURL: "http://x", Registration: "closed",
		Recordings: recs, OpenTTY: func(context.Context, string, docker.TTYOpts) (Terminal, error) { return newFakeTerm(), nil }}
	ts := &memServer{URL: "http://" + t.Name() + ".test", h: s.Handler()}
	handlers[ts.URL] = ts.h
	return ts, s
}

func login(t *testing.T, url, user, pw string) *client {
	c := newClient(t, url)
	c.want(200, "POST", "/auth/local/login", map[string]string{"username": user, "password": pw})
	return c
}

func TestParcoursComplet(t *testing.T) {
	ts, _ := setup(t)
	anon := newClient(t, ts.URL)

	var me meResponse
	json.Unmarshal(anon.want(200, "GET", "/api/me", nil), &me)
	if !me.Setup || me.User != nil || len(me.Distros) != 1 {
		t.Fatalf("/api/me sans session : %+v", me)
	}
	anon.want(401, "GET", "/api/instances", nil)
	anon.want(401, "GET", "/api/tokens", nil)
	anon.want(401, "GET", "/api/audit", nil)

	// Premier compte : administrateur, même inscriptions fermées.
	admin := newClient(t, ts.URL)
	admin.want(201, "POST", "/auth/local/register", map[string]string{"username": "alice", "name": "Alice", "password": "motdepasse-alice"})
	me = meResponse{}
	json.Unmarshal(admin.want(200, "GET", "/api/me", nil), &me)
	if me.User == nil || !me.Admin || me.Setup {
		t.Fatalf("/api/me admin : %+v", me)
	}

	admin.want(201, "POST", "/api/admin/users", map[string]string{"username": "bob", "name": "Bob", "password": "motdepasse-bob-1"})
	bob := login(t, ts.URL, "bob", "motdepasse-bob-1")
	bob.want(403, "GET", "/api/admin/users", nil)

	// Instances : propriétaire et isolement.
	admin.want(201, "POST", "/api/instances", map[string]any{"name": "alpha", "distro": "debian"})
	admin.want(409, "POST", "/api/instances", map[string]any{"name": "alpha", "distro": "debian"})
	admin.want(400, "POST", "/api/instances", map[string]any{"name": "Mauvais Nom", "distro": "debian"})
	admin.want(400, "POST", "/api/instances", map[string]any{"name": "beta", "distro": "inconnue"})

	var list []instanceView
	json.Unmarshal(bob.want(200, "GET", "/api/instances", nil), &list)
	if len(list) != 0 {
		t.Fatalf("bob ne doit pas voir alpha : %+v", list)
	}
	bob.want(404, "POST", "/api/instances/alpha/stop", nil)
	bob.want(404, "DELETE", "/api/instances/alpha", nil)

	bob.want(201, "POST", "/api/instances", map[string]any{"name": "bobbox", "distro": "debian", "memoryMB": 512})
	json.Unmarshal(admin.want(200, "GET", "/api/instances", nil), &list)
	if len(list) != 2 {
		t.Fatalf("l'admin voit tout : %+v", list)
	}
	var st instanceView
	json.Unmarshal(bob.want(200, "POST", "/api/instances/bobbox/stop", nil), &st)
	if st.Status != "exited" {
		t.Fatalf("état après stop : %s", st.Status)
	}
	json.Unmarshal(bob.want(200, "POST", "/api/instances/bobbox/start", nil), &st)
	if st.Status != "running" || st.MCP != "/mcp/bobbox" {
		t.Fatalf("après start : %+v", st)
	}

	// Jetons : portée limitée aux instances visibles.
	bob.want(400, "POST", "/api/tokens", map[string]any{"name": "x", "instances": []string{"alpha"}})
	bob.want(403, "POST", "/api/tokens", map[string]any{"name": "x", "instances": []string{"*"}})
	bob.want(400, "POST", "/api/tokens", map[string]any{"name": "x", "instances": []string{}})
	var created struct {
		Secret string    `json:"secret"`
		Token  tokenView `json:"token"`
	}
	json.Unmarshal(bob.want(201, "POST", "/api/tokens", map[string]any{"name": "bob-claude", "instances": []string{"bobbox"}, "ttlHours": 2}), &created)
	if !strings.HasPrefix(created.Secret, "lbp_") || created.Token.Owner != "bob" || created.Token.Expires.IsZero() {
		t.Fatalf("jeton créé : %+v", created)
	}
	admin.want(201, "POST", "/api/tokens", map[string]any{"name": "alice-all", "instances": []string{"*"}})

	var toks []tokenView
	json.Unmarshal(bob.want(200, "GET", "/api/tokens", nil), &toks)
	if len(toks) != 1 || toks[0].Name != "bob-claude" || strings.Contains(string(bob.want(200, "GET", "/api/tokens", nil)), created.Secret) {
		t.Fatalf("bob voit seulement ses jetons, sans secret : %+v", toks)
	}
	json.Unmarshal(admin.want(200, "GET", "/api/tokens", nil), &toks)
	if len(toks) != 2 {
		t.Fatalf("l'admin voit tous les jetons : %+v", toks)
	}
	var aliceTok string
	for _, tk := range toks {
		if tk.Name == "alice-all" {
			aliceTok = tk.ID
		}
	}
	bob.want(404, "DELETE", "/api/tokens/"+aliceTok, nil)
	bob.want(204, "DELETE", "/api/tokens/"+created.Token.ID, nil)

	// Audit : bob ne voit que ce qui le concerne.
	var evs []audit.Event
	json.Unmarshal(bob.want(200, "GET", "/api/audit", nil), &evs)
	if len(evs) == 0 {
		t.Fatal("journal vide pour bob")
	}
	for _, e := range evs {
		if e.User != "bob" && e.Instance != "bobbox" {
			t.Fatalf("événement étranger visible : %+v", e)
		}
	}
	if strings.Contains(string(admin.want(200, "GET", "/api/audit", nil)), created.Secret) {
		t.Fatal("le secret d'un jeton ne doit jamais apparaître dans le journal")
	}

	// Suppression d'un compte : ses jetons disparaissent.
	json.Unmarshal(bob.want(201, "POST", "/api/tokens", map[string]any{"name": "bob-2", "instances": []string{"bobbox"}}), &created)
	admin.want(204, "DELETE", "/api/admin/users/bob", nil)
	json.Unmarshal(admin.want(200, "GET", "/api/tokens", nil), &toks)
	for _, tk := range toks {
		if tk.Owner == "bob" {
			t.Fatalf("jeton de bob resté après suppression : %+v", tk)
		}
	}
	bob.want(401, "GET", "/api/instances", nil) // session invalidée avec le compte
	admin.want(400, "DELETE", "/api/admin/users/alice", nil)

	admin.want(204, "DELETE", "/api/instances/alpha?purge=1", nil)
}

func TestRefusInterSites(t *testing.T) {
	ts, _ := setup(t)
	admin := newClient(t, ts.URL)
	admin.want(201, "POST", "/auth/local/register", map[string]string{"username": "alice", "name": "Alice", "password": "motdepasse-alice"})
	body := map[string]any{"name": "x", "distro": "debian"}
	if code, _ := admin.do("POST", "/api/instances", body, "Sec-Fetch-Site", "cross-site"); code != 403 {
		t.Fatalf("cross-site : %d", code)
	}
	if code, _ := admin.do("POST", "/api/instances", body, "Origin", "https://evil.example"); code != 403 {
		t.Fatalf("origine étrangère : %d", code)
	}
	if code, _ := admin.do("POST", "/api/instances", body, "Origin", ts.URL, "Sec-Fetch-Site", "same-origin"); code != 201 {
		t.Fatalf("même origine : %d", code)
	}
}

func TestPageEtEnTetes(t *testing.T) {
	ts, _ := setup(t)
	c := newClient(t, ts.URL)
	req, _ := http.NewRequest("GET", ts.URL+"/instances/alpha", nil) // route de l'application : la page est rendue
	resp, err := c.c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(resp.Header.Get("Content-Security-Policy"), "script-src 'self'") ||
		resp.Header.Get("X-Frame-Options") != "DENY" {
		t.Fatalf("page : %d, en-têtes %v", resp.StatusCode, resp.Header)
	}
	if code, _ := newClient(t, ts.URL).do("GET", "/api/inconnue", nil); code != 401 && code != 404 {
		t.Fatalf("route API inconnue : %d", code)
	}
}

func TestPortsAdminSeulement(t *testing.T) {
	ts, _ := setup(t)
	admin := newClient(t, ts.URL)
	admin.want(201, "POST", "/auth/local/register", map[string]string{"username": "alice", "name": "Alice", "password": "motdepasse-alice"})
	admin.want(201, "POST", "/api/admin/users", map[string]string{"username": "bob", "name": "Bob", "password": "motdepasse-bob-1"})
	bob := login(t, ts.URL, "bob", "motdepasse-bob-1")
	bob.want(201, "POST", "/api/instances", map[string]any{"name": "bobbox", "distro": "debian"})
	admin.want(201, "POST", "/api/instances", map[string]any{"name": "web", "distro": "debian"})

	ports := map[string]any{"ports": []map[string]any{{"host": 8080, "container": 80}}}
	bob.want(403, "PUT", "/api/instances/bobbox/ports", ports)
	bob.want(404, "PUT", "/api/instances/web/ports", ports)

	var v instanceView
	json.Unmarshal(admin.want(200, "PUT", "/api/instances/bobbox/ports", ports), &v)
	if len(v.Ports) != 1 || v.Ports[0].IP != "127.0.0.1" || v.Ports[0].Proto != "tcp" || v.Status != "running" {
		t.Fatalf("après publication : %+v", v)
	}
	// Conflit avec bobbox, et valeur invalide.
	admin.want(400, "PUT", "/api/instances/web/ports", map[string]any{"ports": []map[string]any{{"ip": "0.0.0.0", "host": 8080, "container": 80}}})
	admin.want(400, "PUT", "/api/instances/web/ports", map[string]any{"ports": []map[string]any{{"host": 70000, "container": 80}}})
	// Le propriétaire voit les ports publiés.
	var list []instanceView
	json.Unmarshal(bob.want(200, "GET", "/api/instances", nil), &list)
	if len(list) != 1 || len(list[0].Ports) != 1 {
		t.Fatalf("bob : %+v", list)
	}
	var evs []audit.Event
	json.Unmarshal(admin.want(200, "GET", "/api/audit", nil), &evs)
	found := false
	for _, e := range evs {
		if e.Tool == "ui:instance.ports" && e.OK && e.Instance == "bobbox" {
			found = strings.Contains(fmt.Sprint(e.Args["ports"]), "127.0.0.1:8080:80/tcp")
		}
	}
	if !found {
		t.Fatalf("audit ui:instance.ports absent : %+v", evs)
	}
	v = instanceView{}
	json.Unmarshal(admin.want(200, "PUT", "/api/instances/bobbox/ports", map[string]any{"ports": []any{}}), &v)
	if len(v.Ports) != 0 {
		t.Fatalf("après retrait : %+v", v)
	}
}

type fakeMetrics struct{ infoErr error }

func (fakeMetrics) Stats(_ context.Context, name string) (docker.Stats, error) {
	if name == "laboxpilot-arretee" {
		return docker.Stats{}, nil
	}
	return docker.Stats{MemBytes: 300 << 20, MemLimit: 2048 << 20, CPUs: 0.25}, nil
}
func (f fakeMetrics) Info(context.Context) (docker.HostInfo, error) {
	return docker.HostInfo{CPUs: 8, MemBytes: 16 << 30}, f.infoErr
}

func TestInstanceStats(t *testing.T) {
	ts, s := setup(t)
	admin := newClient(t, ts.URL)
	admin.want(201, "POST", "/auth/local/register", map[string]string{"username": "alice", "name": "Alice", "password": "motdepasse-alice"})
	admin.want(201, "POST", "/api/admin/users", map[string]string{"username": "bob", "name": "Bob", "password": "motdepasse-bob-1"})
	bob := login(t, ts.URL, "bob", "motdepasse-bob-1")
	admin.want(201, "POST", "/api/instances", map[string]any{"name": "web", "distro": "debian"})
	admin.want(201, "POST", "/api/instances", map[string]any{"name": "arretee", "distro": "debian"})
	bob.want(201, "POST", "/api/instances", map[string]any{"name": "bobbox", "distro": "debian"})

	var st statsResponse
	json.Unmarshal(admin.want(200, "GET", "/api/instances/stats", nil), &st)
	if st.Host != nil || len(st.Instances) != 0 {
		t.Fatalf("sans Metrics : %+v", st)
	}
	s.Metrics = fakeMetrics{}
	st = statsResponse{}
	json.Unmarshal(admin.want(200, "GET", "/api/instances/stats", nil), &st)
	if st.Host == nil || st.Host.CPUs != 8 || st.Host.MemMB != 16384 || len(st.Instances) != 2 || st.Instances["web"].MemMB != 300 || st.Instances["web"].CPUs != 0.25 {
		t.Fatalf("admin : %+v", st)
	}
	st = statsResponse{}
	json.Unmarshal(bob.want(200, "GET", "/api/instances/stats", nil), &st)
	if len(st.Instances) != 1 || st.Instances["bobbox"].MemMB == 0 {
		t.Fatalf("bob ne voit que ses instances : %+v", st)
	}
	var me meResponse
	json.Unmarshal(bob.want(200, "GET", "/api/me", nil), &me)
	if me.Limits.MinMemoryMB != 256 || me.Limits.MinCPUs != 0.1 {
		t.Fatalf("limites : %+v", me.Limits)
	}
}

func TestVolumeDeTravail(t *testing.T) {
	ts, s := setup(t)
	admin := newClient(t, ts.URL)
	admin.want(201, "POST", "/auth/local/register", map[string]string{"username": "alice", "name": "Alice", "password": "motdepasse-alice"})
	admin.want(201, "POST", "/api/admin/users", map[string]string{"username": "bob", "name": "Bob", "password": "motdepasse-bob-1"})
	bob := login(t, ts.URL, "bob", "motdepasse-bob-1")
	admin.want(201, "POST", "/api/instances", map[string]any{"name": "web", "distro": "debian"})

	bob.want(403, "GET", "/api/volumes", nil)
	var vr volumesResponse
	json.Unmarshal(admin.want(200, "GET", "/api/volumes", nil), &vr)
	if len(vr.Free) != 1 || vr.Free[0] != "laboxpilot-ancienne-work" || vr.WorkRoot != "" {
		t.Fatalf("volumes : %+v", vr)
	}
	reuse := map[string]any{"name": "neuve", "distro": "debian", "work": map[string]string{"type": "volume", "source": "laboxpilot-ancienne-work"}}
	bob.want(403, "POST", "/api/instances", reuse)
	// Le volume par défaut explicite reste permis à tous.
	bob.want(201, "POST", "/api/instances", map[string]any{"name": "bobbox", "distro": "debian", "work": map[string]string{"type": "volume", "source": "laboxpilot-bobbox-work"}})
	var v instanceView
	json.Unmarshal(admin.want(201, "POST", "/api/instances", reuse), &v)
	if v.Work == nil || v.Work.Source != "laboxpilot-ancienne-work" || !strings.Contains(v.Compose, "external: true") {
		t.Fatalf("reprise : %+v", v)
	}
	bind := map[string]any{"name": "lie", "distro": "debian", "work": map[string]string{"type": "bind", "source": "projets/lie"}}
	admin.want(400, "POST", "/api/instances", bind) // WORK_ROOT non défini
	if err := s.Instances.SetWorkRoot("/srv/labox"); err != nil {
		t.Fatal(err)
	}
	json.Unmarshal(admin.want(200, "GET", "/api/volumes", nil), &vr)
	if vr.WorkRoot != "/srv/labox" {
		t.Fatalf("workRoot : %+v", vr)
	}
	v = instanceView{}
	json.Unmarshal(admin.want(201, "POST", "/api/instances", bind), &v)
	if v.Work == nil || v.Work.Type != "bind" || v.Work.Source != "/srv/labox/projets/lie" {
		t.Fatalf("bind : %+v", v)
	}
}

func TestReseauxSupplementaires(t *testing.T) {
	ts, _ := setup(t)
	admin := newClient(t, ts.URL)
	admin.want(201, "POST", "/auth/local/register", map[string]string{"username": "alice", "name": "Alice", "password": "motdepasse-alice"})
	admin.want(201, "POST", "/api/admin/users", map[string]string{"username": "bob", "name": "Bob", "password": "motdepasse-bob-1"})
	bob := login(t, ts.URL, "bob", "motdepasse-bob-1")
	bob.want(201, "POST", "/api/instances", map[string]any{"name": "front", "distro": "debian"})
	bob.want(201, "POST", "/api/instances", map[string]any{"name": "back", "distro": "debian"})
	admin.want(201, "POST", "/api/instances", map[string]any{"name": "web", "distro": "debian"})

	// Bob voit les réseaux propres de ses instances, sans pouvoir y brancher une autre instance.
	var nets []networkView
	json.Unmarshal(bob.want(200, "GET", "/api/networks", nil), &nets)
	if len(nets) != 2 || nets[0].Name != "laboxpilot-back" || nets[0].Usable || nets[1].Name != "laboxpilot-front" {
		t.Fatalf("réseaux de bob : %+v", nets)
	}
	nets = nil
	json.Unmarshal(admin.want(200, "GET", "/api/networks", nil), &nets)
	if len(nets) != 4 {
		t.Fatalf("réseaux de l'admin : %+v", nets)
	}
	bob.want(403, "PUT", "/api/instances/front/networks", map[string]any{"networks": []string{"laboxpilot-back"}})
	bob.want(403, "PUT", "/api/instances/front/networks", map[string]any{"networks": []string{"laboxpilot-web"}})
	bob.want(403, "PUT", "/api/instances/front/networks", map[string]any{"networks": []string{"laboxpilot-partage"}})
	bob.want(403, "PUT", "/api/instances/front/networks", map[string]any{"networks": []string{"bridge"}})
	if b := admin.want(403, "PUT", "/api/instances/web/networks", map[string]any{"networks": []string{"laboxpilot-front"}}); !strings.Contains(string(b), "réseau partagé") {
		t.Fatalf("message : %s", b)
	}

	// Réseau partagé : bob crée le sien, toujours interne.
	bob.want(400, "POST", "/api/networks", map[string]any{"name": "app", "subnet": "10.20.0.1/24"})
	var n networkView
	json.Unmarshal(bob.want(201, "POST", "/api/networks", map[string]any{"name": "app", "subnet": "10.20.0.0/24"}), &n)
	if n.Name != "lbpnet-app" || n.Internet || !n.Shared || !n.Usable {
		t.Fatalf("création : %+v", n)
	}
	bob.want(400, "POST", "/api/networks", map[string]any{"name": "app"})
	var v instanceView
	json.Unmarshal(bob.want(200, "PUT", "/api/instances/front/networks", map[string]any{"networks": []string{"lbpnet-app"}}), &v)
	if len(v.Networks) != 1 || v.Networks[0] != "lbpnet-app" || !strings.Contains(v.Compose, "name: lbpnet-app") {
		t.Fatalf("front : %+v", v)
	}
	bob.want(200, "PUT", "/api/instances/back/networks", map[string]any{"networks": []string{"lbpnet-app"}})
	nets = nil
	json.Unmarshal(bob.want(200, "GET", "/api/networks", nil), &nets)
	k := slices.IndexFunc(nets, func(n networkView) bool { return n.Name == "lbpnet-app" })
	if k < 0 || !slices.Equal(nets[k].Attached, []string{"back", "front"}) {
		t.Fatalf("rattachements : %+v", nets)
	}
	// Réseau partagé d'un autre compte : ni visible ni utilisable par bob.
	admin.want(201, "POST", "/api/networks", map[string]any{"name": "dmz"})
	// Réseau partagé : jamais d'accès Internet.
	if b := admin.want(400, "PUT", "/api/networks/lbpnet-dmz/internet", map[string]any{"allowed": true}); !strings.Contains(string(b), "réseau propre") {
		t.Fatalf("internet partagé : %s", b)
	}
	bob.want(403, "PUT", "/api/instances/front/networks", map[string]any{"networks": []string{"lbpnet-dmz"}})
	bob.want(404, "DELETE", "/api/networks/lbpnet-dmz", nil)
	admin.want(200, "PUT", "/api/instances/web/networks", map[string]any{"networks": []string{"lbpnet-dmz", "lbpnet-app"}})
	// Suppression : refusée tant qu'une instance y est branchée.
	bob.want(400, "DELETE", "/api/networks/lbpnet-app", nil)
	bob.want(403, "DELETE", "/api/networks/laboxpilot-front", nil)
	for _, i := range []string{"front", "back"} {
		bob.want(200, "PUT", "/api/instances/"+i+"/networks", map[string]any{"networks": []string{}})
	}
	admin.want(200, "PUT", "/api/instances/web/networks", map[string]any{"networks": []string{"lbpnet-dmz"}})
	bob.want(204, "DELETE", "/api/networks/lbpnet-app", nil)
	var list []instanceView
	json.Unmarshal(bob.want(200, "GET", "/api/instances", nil), &list)
	if _, ok := list[0].Internet["laboxpilot-"+list[0].Name]; !ok {
		t.Fatalf("accès Internet du réseau propre absent : %+v", list[0].Internet)
	}
	// Accès Internet d'un réseau : administrateurs seulement.
	bob.want(403, "PUT", "/api/networks/laboxpilot-front/internet", map[string]any{"allowed": true})
	var mn instances.ManagedNetwork
	json.Unmarshal(admin.want(200, "PUT", "/api/networks/laboxpilot-front/internet", map[string]any{"allowed": true}), &mn)
	if !mn.Internet || mn.Instance != "front" {
		t.Fatalf("internet : %+v", mn)
	}
}

func TestVolumesSupplementaires(t *testing.T) {
	ts, s := setup(t)
	admin := newClient(t, ts.URL)
	admin.want(201, "POST", "/auth/local/register", map[string]string{"username": "alice", "name": "Alice", "password": "motdepasse-alice"})
	admin.want(201, "POST", "/api/admin/users", map[string]string{"username": "bob", "name": "Bob", "password": "motdepasse-bob-1"})
	bob := login(t, ts.URL, "bob", "motdepasse-bob-1")
	bob.want(201, "POST", "/api/instances", map[string]any{"name": "bobbox", "distro": "debian"})
	admin.want(201, "POST", "/api/instances", map[string]any{"name": "web", "distro": "debian"})
	if err := s.Instances.SetBindRoots([]string{"/srv/partage"}); err != nil {
		t.Fatal(err)
	}
	var vr volumesResponse
	json.Unmarshal(admin.want(200, "GET", "/api/volumes", nil), &vr)
	if len(vr.BindRoots) != 1 || vr.BindRoots[0] != "/srv/partage" || vr.Volumes == nil || slices.Contains(vr.Volumes, "laboxpilot-ancienne-work") {
		t.Fatalf("volumes : %+v", vr)
	}
	mount := func(src, dst string) map[string]any {
		return map[string]any{"mounts": []map[string]any{{"source": src, "target": dst}}}
	}
	// Utilisateur : volume Docker préfixé seulement, sur ses instances.
	bob.want(400, "PUT", "/api/instances/bobbox/mounts", mount("/srv/partage/x", "/mnt/x"))
	bob.want(400, "PUT", "/api/instances/bobbox/mounts", mount("donnees", "/srv/data"))
	bob.want(404, "PUT", "/api/instances/web/mounts", mount("laboxpilot-web-data", "/srv/data"))
	var v instanceView
	json.Unmarshal(bob.want(200, "PUT", "/api/instances/bobbox/mounts", mount("laboxpilot-bobbox-data", "/srv/data")), &v)
	if len(v.Mounts) != 1 || v.Mounts[0].Type != "volume" || !strings.Contains(v.Compose, "vol1:/srv/data") {
		t.Fatalf("volume : %+v", v)
	}
	// Administrateur : dossier de l'hôte sous BIND_ROOTS, chemin complet.
	admin.want(400, "PUT", "/api/instances/web/mounts", mount("/etc", "/mnt/etc"))
	v = instanceView{}
	json.Unmarshal(admin.want(200, "PUT", "/api/instances/web/mounts", mount("/srv/partage/site", "/var/www")), &v)
	if len(v.Mounts) != 1 || v.Mounts[0].Type != "bind" || v.Mounts[0].Source != "/srv/partage/site" {
		t.Fatalf("bind : %+v", v)
	}
	var evs []audit.Event
	json.Unmarshal(admin.want(200, "GET", "/api/audit", nil), &evs)
	found := false
	for _, e := range evs {
		found = found || e.Tool == "ui:instance.mounts" && e.OK && strings.Contains(fmt.Sprint(e.Args["mounts"]), "/srv/partage/site:/var/www")
	}
	if !found {
		t.Fatalf("audit ui:instance.mounts absent : %+v", evs)
	}
}

func TestPurgeTraces(t *testing.T) {
	ts, _ := setup(t)
	admin := newClient(t, ts.URL)
	admin.want(201, "POST", "/auth/local/register", map[string]string{"username": "alice", "name": "Alice", "password": "motdepasse-alice"})
	admin.want(201, "POST", "/api/admin/users", map[string]string{"username": "bob", "name": "Bob", "password": "motdepasse-bob-1"})
	bob := login(t, ts.URL, "bob", "motdepasse-bob-1")
	bob.want(403, "GET", "/api/admin/traces", nil)
	bob.want(403, "POST", "/api/admin/traces/purge", map[string]bool{"audit": true})
	admin.want(400, "POST", "/api/admin/traces/purge", map[string]bool{})

	var v tracesView
	json.Unmarshal(admin.want(200, "GET", "/api/admin/traces", nil), &v)
	if v.AuditEntries < 1 || !v.Console {
		t.Fatalf("avant : %+v", v)
	}
	before := v.AuditEntries
	var res struct {
		Purged map[string]any `json:"purged"`
		Traces tracesView     `json:"traces"`
	}
	json.Unmarshal(admin.want(200, "POST", "/api/admin/traces/purge", map[string]bool{"audit": true, "recordings": true}), &res)
	if res.Traces.AuditEntries != 1 || int(res.Purged["auditEntries"].(float64)) < before {
		t.Fatalf("après : %+v", res)
	}
	var evs []audit.Event
	json.Unmarshal(admin.want(200, "GET", "/api/audit", nil), &evs)
	if len(evs) != 1 || evs[0].Tool != "ui:maintenance.traces" || !evs[0].OK {
		t.Fatalf("journal après purge : %+v", evs)
	}
}

// meResponse : forme de GET /api/me (stdapi.Me + champs de meExtra), pour les tests.
type meResponse struct {
	Version      string                   `json:"version"`
	Mode         string                   `json:"mode"`
	Local        bool                     `json:"local"`
	OIDC         bool                     `json:"oidc"`
	Registration string                   `json:"registration"`
	Setup        bool                     `json:"setup"`
	Title        string                   `json:"title"`
	PublicURL    string                   `json:"publicUrl"`
	Distros      []string                 `json:"distros"`
	Tools        []string                 `json:"tools"`
	DefaultTools []string                 `json:"defaultTools"`
	Console      bool                     `json:"console"`
	Limits       instances.ResourceLimits `json:"limits"`
	RecordInput  bool                     `json:"recordInput"`
	User         *struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		Role     string `json:"role"`
		Provider string `json:"provider"`
	} `json:"user"`
	Admin       bool   `json:"admin"`
	Logout      string `json:"logout"`
	CanChangePW bool   `json:"canChangePassword"`
	Pending     int    `json:"pending"`
}
