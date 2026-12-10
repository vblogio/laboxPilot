package mcp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vLab-BZH/laboxpilot/internal/audit"
	"github.com/vLab-BZH/laboxpilot/internal/docker"
	"github.com/vLab-BZH/laboxpilot/internal/instances"
	"github.com/vLab-BZH/laboxpilot/internal/tokens"
)

type fakeRunner struct {
	execs   []docker.ExecOpts
	execRes func(o docker.ExecOpts) *docker.ExecResult
	files   map[string][]byte
	puts    map[string][]byte
	putMode int64
	putUID  int
}

func (f *fakeRunner) Exec(_ context.Context, _ string, o docker.ExecOpts) (*docker.ExecResult, error) {
	f.execs = append(f.execs, o)
	if f.execRes != nil {
		return f.execRes(o), nil
	}
	return &docker.ExecResult{}, nil
}

func (f *fakeRunner) PutFile(_ context.Context, _, file string, data []byte, mode int64, uid, _ int) error {
	if f.puts == nil {
		f.puts = map[string][]byte{}
	}
	f.puts[file], f.putMode, f.putUID = data, mode, uid
	return nil
}

func (f *fakeRunner) GetFile(_ context.Context, _, file string, max int64) ([]byte, error) {
	b, ok := f.files[file]
	if !ok {
		return nil, &docker.Error{Status: 404, Message: "absent"}
	}
	if int64(len(b)) > max {
		return nil, docker.ErrTooLarge
	}
	return b, nil
}

type fakeInstances map[string]instances.Instance

func (f fakeInstances) Get(n string) (instances.Instance, bool) { i, ok := f[n]; return i, ok }

type env struct {
	srv    *Server
	run    *fakeRunner
	secret string
	audit  string
}

func setup(t *testing.T, scope ...string) *env {
	t.Helper()
	dir := t.TempDir()
	tk, err := tokens.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(scope) == 0 {
		scope = []string{"dev"}
	}
	secret, _, err := tk.Create("claude", scope, 0)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "audit.jsonl")
	al, err := audit.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { al.Close() })
	run := &fakeRunner{files: map[string][]byte{}}
	return &env{
		srv: &Server{
			Instances: fakeInstances{
				"dev":    {Name: "dev", Distro: "debian", MemoryMB: 2048, CPUs: 2},
				"ro":     {Name: "ro", Distro: "ubuntu", MemoryMB: 512, CPUs: 1, Tools: []string{"read_file"}},
				"zero":   {Name: "zero"},
				"rootok": {Name: "rootok", Distro: "debian", MemoryMB: 2048, CPUs: 2, Root: true, RootCaps: true},
			},
			Runner: run, Tokens: tk, Audit: al, Version: "test",
		},
		run: run, secret: secret, audit: file,
	}
}

func (e *env) rpc(t *testing.T, instance, secret, method string, params any) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	r := httptest.NewRequest(http.MethodPost, "/mcp/"+instance, bytes.NewReader(body))
	r.SetPathValue("instance", instance)
	if secret != "" {
		r.Header.Set("Authorization", "Bearer "+secret)
	}
	w := httptest.NewRecorder()
	e.srv.ServeHTTP(w, r)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w, out
}

func (e *env) tool(t *testing.T, instance, name string, args any) map[string]any {
	t.Helper()
	_, out := e.rpc(t, instance, e.secret, "tools/call", map[string]any{"name": name, "arguments": args})
	res, _ := out["result"].(map[string]any)
	if res == nil {
		t.Fatalf("pas de résultat : %v", out)
	}
	return res
}

func isErr(res map[string]any) bool { b, _ := res["isError"].(bool); return b }

func errText(res map[string]any) string {
	c, _ := res["content"].([]any)
	if len(c) == 0 {
		return ""
	}
	return c[0].(map[string]any)["text"].(string)
}

func TestAuth(t *testing.T) {
	e := setup(t)
	if w, _ := e.rpc(t, "dev", "", "ping", nil); w.Code != 401 || w.Header().Get("WWW-Authenticate") == "" {
		t.Fatalf("sans jeton : %d", w.Code)
	}
	if w, _ := e.rpc(t, "dev", "lbp_faux", "ping", nil); w.Code != 401 {
		t.Fatalf("faux jeton : %d", w.Code)
	}
	if w, _ := e.rpc(t, "ro", e.secret, "ping", nil); w.Code != 403 {
		t.Fatalf("hors portée : %d", w.Code)
	}
	all := setup(t, tokens.Any)
	if w, _ := all.rpc(t, "absente", all.secret, "ping", nil); w.Code != 404 {
		t.Fatalf("instance inconnue : %d", w.Code)
	}
	r := httptest.NewRequest(http.MethodGet, "/mcp/dev", nil)
	w := httptest.NewRecorder()
	e.srv.ServeHTTP(w, r)
	if w.Code != 405 {
		t.Fatalf("GET : %d", w.Code)
	}
}

