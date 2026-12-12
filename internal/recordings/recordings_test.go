package recordings

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSessionAsciicast(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r, err := s.Start("dev", "alice", "Alice", 120, 30, false)
	if err != nil {
		t.Fatal(err)
	}
	r.Output([]byte("bonjour \x1b[32mvert\x1b[0m\r\n"))
	r.Input([]byte("mot de passe")) // option désactivée : jamais écrit
	euro := []byte("€")
	r.Output(append([]byte("prix "), euro[:1]...)) // caractère coupé entre deux lectures
	r.Output(euro[1:])
	r.Resize(100, 40)
	if list, _ := s.List(); len(list) != 1 || list[0].State != "running" {
		t.Fatalf("session en cours : %+v", list)
	}
	code := 0
	m, err := r.Close(&code)
	if err != nil || m.State != "done" || m.SHA256 == "" || m.ExitCode == nil {
		t.Fatalf("fin : %+v %v", m, err)
	}
	r.Close(&code) // idempotent

	_, cast, err := s.Get(m.ID)
	if err != nil {
		t.Fatal(err)
	}
	f, _ := os.Open(cast)
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Scan()
	var hdr map[string]any
	if json.Unmarshal(sc.Bytes(), &hdr) != nil || hdr["version"] != float64(2) || hdr["width"] != float64(120) {
		t.Fatalf("en-tête : %s", sc.Text())
	}
	var all string
	var kinds []string
	for sc.Scan() {
		var ev []any
		if err := json.Unmarshal(sc.Bytes(), &ev); err != nil || len(ev) != 3 {
			t.Fatalf("événement : %s %v", sc.Text(), err)
		}
		kinds = append(kinds, ev[1].(string))
		if ev[1] == "o" {
			all += ev[2].(string)
		}
	}
	if !strings.Contains(all, "prix €") || strings.Contains(all, "�") || strings.Contains(all, "passe") {
		t.Fatalf("sortie : %q", all)
	}
	if strings.Join(kinds, "") != "ooor" {
		t.Fatalf("types d'événements : %v", kinds)
	}
	if ok, err := s.Verify(m.ID); err != nil || !ok {
		t.Fatalf("empreinte : %v %v", ok, err)
	}
	// Altération : l'empreinte ne correspond plus.
	os.WriteFile(cast, append([]byte("x"), []byte("altéré")...), 0o600)
	if ok, _ := s.Verify(m.ID); ok {
		t.Fatal("une altération doit être détectée")
	}
	if err := s.Remove(m.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Get(m.ID); err != ErrNotFound {
		t.Fatalf("après suppression : %v", err)
	}
}

func TestSaisieEnregistreeSurOption(t *testing.T) {
	s, _ := Open(t.TempDir())
	r, _ := s.Start("dev", "alice", "Alice", 80, 24, true)
	r.Input([]byte("ls\r"))
	m, _ := r.Close(nil)
	_, cast, _ := s.Get(m.ID)
	b, _ := os.ReadFile(cast)
	if !strings.Contains(string(b), `"i","ls\r"`) || !m.InputRecorded {
		t.Fatalf("saisie : %s", b)
	}
}

func TestInterrompueEtIdentifiantsInvalides(t *testing.T) {
	dir := t.TempDir()
	s, _ := Open(dir)
	r, _ := s.Start("dev", "alice", "Alice", 80, 24, false)
	s2, _ := Open(dir) // « redémarrage » : plus de session active en mémoire
	if list, _ := s2.List(); len(list) != 1 || list[0].State != "interrupted" {
		t.Fatalf("session interrompue : %+v", list)
	}
	r.Close(nil)
	for _, id := range []string{"../etc/passwd", "zz", "", strings.Repeat("a", 12) + "/../x"} {
		if _, _, err := s.Get(id); err != ErrNotFound {
			t.Errorf("Get(%q) = %v", id, err)
		}
	}
	if _, err := s.Start("../x", "u", "U", 80, 24, false); err == nil {
		t.Fatal("nom d'instance invalide accepté")
	}
}

func TestTaillePlafonnee(t *testing.T) {
	s, _ := Open(t.TempDir())
	r, _ := s.Start("dev", "alice", "Alice", 80, 24, false)
	r.meta.Bytes = MaxBytes - 10 // presque plein
	r.Output([]byte(strings.Repeat("x", 100)))
	m, _ := r.Close(nil)
	if !m.Truncated {
		t.Fatal("l'enregistrement doit être marqué tronqué")
	}
}

func TestPurge(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	done, _ := s.Start("dev", "alice", "Alice", 80, 24, false)
	done.Output([]byte("fini\r\n"))
	done.Close(nil)
	live, _ := s.Start("dev", "alice", "Alice", 80, 24, false)
	// Fichiers datés de plus de 10 s : la purge ne les prend pas pour une session qui démarre.
	old := time.Now().Add(-time.Minute)
	files, _ := filepath.Glob(filepath.Join(dir, "*", "*"))
	for _, f := range files {
		os.Chtimes(f, old, old)
	}
	n, freed, err := s.Purge()
	if err != nil || n != 1 || freed <= 0 {
		t.Fatalf("n=%d freed=%d err=%v", n, freed, err)
	}
	list, _ := s.List()
	if len(list) != 1 || list[0].ID != live.ID() {
		t.Fatalf("session en cours non gardée : %+v", list)
	}
	live.Close(nil)
	if n, _, _ := s.Purge(); n != 0 {
		t.Fatalf("fichiers récents purgés : %d", n)
	}
	files, _ = filepath.Glob(filepath.Join(dir, "*", "*"))
	for _, f := range files {
		os.Chtimes(f, old, old)
	}
	if n, _, _ := s.Purge(); n != 1 {
		t.Fatalf("deuxième purge : %d", n)
	}
	if _, err := os.Stat(filepath.Join(dir, "dev")); !os.IsNotExist(err) {
		t.Fatal("dossier d'instance vide gardé")
	}
}
