package docker

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
)

func TestExecTTY(t *testing.T) {
	var created map[string]any
	var resized string
	c := NewWithTransport(rtFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.Method == "POST" && r.URL.Path == "/containers/laboxpilot-dev/exec":
			_ = json.NewDecoder(r.Body).Decode(&created)
			return reply(201, `{"Id":"t1"}`), nil
		case r.Method == "POST" && r.URL.Path == "/exec/t1/resize":
			resized = r.URL.RawQuery
			return reply(200, ""), nil
		case r.Method == "GET" && r.URL.Path == "/exec/t1/json":
			return reply(200, `{"Running":false,"ExitCode":3}`), nil
		}
		return reply(404, `{"message":"inattendu `+r.URL.Path+`"}`), nil
	}))
	var startReq *http.Request
	c.dial = func(ctx context.Context) (net.Conn, error) {
		client, server := net.Pipe()
		go func() { // faux démon : accepte l'Upgrade puis renvoie la saisie en majuscules
			defer server.Close()
			br := bufio.NewReader(server)
			req, err := http.ReadRequest(br)
			if err != nil {
				return
			}
			startReq = req
			io.Copy(io.Discard, req.Body)
			io.WriteString(server, "HTTP/1.1 101 UPGRADED\r\nContent-Type: application/vnd.docker.raw-stream\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\nbienvenue\r\n")
			buf := make([]byte, 64)
			for {
				n, err := br.Read(buf)
				if err != nil {
					return
				}
				server.Write([]byte(strings.ToUpper(string(buf[:n]))))
			}
		}()
		return client, nil
	}

	tty, err := c.ExecTTY(context.Background(), "laboxpilot-dev", TTYOpts{Cmd: []string{"bash", "-l"}, User: "agent", WorkDir: "/work", Cols: 100, Rows: 30})
	if err != nil {
		t.Fatal(err)
	}
	defer tty.Close()
	if created["Tty"] != true || created["AttachStdin"] != true || created["User"] != "agent" {
		t.Fatalf("création : %v", created)
	}
	if startReq == nil || startReq.Header.Get("Upgrade") != "tcp" || startReq.URL.Path != "/exec/t1/start" {
		t.Fatalf("démarrage : %+v", startReq)
	}
	if resized != "h=30&w=100" {
		t.Fatalf("taille initiale : %q", resized)
	}
	buf := make([]byte, 64)
	n, _ := tty.Read(buf)
	if string(buf[:n]) != "bienvenue\r\n" {
		t.Fatalf("bannière : %q", buf[:n])
	}
	tty.Write([]byte("ls"))
	n, _ = tty.Read(buf)
	if string(buf[:n]) != "LS" {
		t.Fatalf("écho : %q", buf[:n])
	}
	if code, err := tty.ExitCode(context.Background()); err != nil || code != 3 {
		t.Fatalf("code de sortie : %d %v", code, err)
	}
}

func TestExecTTYSansDialer(t *testing.T) {
	c := NewWithTransport(rtFunc(func(*http.Request) (*http.Response, error) { return reply(404, "{}"), nil }))
	if _, err := c.ExecTTY(context.Background(), "x", TTYOpts{}); err == nil {
		t.Fatal("erreur attendue sans dialer")
	}
}
