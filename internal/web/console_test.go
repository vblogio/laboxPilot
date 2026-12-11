package web

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vLab-BZH/laboxpilot/internal/docker"
)

// fakeTerm simule un terminal : une invite, puis la saisie renvoyée en majuscules.
type fakeTerm struct {
	out     chan []byte
	closed  chan struct{}
	once    sync.Once
	mu      sync.Mutex
	resized [2]uint
}

func newFakeTerm() *fakeTerm {
	f := &fakeTerm{out: make(chan []byte, 16), closed: make(chan struct{})}
	f.out <- []byte("agent@demo:/work$ ")
	return f
}
func (f *fakeTerm) Read(p []byte) (int, error) {
	select {
	case b := <-f.out:
		return copy(p, b), nil
	case <-f.closed:
		return 0, io.EOF
	}
}
func (f *fakeTerm) Write(p []byte) (int, error) {
	f.out <- []byte(strings.ToUpper(string(p)))
	return len(p), nil
}
func (f *fakeTerm) Close() error { f.once.Do(func() { close(f.closed) }); return nil }
func (f *fakeTerm) Resize(_ context.Context, c, r uint) error {
	f.mu.Lock()
	f.resized = [2]uint{c, r}
	f.mu.Unlock()
	return nil
}
func (f *fakeTerm) ExitCode(context.Context) (int, error) { return 0, nil }

// hijackRW permet à ws.Accept de détourner un côté d'un tube mémoire.
type hijackRW struct {
	*httptest.ResponseRecorder
	conn net.Conn
}

func (h hijackRW) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return h.conn, bufio.NewReadWriter(bufio.NewReader(h.conn), bufio.NewWriter(h.conn)), nil
}

// wsClient est un client WebSocket minimal branché sur le gestionnaire.
type wsClient struct {
	t    *testing.T
	conn net.Conn
	br   *bufio.Reader
	done chan struct{}
}

func dialWS(t *testing.T, c *client, path string) (*wsClient, int) {
	t.Helper()
	srv, cli := net.Pipe()
	req, _ := http.NewRequest("GET", c.url+path, nil)
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Sec-WebSocket-Version", "13")
	req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
	req.Header.Set("Origin", c.url)
	for _, ck := range c.c.Jar.Cookies(req.URL) {
		req.AddCookie(ck)
	}
	req.RemoteAddr = "192.0.2.1:1"
	w := &wsClient{t: t, conn: cli, done: make(chan struct{})}
	rec := httptest.NewRecorder()
	go func() {
		handlers[c.url].ServeHTTP(hijackRW{rec, srv}, req)
		srv.Close()
		close(w.done)
	}()
	// Soit la réponse 101 arrive sur le tube, soit le gestionnaire répond une erreur HTTP normale.
	got := make(chan int, 1)
	w.br = bufio.NewReader(cli)
	go func() {
		resp, err := http.ReadResponse(w.br, req)
		if err != nil {
			got <- -1
			return
		}
		got <- resp.StatusCode
	}()
	select {
	case code := <-got:
		return w, code
	case <-w.done:
		return w, rec.Code
	case <-time.After(3 * time.Second):
		t.Fatal("pas de réponse du gestionnaire")
	}
	return nil, 0
}

func (w *wsClient) send(op byte, payload []byte) {
	var b bytes.Buffer
	b.WriteByte(0x80 | op)
	b.WriteByte(0x80 | byte(len(payload))) // messages courts uniquement
	mask := []byte{9, 8, 7, 6}
	b.Write(mask)
	for i, c := range payload {
		b.WriteByte(c ^ mask[i%4])
	}
	w.conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
	w.conn.Write(b.Bytes())
}

// until lit des trames du serveur jusqu'à voir want dans la sortie.
func (w *wsClient) until(want string) string {
	w.t.Helper()
	var all string
	w.conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	for !strings.Contains(all, want) {
		var h [2]byte
		if _, err := io.ReadFull(w.br, h[:]); err != nil {
			w.t.Fatalf("attente de %q, reçu %q : %v", want, all, err)
		}
		n := int(h[1] & 0x7F)
		if n == 126 {
			var l [2]byte
			io.ReadFull(w.br, l[:])
			n = int(binary.BigEndian.Uint16(l[:]))
		}
		p := make([]byte, n)
		io.ReadFull(w.br, p)
		if h[0]&0x0F == 0x2 {
			all += string(p)
		}
	}
	return all
}

