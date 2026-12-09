package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/vLab-BZH/laboxpilot/internal/docker"
	"github.com/vLab-BZH/laboxpilot/internal/instances"
	"github.com/vLab-BZH/laboxpilot/internal/recordings"
	"github.com/vLab-BZH/laboxpilot/internal/ws"
)

// Terminal est une session interactive dans un conteneur (docker.TTY la satisfait).
type Terminal interface {
	io.ReadWriteCloser
	Resize(ctx context.Context, cols, rows uint) error
	ExitCode(ctx context.Context) (int, error)
}

// OpenTTYFunc ouvre un terminal dans le conteneur d'une instance.
type OpenTTYFunc func(ctx context.Context, container string, o docker.TTYOpts) (Terminal, error)

const (
	idleLimit   = 30 * time.Minute // session fermée après ce délai sans saisie
	pingEvery   = 25 * time.Second
	replayBytes = 64 << 10 // sortie récente rejouée à un superviseur qui arrive en cours de route
)

// liveSession est une console ouverte : on peut la superviser et la terminer.
type liveSession struct {
	ID       string
	Instance string
	User     string
	UserName string
	Start    time.Time
	cancel   context.CancelFunc

	mu       sync.Mutex
	watchers map[*ws.Conn]struct{}
	tail     []byte
}

func (l *liveSession) broadcast(p []byte) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.tail = append(l.tail, p...)
	if len(l.tail) > replayBytes {
		l.tail = append([]byte(nil), l.tail[len(l.tail)-replayBytes:]...)
	}
	for w := range l.watchers {
		if w.Write(ws.OpBinary, p) != nil {
			delete(l.watchers, w)
			go w.Close()
		}
	}
}

type liveView struct {
	ID       string    `json:"id"`
	Instance string    `json:"instance"`
	User     string    `json:"user"`
	UserName string    `json:"userName"`
	Start    time.Time `json:"start"`
	Watchers int       `json:"watchers"`
}

func (s *Server) registerConsole(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/instances/{name}/console", s.console)
	mux.HandleFunc("GET /api/console/sessions", s.liveSessions)
	mux.HandleFunc("GET /api/console/sessions/{id}/watch", s.watchSession)
	mux.HandleFunc("DELETE /api/console/sessions/{id}", s.killSession)
	mux.HandleFunc("GET /api/recordings", s.listRecordings)
	mux.HandleFunc("GET /api/recordings/{id}", s.getRecording)
	mux.HandleFunc("GET /api/recordings/{id}/cast", s.castRecording)
	mux.HandleFunc("GET /api/recordings/{id}/verify", s.verifyRecording)
	mux.HandleFunc("DELETE /api/recordings/{id}", s.deleteRecording)
}

func clamp(v, lo, hi, def uint) uint {
	if v == 0 {
		return def
	}
	return min(max(v, lo), hi)
}

func queryUint(r *http.Request, k string) uint {
	n, _ := strconv.ParseUint(r.URL.Query().Get(k), 10, 16)
	return uint(n)
}