func TestInitializeAndList(t *testing.T) {
	e := setup(t, tokens.Any)
	_, out := e.rpc(t, "dev", e.secret, "initialize", map[string]any{"protocolVersion": "2025-06-18"})
	r := out["result"].(map[string]any)
	if r["protocolVersion"] != "2025-06-18" || !strings.Contains(r["instructions"].(string), "dev") {
		t.Fatalf("initialize = %v", r)
	}
	_, out = e.rpc(t, "dev", e.secret, "tools/list", nil)
	if n := len(out["result"].(map[string]any)["tools"].([]any)); n != 4 {
		t.Fatalf("outils de dev : %d", n)
	}
	_, out = e.rpc(t, "ro", e.secret, "tools/list", nil)
	tl := out["result"].(map[string]any)["tools"].([]any)
	if len(tl) != 1 || tl[0].(map[string]any)["name"] != "read_file" {
		t.Fatalf("outils de ro : %v", tl)
	}
}

// Message de vBlogLib/mcp (Server.Enabled) : « outil non autorisé : <nom> ».
func TestDisabledToolRefused(t *testing.T) {
	e := setup(t, tokens.Any)
	res := e.tool(t, "ro", "exec", map[string]any{"command": "id"})
	if !isErr(res) || !strings.Contains(errText(res), "non autorisé : exec") {
		t.Fatalf("exec accepté sur une instance qui l'interdit : %v", res)
	}
	if len(e.run.execs) != 0 {
		t.Fatal("la commande a été lancée")
	}
}

func TestExec(t *testing.T) {
	e := setup(t)
	e.run.execRes = func(o docker.ExecOpts) *docker.ExecResult {
		return &docker.ExecResult{Stdout: "agent\n", ExitCode: 0}
	}
	res := e.tool(t, "dev", "exec", map[string]any{"command": "whoami", "timeout_seconds": 30})
	if isErr(res) {
		t.Fatal(errText(res))
	}
	sc := res["structuredContent"].(map[string]any)
	if sc["stdout"] != "agent\n" || sc["exit_code"].(float64) != 0 || sc["timed_out"] != false {
		t.Fatalf("résultat = %v", sc)
	}
	o := e.run.execs[0]
	want := []string{"timeout", "-k", "5", "30", "bash", "-lc", "whoami"}
	if strings.Join(o.Cmd, "|") != strings.Join(want, "|") || o.User != "agent" || o.WorkDir != "/work" {
		t.Fatalf("exec = %+v", o)
	}
	// cwd relatif : sous /work.
	e.tool(t, "dev", "exec", map[string]any{"command": "ls", "cwd": "src"})
	if e.run.execs[1].WorkDir != "/work/src" {
		t.Fatalf("cwd = %q", e.run.execs[1].WorkDir)
	}
}

func TestExecArgs(t *testing.T) {
	e := setup(t)
	for _, args := range []map[string]any{
		{"command": ""},
		{"command": "x", "timeout_seconds": 100000},
		{"command": "x", "timeout_seconds": -1},
		{"command": strings.Repeat("a", maxCommand+1)},
	} {
		if res := e.tool(t, "dev", "exec", args); !isErr(res) {
			t.Errorf("arguments acceptés : %v", args)
		}
	}
	if len(e.run.execs) != 0 {
		t.Fatal("une commande invalide a été lancée")
	}
}

func TestPathConfinement(t *testing.T) {
	e := setup(t)
	e.run.files["/work/ok.txt"] = []byte("salut")
	for _, p := range []string{"../etc/passwd", "/etc/passwd", "/work/../etc/shadow", "a/../../root", "", "/workbench/x"} {
		for _, tool := range []string{"read_file", "list_dir"} {
			if p == "" && tool == "list_dir" {
				continue // vide : /work par défaut
			}
			if res := e.tool(t, "dev", tool, map[string]any{"path": p}); !isErr(res) {
				t.Errorf("%s accepte %q", tool, p)
			}
		}
		if res := e.tool(t, "dev", "write_file", map[string]any{"path": p, "content": "x"}); !isErr(res) {
			t.Errorf("write_file accepte %q", p)
		}
	}
	if len(e.run.puts) != 0 {
		t.Fatalf("écritures hors /work : %v", e.run.puts)
	}
	res := e.tool(t, "dev", "read_file", map[string]any{"path": "ok.txt"})
	if isErr(res) || res["structuredContent"].(map[string]any)["content"] != "salut" {
		t.Fatalf("lecture relative : %v", res)
	}
}

