package audit

// Les tests du suivi en direct (Follow) sont dans follow_test.go.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, l *Log, tool string) {
	t.Helper()
	code := 0
	if err := l.Append(Event{Instance: "dev", Tool: tool, OK: true, ExitCode: &code, Args: map[string]any{"command": "ls"}}); err != nil {
		t.Fatal(err)
	}
}

func TestChainVerifies(t *testing.T) {
	file := filepath.Join(t.TempDir(), "audit", "audit.jsonl")
	l, err := Open(file)
	if err != nil {
		t.Fatal(err)
	}
	write(t, l, "exec")
	write(t, l, "read_file")
	l.Close()
	if n, err := Verify(file); err != nil || n != 2 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	st, _ := os.Stat(file)
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("droits = %v", st.Mode().Perm())
	}
}

func TestReopenContinuesChain(t *testing.T) {
	file := filepath.Join(t.TempDir(), "a.jsonl")
	l, _ := Open(file)
	write(t, l, "exec")
	l.Close()
	l, err := Open(file)
	if err != nil {
		t.Fatal(err)
	}
	write(t, l, "exec")
	l.Close()
	if n, err := Verify(file); err != nil || n != 2 {
		t.Fatalf("n=%d err=%v", n, err)
	}
}

func TestRead(t *testing.T) {
	file := filepath.Join(t.TempDir(), "a.jsonl")
	l, _ := Open(file)
	for _, tool := range []string{"exec", "read_file", "write_file", "list_dir"} {
		write(t, l, tool)
	}
	l.Close()
	all, err := Read(file, 0)
	if err != nil || len(all) != 4 || all[0].Tool != "exec" {
		t.Fatalf("all=%v err=%v", all, err)
	}
	last, _ := Read(file, 2)
	if len(last) != 2 || last[0].Tool != "write_file" || last[1].Tool != "list_dir" {
		t.Fatalf("last=%v", last)
	}
}

func TestTamperDetected(t *testing.T) {
	file := filepath.Join(t.TempDir(), "a.jsonl")
	l, _ := Open(file)
	write(t, l, "exec")
	write(t, l, "write_file")
	write(t, l, "exec")
	l.Close()
	orig, _ := os.ReadFile(file)
	lines := strings.Split(strings.TrimSpace(string(orig)), "\n")

	// Contenu modifié.
	mod := strings.Replace(string(orig), `"tool":"write_file"`, `"tool":"read_file"`, 1)
	_ = os.WriteFile(file, []byte(mod), 0o600)
	if _, err := Verify(file); err == nil || !strings.Contains(err.Error(), "modifié") {
		t.Fatalf("modification non détectée : %v", err)
	}
	// Entrée supprimée.
	_ = os.WriteFile(file, []byte(lines[0]+"\n"+lines[2]+"\n"), 0o600)
	if _, err := Verify(file); err == nil || !strings.Contains(err.Error(), "chaîne rompue") {
		t.Fatalf("suppression non détectée : %v", err)
	}
	// Une ouverture refuse un journal altéré.
	if _, err := Open(file); err == nil {
		t.Fatal("journal altéré ouvert sans erreur")
	}
}

func TestReset(t *testing.T) {
	file := filepath.Join(t.TempDir(), "audit.jsonl")
	l, err := Open(file)
	if err != nil {
		t.Fatal(err)
	}
	write(t, l, "exec")
	write(t, l, "read_file")
	_, ch, _, err := l.Follow(4)
	if err != nil {
		t.Fatal(err)
	}
	n, err := l.Reset()
	if err != nil || n != 2 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if _, open := <-ch; open {
		t.Fatal("abonné non décroché")
	}
	write(t, l, "exec")
	l.Close()
	if n, err := Verify(file); err != nil || n != 1 {
		t.Fatalf("après purge : n=%d err=%v", n, err)
	}
	// La chaîne neuve se reprend à la réouverture.
	l, err = Open(file)
	if err != nil {
		t.Fatal(err)
	}
	write(t, l, "list_dir")
	l.Close()
	if n, err := Verify(file); err != nil || n != 2 {
		t.Fatalf("réouverture : n=%d err=%v", n, err)
	}
}