// console ouvre un terminal dans l'instance, relié au navigateur par WebSocket.
// Messages binaires : octets du terminal (saisie vers le serveur, sortie vers le
// navigateur) ; messages texte du navigateur : {"type":"resize","cols":n,"rows":n}.
// Toute session est enregistrée ; on ne peut pas l'ouvrir sans enregistrement.
func (s *Server) console(w http.ResponseWriter, r *http.Request) {
	inst, c, ok := s.Instance(w, r)
	if !ok {
		return
	}
	if c.ReadOnly {
		writeErr(w, http.StatusForbidden, "console réservée aux comptes qui peuvent agir")
		return
	}
	if st, err := s.Instances.Status(r.Context(), inst.Name); err != nil || st != "running" {
		writeErr(w, http.StatusConflict, "l'instance n'est pas démarrée")
		return
	}
	asRoot := r.URL.Query().Get("root") == "1"
	if asRoot && !inst.Root {
		writeErr(w, http.StatusForbidden, "accès root désactivé pour cette instance")
		return
	}
	user := instances.User
	if asRoot {
		user = instances.RootUser
	}
	cols, rows := clamp(queryUint(r, "cols"), 20, 500, 100), clamp(queryUint(r, "rows"), 5, 200, 30)
	rec, err := s.Recordings.Start(inst.Name, c.ID, c.Name, cols, rows, s.RecordInput)
	if err != nil {
		slog.Error("enregistrement", "err", err)
		writeErr(w, http.StatusInternalServerError, "impossible d'ouvrir l'enregistrement : session refusée")
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tty, err := s.OpenTTY(ctx, instances.ContainerName(inst.Name), docker.TTYOpts{
		Cmd: []string{"/bin/bash", "-l"}, User: user, WorkDir: "/work",
		Env: []string{"TERM=xterm-256color", "LANG=C.UTF-8"}, Cols: cols, Rows: rows,
	})
	if err != nil {
		_, _ = rec.Close(nil)
		s.Record(c, "ui:console.open", inst.Name, map[string]any{"recording": rec.ID(), "user": user}, err)
		writeErr(w, http.StatusBadGateway, "terminal impossible : "+err.Error())
		return
	}
	conn, err := ws.Accept(w, r, nil)
	if err != nil { // Accept a déjà répondu
		tty.Close()
		_, _ = rec.Close(nil)
		return
	}
	live := &liveSession{ID: rec.ID(), Instance: inst.Name, User: c.ID, UserName: c.Name, Start: time.Now().UTC(),
		cancel: cancel, watchers: map[*ws.Conn]struct{}{}}
	s.liveMu.Lock()
	if s.live == nil {
		s.live = map[string]*liveSession{}
	}
	s.live[live.ID] = live
	s.liveMu.Unlock()
	s.Record(c, "ui:console.open", inst.Name, map[string]any{"recording": rec.ID(), "inputRecorded": s.RecordInput, "user": user}, nil)

	var wg sync.WaitGroup
	// Terminal -> navigateur, enregistrement et superviseurs.
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer cancel()
		buf := make([]byte, 16<<10)
		for {
			n, err := tty.Read(buf)
			if n > 0 {
				rec.Output(buf[:n])
				live.broadcast(buf[:n])
				if conn.Write(ws.OpBinary, buf[:n]) != nil {
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	// Maintien de la connexion et fin sur annulation (terminal fermé, kill, arrêt).
	go func() {
		t := time.NewTicker(pingEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				conn.Close() // débloque la lecture ci-dessous
				return
			case <-t.C:
				if conn.Ping() != nil {
					cancel()
					return
				}
			}
		}
	}()
	// Navigateur -> terminal.
	lastInput := time.Now()
	reason := "fermée par l'utilisateur"
	for {
		_ = conn.SetReadDeadline(time.Now().Add(idleLimit))
		op, data, err := conn.Read()
		if err != nil {
			if ctx.Err() != nil {
				reason = "terminée (processus ou administrateur)"
			} else if os.IsTimeout(err) || errors.Is(err, os.ErrDeadlineExceeded) {
				reason = "inactivité"
			}
			break
		}
		if op == ws.OpText {
			var m struct {
				Type       string `json:"type"`
				Cols, Rows uint
			}
			if json.Unmarshal(data, &m) == nil && m.Type == "resize" && m.Cols > 0 && m.Rows > 0 {
				cs, rs := clamp(m.Cols, 20, 500, 100), clamp(m.Rows, 5, 200, 30)
				_ = tty.Resize(ctx, cs, rs)
				rec.Resize(cs, rs)
			}
			continue
		}
		if time.Since(lastInput) > idleLimit {
			reason = "inactivité"
			break
		}
		lastInput = time.Now()
		rec.Input(data)
		if _, err := tty.Write(data); err != nil {
			break
		}
	}
	cancel()
	tty.Close()
	wg.Wait()
	conn.Close()

	ectx, ecancel := context.WithTimeout(context.Background(), 3*time.Second)
	code, cerr := tty.ExitCode(ectx)
	ecancel()
	var exit *int
	if cerr == nil {
		exit = &code
	}
	meta, rerr := rec.Close(exit)
	s.liveMu.Lock()
	delete(s.live, live.ID)
	s.liveMu.Unlock()
	live.mu.Lock()
	for wc := range live.watchers {
		go wc.Close()
	}
	live.mu.Unlock()
	args := map[string]any{"recording": meta.ID, "sha256": meta.SHA256, "bytes": meta.Bytes, "reason": reason}
	if exit != nil {
		args["exitCode"] = *exit
	}
	s.Record(c, "ui:console.close", inst.Name, args, rerr)
}

func (s *Server) liveSessions(w http.ResponseWriter, r *http.Request) {
	c, ok := s.need(w, r)
	if !ok {
		return
	}
	out := []liveView{}
	s.liveMu.Lock()
	for _, l := range s.live {
		if c.Admin || l.User == c.ID {
			l.mu.Lock()
			out = append(out, liveView{ID: l.ID, Instance: l.Instance, User: l.User, UserName: l.UserName, Start: l.Start, Watchers: len(l.watchers)})
			l.mu.Unlock()
		}
	}
	s.liveMu.Unlock()
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) liveByID(id string) *liveSession {
	s.liveMu.Lock()
	defer s.liveMu.Unlock()
	return s.live[id]
}

// watchSession : supervision en lecture seule d'une session en cours (administrateurs).
func (s *Server) watchSession(w http.ResponseWriter, r *http.Request) {
	c, ok := s.needAdmin(w, r)
	if !ok {
		return
	}
	l := s.liveByID(r.PathValue("id"))
	if l == nil {
		writeErr(w, http.StatusNotFound, "session introuvable ou terminée")
		return
	}
	conn, err := ws.Accept(w, r, nil)
	if err != nil {
		return
	}
	s.Record(c, "ui:console.watch", l.Instance, map[string]any{"recording": l.ID, "of": l.User}, nil)
	l.mu.Lock()
	if len(l.tail) > 0 {
		_ = conn.Write(ws.OpBinary, bytes.Clone(l.tail))
	}
	l.watchers[conn] = struct{}{}
	l.mu.Unlock()
	for { // lecture seule : on ignore ce que dit le superviseur, on attend sa fermeture
		if _, _, err := conn.Read(); err != nil {
			break
		}
	}
	l.mu.Lock()
	delete(l.watchers, conn)
	l.mu.Unlock()
	conn.Close()
}

// killSession termine une console (son propriétaire ou un administrateur).
func (s *Server) killSession(w http.ResponseWriter, r *http.Request) {
	c, ok := s.need(w, r)
	if !ok {
		return
	}
	l := s.liveByID(r.PathValue("id"))
	if l == nil || (!c.Admin && l.User != c.ID) {
		writeErr(w, http.StatusNotFound, "session introuvable ou terminée")
		return
	}
	s.Record(c, "ui:console.kill", l.Instance, map[string]any{"recording": l.ID, "of": l.User}, nil)
	l.cancel()
	w.WriteHeader(http.StatusNoContent)
}

// --- Enregistrements -------------------------------------------------------------------------

func (s *Server) recording(w http.ResponseWriter, r *http.Request) (recordings.Meta, string, Caller, bool) {
	c, ok := s.need(w, r)
	if !ok {
		return recordings.Meta{}, "", c, false
	}
	m, path, err := s.Recordings.Get(r.PathValue("id"))
	if err != nil || (!c.Admin && m.User != c.ID) {
		writeErr(w, http.StatusNotFound, recordings.ErrNotFound.Error())
		return m, "", c, false
	}
	return m, path, c, true
}

func (s *Server) listRecordings(w http.ResponseWriter, r *http.Request) {
	c, ok := s.need(w, r)
	if !ok {
		return
	}
	all, err := s.Recordings.List()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "erreur interne")
		return
	}
	out := []recordings.Meta{}
	for _, m := range all {
		if c.Admin || m.User == c.ID {
			out = append(out, m)
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) getRecording(w http.ResponseWriter, r *http.Request) {
	m, _, _, ok := s.recording(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, m)
}

// castRecording sert le .cast (le lecteur de l'interface le lit en texte).
func (s *Server) castRecording(w http.ResponseWriter, r *http.Request) {
	m, path, c, ok := s.recording(w, r)
	if !ok {
		return
	}
	f, err := os.Open(path)
	if err != nil {
		writeErr(w, http.StatusNotFound, recordings.ErrNotFound.Error())
		return
	}
	defer f.Close()
	s.Record(c, "ui:recording.view", m.Instance, map[string]any{"recording": m.ID, "of": m.User}, nil)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.Query().Get("download") == "1" {
		w.Header().Set("Content-Disposition", `attachment; filename="`+m.Instance+"-"+m.ID+`.cast"`)
	}
	_, _ = io.Copy(w, f)
}

// verifyRecording recalcule l'empreinte du .cast et la compare à celle des métadonnées.
func (s *Server) verifyRecording(w http.ResponseWriter, r *http.Request) {
	m, _, _, ok := s.recording(w, r)
	if !ok {
		return
	}
	good, err := s.Recordings.Verify(m.ID)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": good, "sha256": m.SHA256})
}

func (s *Server) deleteRecording(w http.ResponseWriter, r *http.Request) {
	c, ok := s.needAdmin(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if s.liveByID(id) != nil {
		writeErr(w, http.StatusConflict, "session en cours : la terminer d'abord")
		return
	}
	err := s.Recordings.Remove(id)
	s.Record(c, "ui:recording.delete", "", map[string]any{"recording": id}, err)
	if errors.Is(err, recordings.ErrNotFound) {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "erreur interne")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