func TestReadFileBinaryAndTruncate(t *testing.T) {
	e := setup(t)
	e.run.files["/work/bin"] = []byte{0xff, 0xfe, 0x00, 0x01}
	e.run.files["/work/long"] = []byte("é" + strings.Repeat("a", 10))
	e.run.files["/work/ctl"] = []byte{1, 2, 3} // UTF-8 valide mais octets de contrôle
	e.run.files["/work/log"] = []byte("\x1b[32mok\x1b[0m\n\tfini\r\n")
	if sc := e.tool(t, "dev", "read_file", map[string]any{"path": "ctl"})["structuredContent"].(map[string]any); sc["encoding"] != "base64" || sc["content"] != "AQID" {
		t.Fatalf("octets de contrôle = %v", sc)
	}
	if sc := e.tool(t, "dev", "read_file", map[string]any{"path": "log"})["structuredContent"].(map[string]any); sc["encoding"] != "utf-8" {
		t.Fatalf("journal coloré = %v", sc)
	}
	sc := e.tool(t, "dev", "read_file", map[string]any{"path": "bin"})["structuredContent"].(map[string]any)
	if sc["encoding"] != "base64" || sc["content"] != base64.StdEncoding.EncodeToString([]byte{0xff, 0xfe, 0, 1}) {
		t.Fatalf("binaire = %v", sc)
	}
	// Coupe au milieu du « é » (2 octets) : doit rester du texte.
	sc = e.tool(t, "dev", "read_file", map[string]any{"path": "long", "max_bytes": 1})["structuredContent"].(map[string]any)
	if sc["truncated"] != true || sc["encoding"] != "utf-8" {
		t.Fatalf("troncature = %v", sc)
	}
	if res := e.tool(t, "dev", "read_file", map[string]any{"path": "absent"}); !isErr(res) || !strings.Contains(errText(res), "introuvable") {
		t.Fatalf("absent = %v", res)
	}
}

func TestWriteFile(t *testing.T) {
	e := setup(t)
	res := e.tool(t, "dev", "write_file", map[string]any{"path": "src/a.sh", "content": "#!/bin/sh\n", "mode": "0755"})
	if isErr(res) {
		t.Fatal(errText(res))
	}
	if string(e.run.puts["/work/src/a.sh"]) != "#!/bin/sh\n" || e.run.putMode != 0o755 || e.run.putUID != 1000 {
		t.Fatalf("put = %v mode=%o uid=%d", e.run.puts, e.run.putMode, e.run.putUID)
	}
	if got := strings.Join(e.run.execs[0].Cmd, " "); got != "mkdir -p -- /work/src" {
		t.Fatalf("mkdir = %q", got)
	}
	// base64
	e.tool(t, "dev", "write_file", map[string]any{"path": "b", "content": base64.StdEncoding.EncodeToString([]byte{1, 2, 3}), "encoding": "base64"})
	if string(e.run.puts["/work/b"]) != "\x01\x02\x03" {
		t.Fatalf("base64 = %v", e.run.puts["/work/b"])
	}
	// Arguments invalides.
	for _, a := range []map[string]any{
		{"path": "x", "content": "!!", "encoding": "base64"},
		{"path": "x", "content": "x", "encoding": "latin1"},
		{"path": "x", "content": "x", "mode": "0999"},
		{"path": "x", "content": "x", "mode": "7777"},
		{"path": "/work", "content": "x"},
	} {
		if r := e.tool(t, "dev", "write_file", a); !isErr(r) {
			t.Errorf("accepté : %v", a)
		}
	}
	// overwrite:false et fichier existant (test -e réussit : code 1 de « test ! -e »).
	e.run.execRes = func(o docker.ExecOpts) *docker.ExecResult {
		if o.Cmd[0] == "test" {
			return &docker.ExecResult{ExitCode: 1}
		}
		return &docker.ExecResult{}
	}
	delete(e.run.puts, "/work/exist")
	if r := e.tool(t, "dev", "write_file", map[string]any{"path": "exist", "content": "x", "overwrite": false}); !isErr(r) || !strings.Contains(errText(r), "existe déjà") {
		t.Fatalf("overwrite:false = %v", r)
	}
	if _, ok := e.run.puts["/work/exist"]; ok {
		t.Fatal("fichier écrit malgré overwrite:false")
	}
}

