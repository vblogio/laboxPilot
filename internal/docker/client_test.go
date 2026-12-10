package docker

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func reply(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}
}

func frame(stream byte, s string) []byte {
	h := make([]byte, 8)
	h[0] = stream
	binary.BigEndian.PutUint32(h[4:], uint32(len(s)))
	return append(h, s...)
}

func TestDemux(t *testing.T) {
	var b bytes.Buffer
	b.Write(frame(1, "hello "))
	b.Write(frame(2, "oops"))
	b.Write(frame(1, "world"))
	out, errb, trunc, err := demux(&b, 100)
	if err != nil || string(out) != "hello world" || string(errb) != "oops" || trunc {
		t.Fatalf("demux = %q %q %v %v", out, errb, trunc, err)
	}
}

func TestDemuxTruncates(t *testing.T) {
	var b bytes.Buffer
	b.Write(frame(1, "0123456789"))
	b.Write(frame(1, "abcdef"))
	out, _, trunc, err := demux(&b, 12)
	if err != nil || string(out) != "0123456789ab" || !trunc {
		t.Fatalf("demux = %q %v %v", out, trunc, err)
	}
}

func TestExec(t *testing.T) {
	var created map[string]any
	c := NewWithTransport(rtFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.Method == "POST" && r.URL.Path == "/containers/laboxpilot-dev/exec":
			_ = json.NewDecoder(r.Body).Decode(&created)
			return reply(201, `{"Id":"e1"}`), nil
		case r.Method == "POST" && r.URL.Path == "/exec/e1/start":
			return reply(200, string(frame(1, "ok\n"))+string(frame(2, "warn\n"))), nil
		case r.Method == "GET" && r.URL.Path == "/exec/e1/json":
			return reply(200, `{"Running":false,"ExitCode":3}`), nil
		}
		t.Errorf("requête inattendue : %s %s", r.Method, r.URL)
		return reply(500, ""), nil
	}))
	res, err := c.Exec(context.Background(), "laboxpilot-dev", ExecOpts{Cmd: []string{"echo", "ok"}, User: "agent", WorkDir: "/work"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Stdout != "ok\n" || res.Stderr != "warn\n" || res.ExitCode != 3 {
		t.Fatalf("résultat = %+v", res)
	}
	if created["User"] != "agent" || created["WorkingDir"] != "/work" {
		t.Fatalf("création = %v", created)
	}
}

func TestErrors(t *testing.T) {
	c := NewWithTransport(rtFunc(func(r *http.Request) (*http.Response, error) {
		return reply(404, `{"message":"No such container: x"}`), nil
	}))
	_, err := c.Inspect(context.Background(), "x")
	if !IsNotFound(err) || !strings.Contains(err.Error(), "No such container") {
		t.Fatalf("err = %v", err)
	}
	// Supprimer un conteneur absent n'est pas une erreur.
	if err := c.RemoveContainer(context.Background(), "x", true); err != nil {
		t.Fatal(err)
	}
}

func TestStartAlreadyRunning(t *testing.T) {
	c := NewWithTransport(rtFunc(func(r *http.Request) (*http.Response, error) { return reply(304, ""), nil }))
	if err := c.StartContainer(context.Background(), "x"); err != nil {
		t.Fatal(err)
	}
}

func TestCreateContainerIsHardened(t *testing.T) {
	var body map[string]any
	c := NewWithTransport(rtFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Query().Get("name") != "laboxpilot-dev" {
			t.Errorf("nom = %q", r.URL.Query().Get("name"))
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		return reply(201, `{"Id":"abc"}`), nil
	}))
	id, err := c.CreateContainer(context.Background(), "laboxpilot-dev", Spec{Image: "img", User: "agent", Network: "net", Cmd: []string{"sleep", "infinity"}})
	if err != nil || id != "abc" {
		t.Fatalf("id=%q err=%v", id, err)
	}
	h := body["HostConfig"].(map[string]any)
	if h["CapDrop"].([]any)[0] != "ALL" || h["SecurityOpt"].([]any)[0] != "no-new-privileges:true" || h["Init"] != true {
		t.Fatalf("HostConfig non durci : %v", h)
	}
	if h["Privileged"] != nil {
		t.Fatal("Privileged ne doit jamais être positionné")
	}
}

func TestPutFileBuildsTar(t *testing.T) {
	c := NewWithTransport(rtFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method != "PUT" || r.URL.Query().Get("path") != "/work/dir" {
			t.Errorf("requête = %s %s", r.Method, r.URL)
		}
		tr := tar.NewReader(r.Body)
		h, err := tr.Next()
		if err != nil || h.Name != "a.txt" || h.Uid != 1000 || h.Mode != 0o644 {
			t.Errorf("en-tête = %+v err=%v", h, err)
		}
		b, _ := io.ReadAll(tr)
		if string(b) != "contenu" {
			t.Errorf("contenu = %q", b)
		}
		return reply(200, ""), nil
	}))
	if err := c.PutFile(context.Background(), "laboxpilot-dev", "/work/dir/a.txt", []byte("contenu"), 0o644, 1000, 1000); err != nil {
		t.Fatal(err)
	}
}