// drain lit et jette ce que le serveur envoie (un tube mémoire bloque l'écriture tant qu'on ne lit pas).
func (w *wsClient) drain() {
	w.conn.SetReadDeadline(time.Time{})
	go io.Copy(io.Discard, w.br)
}

func (w *wsClient) closeAndWait() {
	w.drain()
	w.send(0x8, []byte{0x03, 0xE8})
	select {
	case <-w.done:
	case <-time.After(3 * time.Second):
		w.t.Fatal("la session ne se termine pas")
	}
}

func TestConsoleEnregistreeEtSupervisee(t *testing.T) {
	ts, srv := setup(t)
	alice := newClient(t, ts.URL)
	alice.want(201, "POST", "/auth/local/register", map[string]string{"username": "alice", "name": "Alice", "password": "motdepasse-alice"})
	alice.want(201, "POST", "/api/admin/users", map[string]string{"username": "bob", "name": "Bob", "password": "motdepasse-bob-1"})
	bob := login(t, ts.URL, "bob", "motdepasse-bob-1")
	alice.want(201, "POST", "/api/instances", map[string]any{"name": "demo", "distro": "debian"})
	bob.want(201, "POST", "/api/instances", map[string]any{"name": "bobbox", "distro": "debian"})

	// Droits et état : on ne s'invite pas dans l'instance d'un autre ; arrêtée, pas de console.
	if _, code := dialWS(t, bob, "/api/instances/demo/console"); code != 404 {
		t.Fatalf("console d'une instance étrangère : %d", code)
	}
	alice.want(200, "POST", "/api/instances/demo/stop", nil)
	if _, code := dialWS(t, alice, "/api/instances/demo/console"); code != 409 {
		t.Fatalf("console sur instance arrêtée : %d", code)
	}
	alice.want(200, "POST", "/api/instances/demo/start", nil)
	if _, code := dialWS(t, newClient(t, ts.URL), "/api/instances/demo/console"); code != 401 {
		t.Fatalf("console sans session : %d", code)
	}

	// Session : invite, saisie, redimensionnement, supervision.
	w, code := dialWS(t, alice, "/api/instances/demo/console?cols=120&rows=40")
	if code != 101 {
		t.Fatalf("poignée de main : %d", code)
	}
	w.until("agent@demo:/work$ ")
	w.send(0x2, []byte("ls -la\r"))
	w.until("LS -LA")
	w.send(0x1, []byte(`{"type":"resize","cols":90,"rows":33}`))

	var live []liveView
	json.Unmarshal(alice.want(200, "GET", "/api/console/sessions", nil), &live)
	if len(live) != 1 || live[0].Instance != "demo" || live[0].User != "alice" {
		t.Fatalf("sessions en cours : %+v", live)
	}
	json.Unmarshal(bob.want(200, "GET", "/api/console/sessions", nil), &live)
	if len(live) != 0 {
		t.Fatalf("bob ne voit pas la session d'alice : %+v", live)
	}
	if _, c := dialWS(t, bob, "/api/console/sessions/"+srvLiveID(srv)+"/watch"); c != 403 {
		t.Fatalf("supervision par un non-admin : %d", c)
	}
	bob.want(404, "DELETE", "/api/console/sessions/"+srvLiveID(srv), nil)

	// Un administrateur supervise (alice l'est) et reçoit l'historique récent puis le direct.
	watcher, code := dialWS(t, alice, "/api/console/sessions/"+srvLiveID(srv)+"/watch")
	if code != 101 {
		t.Fatalf("supervision : %d", code)
	}
	watcher.until("LS -LA")
	w.send(0x2, []byte("pwd\r"))
	watcher.until("PWD")
	w.until("PWD")

	// Fermer l'onglet ne ferme pas la session : elle reste listée, détachée, et on s'y rattache.
	sid := srvLiveID(srv)
	w.closeAndWait()
	watcher.conn.Close()
	waitLive(t, alice, func(v []liveView) bool {
		return len(v) == 1 && v[0].Attached == 0 && v[0].Watchers == 0 && v[0].Detached != nil
	})
	if _, c := dialWS(t, bob, "/api/console/sessions/"+sid+"/attach"); c != 404 {
		t.Fatalf("rattachement à la session d'un autre : %d", c)
	}
	a1, code := dialWS(t, alice, "/api/console/sessions/"+sid+"/attach")
	if code != 101 {
		t.Fatalf("rattachement : %d", code)
	}
	a1.until("PWD") // sortie récente rejouée
	a1.send(0x2, []byte("echo\r"))
	a1.until("ECHO")
	// Un second onglet prend la main : le premier passe en lecture seule mais voit tout.
	a2, _ := dialWS(t, alice, "/api/console/sessions/"+sid+"/attach")
	a2.until("ECHO")
	a1.send(0x2, []byte("ignored\r"))
	a2.send(0x2, []byte("after\r"))
	a2.until("AFTER")
	a1.until("AFTER")
	waitLive(t, alice, func(v []liveView) bool { return len(v) == 1 && v[0].Attached == 2 && v[0].Detached == nil })
	a1.closeAndWait()
	a2.closeAndWait()
	alice.want(204, "DELETE", "/api/console/sessions/"+sid, nil)
	waitLive(t, alice, func(v []liveView) bool { return len(v) == 0 })

	// Enregistrement : rejouable, empreinte vérifiée, droits.
	var list []map[string]any
	json.Unmarshal(alice.want(200, "GET", "/api/recordings", nil), &list)
	if len(list) != 1 || list[0]["state"] != "done" || list[0]["sha256"] == "" || list[0]["instance"] != "demo" {
		t.Fatalf("enregistrements : %+v", list)
	}
	id := list[0]["id"].(string)
	cast := string(alice.want(200, "GET", "/api/recordings/"+id+"/cast", nil))
	if !strings.Contains(cast, `"version":2`) || !strings.Contains(cast, "LS -LA") || !strings.Contains(cast, "90x33") {
		t.Fatalf("cast : %s", cast)
	}
	if !strings.Contains(cast, "AFTER") || strings.Contains(cast, "IGNORED") {
		t.Fatalf("seul l'onglet qui a la main saisit : %s", cast)
	}
	if strings.Contains(cast, `"i"`) {
		t.Fatal("la saisie ne doit pas être enregistrée par défaut")
	}
	bob.want(404, "GET", "/api/recordings/"+id, nil)
	bob.want(404, "GET", "/api/recordings/"+id+"/cast", nil)
	bob.want(403, "DELETE", "/api/recordings/"+id, nil)
	json.Unmarshal(bob.want(200, "GET", "/api/recordings", nil), &list)
	if len(list) != 0 {
		t.Fatalf("bob ne voit pas l'enregistrement d'alice : %+v", list)
	}
	if ok, err := srv.Recordings.Verify(id); err != nil || !ok {
		t.Fatalf("empreinte : %v %v", ok, err)
	}

	// Audit : ouverture, supervision, lecture et fermeture avec l'empreinte.
	audit := string(alice.want(200, "GET", "/api/audit?n=100", nil))
	for _, want := range []string{"ui:console.open", "ui:console.close", "ui:console.watch", "ui:console.attach", "ui:console.detach", "ui:console.kill", "ui:recording.view", list0(t, alice, "sha256")} {
		if !strings.Contains(audit, want) {
			t.Fatalf("audit sans %q : %s", want, audit)
		}
	}
	if strings.Contains(audit, "LS -LA") {
		t.Fatal("le contenu de la session ne doit jamais être dans le journal d'audit")
	}

	// Terminer une session depuis l'interface.
	w2, _ := dialWS(t, alice, "/api/instances/demo/console")
	w2.until("$ ")
	w2.drain()
	alice.want(204, "DELETE", "/api/console/sessions/"+srvLiveID(srv), nil)
	select {
	case <-w2.done:
	case <-time.After(3 * time.Second):
		t.Fatal("la session n'a pas été terminée")
	}
	alice.want(204, "DELETE", "/api/recordings/"+id, nil)
	alice.want(404, "GET", "/api/recordings/"+id, nil)
}

