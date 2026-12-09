package web

import (
	"bufio"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/vLab-BZH/laboxpilot/internal/audit"
)

// sseReader lit un flux Server-Sent Events : renvoie (type, données) de chaque événement.
type sseReader struct{ sc *bufio.Scanner }

func (r sseReader) next(t *testing.T) (string, string) {
	t.Helper()
	typ, data := "", ""
	for r.sc.Scan() {
		line := r.sc.Text()
		switch {
		case line == "":
			if data != "" {
				return typ, data
			}
		case strings.HasPrefix(line, "event: "):
			typ = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			data = strings.TrimPrefix(line, "data: ")
		}
	}
	t.Fatalf("flux interrompu : %v", r.sc.Err())
	return "", ""
}

func TestSuiviJournalEnDirect(t *testing.T) {
	_, s := setup(t)
	s.Mode = "none" // appelant implicite : administrateur
	_ = s.Audit.Append(audit.Event{User: "alice", Tool: "ui:token.create", OK: true})
	_ = s.Audit.Append(audit.Event{TokenName: "ci", Instance: "alpha", Tool: "exec", OK: true})

	ts := httptest.NewServer(http.HandlerFunc(s.streamAudit))
	defer ts.Close()
	resp, err := http.Get(ts.URL + "?n=1")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("Content-Type = %q", ct)
	}
	rd := sseReader{bufio.NewScanner(resp.Body)}

	typ, data := rd.next(t)
	var snap []audit.Event
	if typ != "snapshot" || json.Unmarshal([]byte(data), &snap) != nil || len(snap) != 1 || snap[0].Tool != "exec" {
		t.Fatalf("instantané : %s %s", typ, data)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		code := 2
		time.Sleep(20 * time.Millisecond)
		_ = s.Audit.Append(audit.Event{TokenName: "ci", Instance: "alpha", Tool: "exec", OK: true, ExitCode: &code,
			Args: map[string]any{"command": "apt-get install -y jq", "as_root": true}})
	}()
	typ, data = rd.next(t)
	<-done
	var ev audit.Event
	if typ != "" || json.Unmarshal([]byte(data), &ev) != nil || ev.ExitCode == nil || *ev.ExitCode != 2 || ev.Args["as_root"] != true {
		t.Fatalf("événement en direct : %q %s", typ, data)
	}
}

func TestSuiviJournalFiltreLesDroits(t *testing.T) {
	_, s := setup(t)
	bob := Caller{ID: "bob"}
	if !s.canSeeEvent(bob, audit.Event{User: "bob", Tool: "ui:token.create"}) {
		t.Fatal("bob doit voir ses propres actions")
	}
	if s.canSeeEvent(bob, audit.Event{User: "alice", Tool: "ui:token.create"}) {
		t.Fatal("bob ne doit pas voir les actions d'alice")
	}
	if s.canSeeEvent(bob, audit.Event{TokenName: "x", Instance: "inconnue", Tool: "exec"}) {
		t.Fatal("bob ne doit pas voir une instance qui n'est pas la sienne")
	}
	if !s.canSeeEvent(Caller{ID: "root", Admin: true}, audit.Event{User: "alice"}) {
		t.Fatal("l'administrateur voit tout")
	}
}
