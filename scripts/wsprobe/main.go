// wsprobe vérifie la console web d'un serveur laBoxPilot de bout en bout, comme un
// navigateur : connexion, WebSocket vers le terminal d'une instance, saisie, sortie,
// redimensionnement, fin de session, puis enregistrement (empreinte vérifiée par le serveur).
//
//	go run ./scripts/wsprobe <url> <instance> <utilisateur> <mot de passe>
//
// Sert à scripts/smoke.sh. Chaque ligne est « ok ... » ou « FAIL ... » ; le code de sortie
// est non nul au premier échec. Bibliothèque standard seulement.
package main

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"strings"
	"time"
)

func fail(format string, a ...any) {
	fmt.Printf("FAIL "+format+"\n", a...)
	os.Exit(1)
}

func ok(format string, a ...any) { fmt.Printf("ok "+format+"\n", a...) }

func main() {
	if len(os.Args) != 5 {
		fmt.Fprintln(os.Stderr, "usage : wsprobe <url> <instance> <utilisateur> <mot de passe>")
		os.Exit(2)
	}
	base, inst, user, pass := strings.TrimRight(os.Args[1], "/"), os.Args[2], os.Args[3], os.Args[4]
	u, _ := url.Parse(base)
	jar, _ := cookiejar.New(nil)
	hc := &http.Client{Jar: jar, Timeout: 20 * time.Second}

	body, _ := json.Marshal(map[string]string{"username": user, "password": pass})
	resp, err := hc.Post(base+"/auth/local/login", "application/json", bytes.NewReader(body))
	if err != nil || resp.StatusCode != 200 {
		fail("connexion à l'interface : %v %v", err, resp)
	}
	resp.Body.Close()
	ok("connexion à l'interface")

	conn, err := net.DialTimeout("tcp", u.Host, 5*time.Second)
	if err != nil {
		fail("connexion TCP : %v", err)
	}
	defer conn.Close()
	k := make([]byte, 16)
	rand.Read(k)
	req, _ := http.NewRequest("GET", base+"/api/instances/"+inst+"/console?cols=100&rows=30", nil)
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Sec-WebSocket-Version", "13")
	req.Header.Set("Sec-WebSocket-Key", base64.StdEncoding.EncodeToString(k))
	req.Header.Set("Origin", base)
	for _, c := range jar.Cookies(u) {
		req.AddCookie(c)
	}
	if err := req.Write(conn); err != nil {
		fail("requête WebSocket : %v", err)
	}
	br := bufio.NewReader(conn)
	r, err := http.ReadResponse(br, req)
	if err != nil || r.StatusCode != 101 {
		var b []byte
		if r != nil {
			b, _ = io.ReadAll(io.LimitReader(r.Body, 300))
		}
		fail("poignée de main WebSocket : %v %s", err, b)
	}
	ok("WebSocket ouvert (101)")

	send := func(op byte, p []byte) {
		var b bytes.Buffer
		b.WriteByte(0x80 | op)
		b.WriteByte(0x80 | byte(len(p)))
		mask := []byte{5, 6, 7, 8}
		b.Write(mask)
		for i, c := range p {
			b.WriteByte(c ^ mask[i%4])
		}
		conn.Write(b.Bytes())
	}
	var out strings.Builder
	readUntil := func(want string, d time.Duration) bool {
		conn.SetReadDeadline(time.Now().Add(d))
		for !strings.Contains(out.String(), want) {
			var h [2]byte
			if _, err := io.ReadFull(br, h[:]); err != nil {
				return false
			}
			n := int(h[1] & 0x7F)
			switch n {
			case 126:
				var l [2]byte
				io.ReadFull(br, l[:])
				n = int(binary.BigEndian.Uint16(l[:]))
			case 127:
				var l [8]byte
				io.ReadFull(br, l[:])
				n = int(binary.BigEndian.Uint64(l[:]))
			}
			p := make([]byte, n)
			if _, err := io.ReadFull(br, p); err != nil {
				return false
			}
			switch h[0] & 0x0F {
			case 0x2:
				out.Write(p)
			case 0x8:
				return false
			}
		}
		return true
	}

	if !readUntil("$ ", 10*time.Second) {
		fail("invite du shell non reçue : %q", out.String())
	}
	ok("invite du shell reçue")
	send(0x2, []byte("echo MARQUEUR-$((6*7)); id -un; pwd\r"))
	if !readUntil("MARQUEUR-42", 10*time.Second) || !readUntil("/work", 5*time.Second) || !strings.Contains(out.String(), "agent") {
		fail("sortie de la commande : %q", out.String())
	}
	ok("commande exécutée en tant qu'agent dans /work")
	send(0x1, []byte(`{"type":"resize","cols":132,"rows":40}`))
	send(0x2, []byte("echo COLS-$(tput cols)\r"))
	if !readUntil("COLS-132", 10*time.Second) {
		fail("redimensionnement non pris en compte : %q", out.String())
	}
	ok("redimensionnement du terminal")
	send(0x2, []byte("exit\r"))
	readUntil("\x00jamais", 5*time.Second) // lit jusqu'à la fermeture par le serveur
	ok("session terminée par le shell")

	var recs []struct {
		ID       string `json:"id"`
		Instance string `json:"instance"`
		State    string `json:"state"`
		SHA256   string `json:"sha256"`
	}
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := hc.Get(base + "/api/recordings")
		if err == nil {
			recs = nil
			json.NewDecoder(resp.Body).Decode(&recs)
			resp.Body.Close()
			if len(recs) > 0 && recs[0].State == "done" {
				break
			}
		}
		time.Sleep(300 * time.Millisecond)
	}
	if len(recs) == 0 || recs[0].State != "done" || recs[0].SHA256 == "" || recs[0].Instance != inst {
		fail("enregistrement : %+v", recs)
	}
	ok("enregistrement terminé avec empreinte")
	resp, err = hc.Get(base + "/api/recordings/" + recs[0].ID + "/verify")
	var v struct {
		OK bool `json:"ok"`
	}
	if err == nil {
		json.NewDecoder(resp.Body).Decode(&v)
		resp.Body.Close()
	}
	if !v.OK {
		fail("empreinte de l'enregistrement non vérifiée")
	}
	ok("empreinte de l'enregistrement vérifiée")
	resp, err = hc.Get(base + "/api/recordings/" + recs[0].ID + "/cast")
	if err != nil {
		fail("lecture du .cast : %v", err)
	}
	cast, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(cast), `"version":2`) || !strings.Contains(string(cast), "MARQUEUR-42") {
		fail(".cast : %.200s", cast)
	}
	ok("enregistrement rejouable (asciicast v2, contient la sortie)")
}
