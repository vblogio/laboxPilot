package docker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// TTYOpts décrit une session interactive.
type TTYOpts struct {
	Cmd     []string
	User    string
	WorkDir string
	Env     []string
	Cols    uint
	Rows    uint
}

// TTY est une session interactive avec terminal dans un conteneur. Avec un TTY,
// Docker ne multiplexe pas les flux : Read renvoie ce que le terminal écrit
// (sortie standard et erreur mêlées), Write envoie la saisie.
type TTY struct {
	c    *Client
	id   string
	conn net.Conn
	br   *bufio.Reader
}

// ExecTTY lance cmd avec un pseudo-terminal et renvoie la session. Le flux est
// une connexion brute (HTTP « Upgrade: tcp ») : elle doit passer par un point
// d'accès qui la laisse passer, ce que fait docker-socket-proxy quand EXEC est autorisé.
func (c *Client) ExecTTY(ctx context.Context, name string, o TTYOpts) (*TTY, error) {
	if c.dial == nil {
		return nil, errors.New("docker : session interactive non prise en charge par ce client")
	}
	var created struct {
		ID string `json:"Id"`
	}
	err := c.call(ctx, http.MethodPost, "/containers/"+url.PathEscape(name)+"/exec", nil, map[string]any{
		"AttachStdin": true, "AttachStdout": true, "AttachStderr": true, "Tty": true,
		"Cmd": o.Cmd, "User": o.User, "WorkingDir": o.WorkDir, "Env": o.Env,
	}, &created)
	if err != nil {
		return nil, err
	}
	conn, err := c.dial(ctx)
	if err != nil {
		return nil, err
	}
	body, _ := json.Marshal(map[string]any{"Detach": false, "Tty": true})
	req, _ := http.NewRequest(http.MethodPost, c.base+"/exec/"+created.ID+"/start", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "tcp")
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	} else {
		_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	}
	if err := req.Write(conn); err != nil {
		conn.Close()
		return nil, err
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, req)
	if err != nil {
		conn.Close()
		return nil, err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols && resp.StatusCode != http.StatusOK {
		conn.Close()
		return nil, &Error{Status: resp.StatusCode, Message: "démarrage de la session refusé"}
	}
	_ = conn.SetDeadline(time.Time{})
	t := &TTY{c: c, id: created.ID, conn: conn, br: br}
	if o.Cols > 0 && o.Rows > 0 {
		_ = t.Resize(ctx, o.Cols, o.Rows)
	}
	return t, nil
}

// Read lit la sortie du terminal.
func (t *TTY) Read(p []byte) (int, error) { return t.br.Read(p) }

// Write envoie la saisie au terminal.
func (t *TTY) Write(p []byte) (int, error) { return t.conn.Write(p) }

// Close ferme la connexion ; le terminal reçoit un SIGHUP et le shell se termine.
func (t *TTY) Close() error { return t.conn.Close() }

// Resize change la taille du terminal.
func (t *TTY) Resize(ctx context.Context, cols, rows uint) error {
	q := url.Values{"w": {strconv.FormatUint(uint64(cols), 10)}, "h": {strconv.FormatUint(uint64(rows), 10)}}
	return t.c.call(ctx, http.MethodPost, "/exec/"+t.id+"/resize", q, nil, nil)
}

// ExitCode renvoie le code de sortie du processus (attend brièvement sa fin).
func (t *TTY) ExitCode(ctx context.Context) (int, error) {
	for i := 0; i < 40; i++ {
		var st struct {
			Running  bool `json:"Running"`
			ExitCode int  `json:"ExitCode"`
		}
		if err := t.c.call(ctx, http.MethodGet, "/exec/"+t.id+"/json", nil, nil, &st); err != nil {
			return 0, err
		}
		if !st.Running {
			return st.ExitCode, nil
		}
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	return 0, fmt.Errorf("docker : le processus ne se termine pas")
}
