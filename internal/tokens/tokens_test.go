package tokens

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCreateLookupScope(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	secret, info, err := s.Create("claude", []string{"dev"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(secret, "lbp_") || info.Name != "claude" {
		t.Fatalf("secret=%q info=%+v", secret, info)
	}
	tok, ok := s.Lookup(secret)
	if !ok || !tok.Allows("dev") || tok.Allows("autre") {
		t.Fatalf("lookup = %+v %v", tok, ok)
	}
	if _, ok := s.Lookup(secret + "x"); ok {
		t.Fatal("jeton altéré accepté")
	}
	if _, ok := s.Lookup("pas_un_jeton"); ok {
		t.Fatal("préfixe inconnu accepté")
	}
	all, _, _ := s.Create("admin", []string{Any}, 0)
	if tok, _ := s.Lookup(all); !tok.Allows("n'importe-quoi") {
		t.Fatal("la portée * doit tout autoriser")
	}
}

func TestSecretNotStored(t *testing.T) {
	dir := t.TempDir()
	s, _ := Open(dir)
	secret, _, _ := s.Create("x", []string{Any}, 0)
	b, err := os.ReadFile(filepath.Join(dir, ".tokens.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), secret) {
		t.Fatal("le secret est stocké en clair")
	}
	st, _ := os.Stat(filepath.Join(dir, ".tokens.json"))
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("droits = %v", st.Mode().Perm())
	}
}

func TestExpiry(t *testing.T) {
	s, _ := Open(t.TempDir())
	now := time.Now()
	s.now = func() time.Time { return now }
	secret, _, _ := s.Create("court", []string{Any}, time.Hour)
	if _, ok := s.Lookup(secret); !ok {
		t.Fatal("jeton valide refusé")
	}
	s.now = func() time.Time { return now.Add(2 * time.Hour) }
	if _, ok := s.Lookup(secret); ok {
		t.Fatal("jeton expiré accepté")
	}
}

func TestRevokeAndSharedFile(t *testing.T) {
	dir := t.TempDir()
	srv, _ := Open(dir)
	cli, _ := Open(dir) // autre processus (la CLI)
	secret, info, _ := cli.Create("depuis-cli", []string{Any}, 0)
	if _, ok := srv.Lookup(secret); !ok {
		t.Fatal("le serveur ne voit pas le jeton créé par la CLI")
	}
	if err := cli.Revoke(info.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := srv.Lookup(secret); ok {
		t.Fatal("jeton révoqué toujours accepté")
	}
	if err := cli.Revoke(info.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestInvalid(t *testing.T) {
	s, _ := Open(t.TempDir())
	if _, _, err := s.Create("", []string{Any}, 0); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nom vide : %v", err)
	}
	if _, _, err := s.Create("x", nil, 0); !errors.Is(err, ErrInvalid) {
		t.Fatalf("portée vide : %v", err)
	}
}