func tarOf(h *tar.Header, data string) string {
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	_ = tw.WriteHeader(h)
	_, _ = tw.Write([]byte(data))
	_ = tw.Close()
	return b.String()
}

func TestGetFile(t *testing.T) {
	c := NewWithTransport(rtFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Query().Get("path") {
		case "/work/a":
			return reply(200, tarOf(&tar.Header{Name: "a", Size: 2, Mode: 0o644, Typeflag: tar.TypeReg}, "hi")), nil
		case "/work/d":
			return reply(200, tarOf(&tar.Header{Name: "d/", Mode: 0o755, Typeflag: tar.TypeDir}, "")), nil
		}
		return reply(404, `{"message":"absent"}`), nil
	}))
	b, err := c.GetFile(context.Background(), "x", "/work/a", 10)
	if err != nil || string(b) != "hi" {
		t.Fatalf("b=%q err=%v", b, err)
	}
	if _, err := c.GetFile(context.Background(), "x", "/work/a", 1); err != ErrTooLarge {
		t.Fatalf("err = %v", err)
	}
	if _, err := c.GetFile(context.Background(), "x", "/work/d", 10); err != ErrNotRegular {
		t.Fatalf("err = %v", err)
	}
	if _, err := c.GetFile(context.Background(), "x", "/work/none", 10); !IsNotFound(err) {
		t.Fatalf("err = %v", err)
	}
}

func TestCreateContainerPublishesPorts(t *testing.T) {
	var body map[string]any
	c := NewWithTransport(rtFunc(func(r *http.Request) (*http.Response, error) {
		_ = json.NewDecoder(r.Body).Decode(&body)
		return reply(201, `{"Id":"abc"}`), nil
	}))
	_, err := c.CreateContainer(context.Background(), "laboxpilot-dev", Spec{Image: "img", Ports: []PortBinding{
		{IP: "127.0.0.1", Host: 8080, Container: 80, Proto: "tcp"}, {IP: "0.0.0.0", Host: 5353, Container: 53, Proto: "udp"}}})
	if err != nil {
		t.Fatal(err)
	}
	exp := body["ExposedPorts"].(map[string]any)
	if _, ok := exp["80/tcp"]; !ok || len(exp) != 2 {
		t.Fatalf("ExposedPorts = %v", exp)
	}
	b := body["HostConfig"].(map[string]any)["PortBindings"].(map[string]any)
	pb := b["53/udp"].([]any)[0].(map[string]any)
	if pb["HostIp"] != "0.0.0.0" || pb["HostPort"] != "5353" {
		t.Fatalf("PortBindings = %v", b)
	}
	// Sans port : pas de publication.
	body = nil
	_, _ = c.CreateContainer(context.Background(), "x", Spec{Image: "img"})
	if body["ExposedPorts"] != nil || body["HostConfig"].(map[string]any)["PortBindings"] != nil {
		t.Fatalf("publication inattendue : %v", body)
	}
}

func TestStats(t *testing.T) {
	c := NewWithTransport(rtFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/containers/laboxpilot-dev/stats" || r.URL.Query().Get("stream") != "false" {
			t.Errorf("requête = %s", r.URL)
		}
		return reply(200, `{"cpu_stats":{"cpu_usage":{"total_usage":3000},"system_cpu_usage":20000,"online_cpus":4},
			"precpu_stats":{"cpu_usage":{"total_usage":1000},"system_cpu_usage":10000},
			"memory_stats":{"usage":300000000,"limit":2147483648,"stats":{"inactive_file":100000000}}}`), nil
	}))
	s, err := c.Stats(context.Background(), "laboxpilot-dev")
	if err != nil {
		t.Fatal(err)
	}
	if s.CPUs != 0.8 || s.MemBytes != 200000000 || s.MemLimit != 2147483648 {
		t.Fatalf("stats = %+v", s)
	}
	// Première mesure (pas de précédente) : CPU nul, pas de division par zéro.
	if s := statsFrom(5, 0, 10, 0, 0, 10, 20, nil); s.CPUs != 0 || s.MemBytes != 10 {
		t.Fatalf("statsFrom = %+v", s)
	}
}

func TestInspectLabels(t *testing.T) {
	c := NewWithTransport(rtFunc(func(r *http.Request) (*http.Response, error) {
		return reply(200, `{"State":{"Running":true,"Status":"running"},"Config":{"User":"root","Labels":{"laboxpilot.packages":"bash python3"}}}`), nil
	}))
	info, err := c.Inspect(context.Background(), "x")
	if err != nil || !info.Running || info.User != "root" || info.Labels["laboxpilot.packages"] != "bash python3" {
		t.Fatalf("Inspect = %+v, %v", info, err)
	}
}
