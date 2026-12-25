package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/vLab-BZH/laboxpilot/internal/audit"
)

// Routes standard (vBlogLib/stdapi) : champs propres à laBoxPilot dans /api/me,
// profil du compte, journal des actions d'administration (sans mot de passe).
func TestRoutesStandard(t *testing.T) {
	ts, _ := setup(t)
	admin := newClient(t, ts.URL)
	admin.want(201, "POST", "/auth/local/register", map[string]string{"username": "alice", "name": "Alice", "password": "motdepasse-alice"})

	var me meResponse
	json.Unmarshal(admin.want(200, "GET", "/api/me", nil), &me)
	if me.Title != "laBoxPilot" || me.Version != "test" || me.PublicURL != "http://x" || !me.Console ||
		len(me.Tools) == 0 || !me.CanChangePW || me.Logout != "/auth/logout" {
		t.Fatalf("/api/me : %+v", me)
	}

	admin.want(204, "PATCH", "/api/account", map[string]string{"name": "Alice B."})
	json.Unmarshal(admin.want(200, "GET", "/api/me", nil), &me)
	if me.User == nil || me.User.Name != "Alice B." {
		t.Fatalf("profil non modifié : %+v", me.User)
	}

	admin.want(201, "POST", "/api/admin/users", map[string]string{"username": "bob", "name": "Bob", "password": "motdepasse-bob-1", "role": "user"})
	admin.want(400, "POST", "/api/admin/users", map[string]string{"username": "bob", "name": "Bob", "password": "motdepasse-bob-1"})
	admin.want(200, "PATCH", "/api/admin/users/bob", map[string]string{"password": "motdepasse-bob-2"})
	bob := login(t, ts.URL, "bob", "motdepasse-bob-2")
	bob.want(403, "POST", "/api/admin/users", map[string]string{"username": "eve", "password": "motdepasse-eve-1"})
	admin.want(204, "DELETE", "/api/admin/users/bob", nil)

	raw := admin.want(200, "GET", "/api/audit", nil)
	if strings.Contains(string(raw), "motdepasse") {
		t.Fatal("un mot de passe est arrivé dans le journal")
	}
	var evs []audit.Event
	json.Unmarshal(raw, &evs)
	got := map[string]int{}
	failed := 0
	for _, e := range evs {
		if strings.HasPrefix(e.Tool, "ui:user.") {
			got[e.Tool]++
			if e.User != "alice" {
				t.Fatalf("action d'un non-administrateur journalisée : %+v", e)
			}
			if !e.OK {
				failed++
			}
		}
	}
	if got["ui:user.create"] != 2 || got["ui:user.update"] != 1 || got["ui:user.delete"] != 1 || failed != 1 {
		t.Fatalf("journal des comptes : %v (échecs %d)", got, failed)
	}
}

// Le journal voit ce que stdapi applique : clés en majuscules comprises, et un
// corps de plus de 1 Mio est refusé au lieu d'agir sans trace.
func TestAuditComptesSansEchappatoire(t *testing.T) {
	ts, _ := setup(t)
	admin := newClient(t, ts.URL)
	admin.want(201, "POST", "/auth/local/register", map[string]string{"username": "alice", "name": "Alice", "password": "motdepasse-alice"})

	admin.want(201, "POST", "/api/admin/users", map[string]string{"Username": "carol", "Password": "motdepasse-carol", "Role": "admin"})
	big := json.RawMessage(`{"username":"dave","password":"motdepasse-dave-1"}`)
	padded := append(append([]byte{}, big...), bytes.Repeat([]byte(" "), 1<<20)...)
	req, _ := http.NewRequest("POST", ts.URL+"/api/admin/users", bytes.NewReader(padded))
	resp, err := admin.c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Fatalf("corps de plus de 1 Mio : %d, attendu 400", resp.StatusCode)
	}
	if list := admin.want(200, "GET", "/api/admin/users", nil); strings.Contains(string(list), "dave") {
		t.Fatal("compte créé par un corps trop gros")
	}

	var evs []audit.Event
	json.Unmarshal(admin.want(200, "GET", "/api/audit", nil), &evs)
	for _, e := range evs {
		if e.Tool == "ui:user.create" && e.Args["user"] == "carol" && e.Args["role"] == "admin" {
			return
		}
	}
	t.Fatalf("création de carol en administratrice absente du journal : %+v", evs)
}