func TestListDir(t *testing.T) {
	e := setup(t)
	e.run.execRes = func(o docker.ExecOpts) *docker.ExecResult {
		return &docker.ExecResult{Stdout: "d\t4096\t1700000000.5\tsrc\x00f\t12\t1700000100.0\tnotes avec\ttab.txt\x00l\t3\t1700000200.0\tlien\x00"}
	}
	sc := e.tool(t, "dev", "list_dir", map[string]any{})["structuredContent"].(map[string]any)
	es := sc["entries"].([]any)
	if len(es) != 3 {
		t.Fatalf("entrées = %v", es)
	}
	first := es[0].(map[string]any)
	if first["name"] != "lien" || first["type"] != "symlink" {
		t.Fatalf("tri ou type : %v", first)
	}
	if es[1].(map[string]any)["name"] != "notes avec\ttab.txt" {
		t.Fatalf("nom avec tabulation : %v", es[1])
	}
	cmd := e.run.execs[0].Cmd
	if cmd[0] != "find" || cmd[1] != "/work" {
		t.Fatalf("find = %v", cmd)
	}
}

func TestAuditRecordsCallsWithoutContent(t *testing.T) {
	e := setup(t)
	e.run.execRes = func(o docker.ExecOpts) *docker.ExecResult { return &docker.ExecResult{ExitCode: 2} }
	e.tool(t, "dev", "exec", map[string]any{"command": "false"})
	e.tool(t, "dev", "write_file", map[string]any{"path": "secret.txt", "content": "MOT-DE-PASSE-SECRET"})
	e.tool(t, "dev", "read_file", map[string]any{"path": "../etc/passwd"})
	n, err := audit.Verify(e.audit)
	if err != nil || n != 3 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	b := readFile2(t, e.audit)
	if strings.Contains(b, "MOT-DE-PASSE-SECRET") {
		t.Fatal("le contenu d'un fichier est dans le journal")
	}
	for _, want := range []string{`"tokenName":"claude"`, `"tool":"exec"`, `"exitCode":2`, `"ok":false`} {
		if !strings.Contains(b, want) {
			t.Errorf("journal sans %s", want)
		}
	}
}

func readFile2(t *testing.T, f string) string {
	t.Helper()
	b, err := os.ReadFile(f)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestBadJSONRPC(t *testing.T) {
	e := setup(t)
	r := httptest.NewRequest(http.MethodPost, "/mcp/dev", strings.NewReader(`{"nope":`))
	r.SetPathValue("instance", "dev")
	r.Header.Set("Authorization", "Bearer "+e.secret)
	w := httptest.NewRecorder()
	e.srv.ServeHTTP(w, r)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if out["error"] == nil {
		t.Fatalf("erreur JSON-RPC attendue : %s", w.Body.String())
	}
	if _, out := e.rpc(t, "dev", e.secret, "nimporte/quoi", nil); out["error"] == nil {
		t.Fatal("méthode inconnue acceptée")
	}
}

func TestExecAsRoot(t *testing.T) {
	e := setup(t, tokens.Any)
	// Instance sans accès root : refusé, rien n'est lancé, pas d'as_root dans le schéma.
	res := e.tool(t, "dev", "exec", map[string]any{"command": "apt-get install -y jq", "as_root": true})
	if !isErr(res) || !strings.Contains(errText(res), "root") || len(e.run.execs) != 0 {
		t.Fatalf("as_root accepté sans accès root : %v", res)
	}
	schema := func(inst string) map[string]any {
		_, out := e.rpc(t, inst, e.secret, "tools/list", nil)
		for _, d := range out["result"].(map[string]any)["tools"].([]any) {
			if d.(map[string]any)["name"] == "exec" {
				return d.(map[string]any)["inputSchema"].(map[string]any)["properties"].(map[string]any)
			}
		}
		t.Fatal("exec absent")
		return nil
	}
	if _, ok := schema("dev")["as_root"]; ok {
		t.Fatal("as_root proposé sur une instance sans accès root")
	}
	if _, ok := schema("rootok")["as_root"]; !ok {
		t.Fatal("as_root absent du schéma")
	}
	_, out := e.rpc(t, "rootok", e.secret, "initialize", nil)
	if !strings.Contains(out["result"].(map[string]any)["instructions"].(string), "as_root") {
		t.Fatal("instructions sans mention de l'accès root")
	}
	// Instance avec accès root : root si demandé, agent sinon.
	if res := e.tool(t, "rootok", "exec", map[string]any{"command": "apt-get update", "as_root": true}); isErr(res) {
		t.Fatal(errText(res))
	}
	e.tool(t, "rootok", "exec", map[string]any{"command": "id"})
	if e.run.execs[0].User != "root" || e.run.execs[1].User != "agent" {
		t.Fatalf("utilisateurs = %q, %q", e.run.execs[0].User, e.run.execs[1].User)
	}
	if b := readFile2(t, e.audit); !strings.Contains(b, `"as_root":true`) {
		t.Fatal("as_root absent du journal")
	}
}
