package docker

import (
	"context"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
)

// Commit refusé faute de contenu de l'image d'origine (magasin containerd) :
// repli export/import avec la configuration du conteneur.
func TestCommitFallsBackToExportImport(t *testing.T) {
	var calls []string
	var changes []string
	var imported string
	c := NewWithTransport(rtFunc(func(r *http.Request) (*http.Response, error) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		switch {
		case r.URL.Path == "/commit":
			return reply(404, `{"message":"NotFound: content digest sha256:5f39: not found"}`), nil
		case r.URL.Path == "/containers/laboxpilot-dev/json":
			return reply(200, `{"State":{"Running":true},"Config":{"User":"root","Env":["PATH=/bin","A=b c"],"Cmd":["sleep","infinity"],"Entrypoint":null,"WorkingDir":"/work","Labels":{"laboxpilot.packages":"git curl"}}}`), nil
		case r.URL.Path == "/containers/laboxpilot-dev/export":
			return reply(200, "TARDATA"), nil
		case r.URL.Path == "/images/create":
			b, _ := io.ReadAll(r.Body)
			imported = string(b)
			changes = r.URL.Query()["changes"]
			if r.URL.Query().Get("fromSrc") != "-" || r.URL.Query().Get("repo") != "laboxpilot-snap/dev" || r.URL.Query().Get("tag") != "t1" {
				t.Errorf("import : %v", r.URL.Query())
			}
			return reply(200, `{"status":"sha256:abc"}`+"\n"), nil
		case r.URL.Path == "/images/laboxpilot-snap/dev:t1/json":
			return reply(200, `{"Id":"sha256:abc"}`), nil
		}
		return reply(204, ""), nil
	}))
	id, err := c.Commit(context.Background(), "laboxpilot-dev", "laboxpilot-snap/dev", "t1", map[string]string{"laboxpilot.snapshot.note": `a "b"`})
	if err != nil || id != "sha256:abc" || imported != "TARDATA" {
		t.Fatalf("id = %q, err = %v, import = %q", id, err, imported)
	}
	want := []string{"USER root", "WORKDIR /work", `ENV PATH="/bin"`, `ENV A="b c"`, `CMD ["sleep","infinity"]`,
		`LABEL "laboxpilot.packages"="git curl"`, `LABEL "laboxpilot.snapshot.note"="a \"b\""`}
	if !slices.Equal(changes, want) {
		t.Fatalf("changes = %q", changes)
	}
	// Pause pendant l'export, reprise ensuite.
	if !slices.Contains(calls, "POST /containers/laboxpilot-dev/pause") || !slices.Contains(calls, "POST /containers/laboxpilot-dev/unpause") {
		t.Fatalf("appels = %v", calls)
	}
}

// Refus du proxy (403) ou conteneur absent : pas de repli.
func TestCommitNoFallback(t *testing.T) {
	for _, body := range []struct {
		status int
		msg    string
	}{{403, "Forbidden"}, {404, "No such container: x"}} {
		n := 0
		c := NewWithTransport(rtFunc(func(r *http.Request) (*http.Response, error) {
			n++
			return reply(body.status, `{"message":"`+body.msg+`"}`), nil
		}))
		if _, err := c.Commit(context.Background(), "x", "r", "t", nil); err == nil || n != 1 || !strings.Contains(err.Error(), body.msg) {
			t.Fatalf("%d : err = %v, appels = %d", body.status, err, n)
		}
	}
}

// Erreur dans le flux de l'import (statut 200) : remontée.
func TestImportStreamError(t *testing.T) {
	c := NewWithTransport(rtFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/commit":
			return reply(500, `{"message":"boom"}`), nil
		case "/containers/x/json":
			return reply(200, `{"State":{"Running":false},"Config":{}}`), nil
		case "/containers/x/export":
			return reply(200, "TAR"), nil
		case "/images/create":
			io.Copy(io.Discard, r.Body)
			return reply(200, `{"status":"Importing"}`+"\n"+`{"error":"disque plein"}`), nil
		}
		return reply(204, ""), nil
	}))
	if _, err := c.Commit(context.Background(), "x", "r", "t", nil); err == nil || !strings.Contains(err.Error(), "disque plein") || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v", err)
	}
}