// waitLive attend que la liste des sessions en cours vérifie ok.
func waitLive(t *testing.T, c *client, ok func([]liveView) bool) {
	t.Helper()
	var v []liveView
	for range 150 {
		v = nil
		json.Unmarshal(c.want(200, "GET", "/api/console/sessions", nil), &v)
		if ok(v) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("sessions en cours : %+v", v)
}

func TestConsoleFermetureAutomatique(t *testing.T) {
	ts, srv := setup(t)
	srv.ConsoleDetached = 150 * time.Millisecond
	alice := newClient(t, ts.URL)
	alice.want(201, "POST", "/auth/local/register", map[string]string{"username": "alice", "name": "Alice", "password": "motdepasse-alice"})
	alice.want(201, "POST", "/api/instances", map[string]any{"name": "demo", "distro": "debian"})

	// Détachée : fermée après le délai.
	w, _ := dialWS(t, alice, "/api/instances/demo/console")
	w.until("$ ")
	var v []liveView
	json.Unmarshal(alice.want(200, "GET", "/api/console/sessions", nil), &v)
	if len(v) != 1 || v[0].ClosesAt != nil {
		t.Fatalf("attachée, sans fermeture prévue : %+v", v)
	}
	w.closeAndWait()
	waitLive(t, alice, func(v []liveView) bool { return len(v) == 0 })

	// Attachée mais sans saisie : fermée après le délai d'inactivité, l'onglet en est averti.
	srv.ConsoleDetached, srv.ConsoleIdle = 0, 150*time.Millisecond
	w, _ = dialWS(t, alice, "/api/instances/demo/console")
	w.drain()
	select {
	case <-w.done:
	case <-time.After(3 * time.Second):
		t.Fatal("session inactive non fermée")
	}
	waitLive(t, alice, func(v []liveView) bool { return len(v) == 0 })
	audit := string(alice.want(200, "GET", "/api/audit?n=100", nil))
	for _, want := range []string{"détachée depuis", "inactivité"} {
		if !strings.Contains(audit, want) {
			t.Fatalf("audit sans %q : %s", want, audit)
		}
	}
	var list []map[string]any
	json.Unmarshal(alice.want(200, "GET", "/api/recordings", nil), &list)
	if len(list) != 2 || list[0]["state"] != "done" || list[1]["state"] != "done" {
		t.Fatalf("enregistrements : %+v", list)
	}
}

// srvLiveID renvoie l'identifiant de l'unique session en cours.
func srvLiveID(s *Server) string {
	s.liveMu.Lock()
	defer s.liveMu.Unlock()
	for id := range s.live {
		return id
	}
	return "absente"
}

// list0 renvoie un champ du premier enregistrement.
func list0(t *testing.T, c *client, field string) string {
	var l []map[string]any
	json.Unmarshal(c.want(200, "GET", "/api/recordings", nil), &l)
	if len(l) == 0 {
		return "?"
	}
	v, _ := l[0][field].(string)
	return v
}

func TestAccesRoot(t *testing.T) {
	ts, srv := setup(t)
	var users []string
	var mu sync.Mutex
	srv.OpenTTY = func(_ context.Context, _ string, o docker.TTYOpts) (Terminal, error) {
		mu.Lock()
		users = append(users, o.User)
		mu.Unlock()
		return newFakeTerm(), nil
	}
	alice := newClient(t, ts.URL)
	alice.want(201, "POST", "/auth/local/register", map[string]string{"username": "alice", "name": "Alice", "password": "motdepasse-alice"})
	alice.want(201, "POST", "/api/admin/users", map[string]string{"username": "bob", "name": "Bob", "password": "motdepasse-bob-1"})
	bob := login(t, ts.URL, "bob", "motdepasse-bob-1")

	// Réservé aux administrateurs, à la création comme ensuite.
	bob.want(403, "POST", "/api/instances", map[string]any{"name": "bobroot", "distro": "debian", "root": true})
	bob.want(201, "POST", "/api/instances", map[string]any{"name": "bobbox", "distro": "debian"})
	bob.want(403, "POST", "/api/instances/bobbox/root", map[string]any{"enabled": true})

	// Désactivé par défaut : console root refusée.
	if _, code := dialWS(t, bob, "/api/instances/bobbox/console?root=1"); code != 403 {
		t.Fatalf("console root sans accès root : %d", code)
	}
	var v instanceView
	json.Unmarshal(alice.want(200, "POST", "/api/instances/bobbox/root", map[string]any{"enabled": true}), &v)
	if !v.Root || !v.RootCaps {
		t.Fatalf("après activation : %+v", v)
	}
	// Le propriétaire ouvre une console root ; sans ?root=1, il reste agent.
	w, code := dialWS(t, bob, "/api/instances/bobbox/console?root=1")
	if code != 101 {
		t.Fatalf("console root : %d", code)
	}
	w.closeAndWait()
	w, _ = dialWS(t, bob, "/api/instances/bobbox/console")
	w.closeAndWait()
	mu.Lock()
	if len(users) != 2 || users[0] != "root" || users[1] != "agent" {
		t.Fatalf("utilisateurs du terminal : %v", users)
	}
	mu.Unlock()

	// Description : modifiable par le propriétaire, sans recréation.
	v = instanceView{}
	json.Unmarshal(bob.want(200, "PUT", "/api/instances/bobbox/description", map[string]any{"description": "boîte de Bob"}), &v)
	if v.Description != "boîte de Bob" {
		t.Fatalf("description : %+v", v)
	}

	// Services au démarrage : réservés aux administrateurs.
	bob.want(403, "POST", "/api/instances/bobbox/services", map[string]any{"enabled": false})
	bob.want(403, "GET", "/api/instances/bobbox/services/plan", nil)
	bob.want(403, "GET", "/api/admin/systemctl", nil)
	alice.want(200, "GET", "/api/admin/systemctl", nil)
	alice.want(400, "GET", "/api/instances/bobbox/services/plan", nil) // pas d'installation sans Runner
	v = instanceView{}
	json.Unmarshal(alice.want(200, "POST", "/api/instances/bobbox/services", map[string]any{"enabled": false}), &v)
	if v.Services || !v.NoBoot {
		t.Fatalf("services coupés : %+v", v)
	}
	json.Unmarshal(alice.want(200, "POST", "/api/instances/bobbox/services", map[string]any{"enabled": true}), &v)
	if !v.Services {
		t.Fatalf("services rétablis : %+v", v)
	}

	// Routage IP : réservé aux administrateurs, recréation du conteneur.
	bob.want(403, "POST", "/api/instances/bobbox/forward", map[string]any{"enabled": true})
	v = instanceView{}
	json.Unmarshal(alice.want(200, "POST", "/api/instances/bobbox/forward", map[string]any{"enabled": true}), &v)
	if !v.Forward || !strings.Contains(v.Compose, "net.ipv4.ip_forward") {
		t.Fatalf("après routage IP : %+v", v)
	}

	alice.want(201, "POST", "/api/instances", map[string]any{"name": "adminroot", "distro": "debian", "root": true})
	v = instanceView{}
	json.Unmarshal(alice.want(200, "POST", "/api/instances/bobbox/root", map[string]any{"enabled": false}), &v)
	if v.Root {
		t.Fatalf("après désactivation : %+v", v)
	}
	if _, code := dialWS(t, bob, "/api/instances/bobbox/console?root=1"); code != 403 {
		t.Fatalf("console root après désactivation : %d", code)
	}
	b := string(alice.want(200, "GET", "/api/audit", nil))
	for _, want := range []string{`"ui:instance.root"`, `"user":"root"`, `"root":true`} {
		if !strings.Contains(b, want) {
			t.Errorf("journal sans %s", want)
		}
	}
}
