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
	"sync/atomic"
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

// Délais par défaut des consoles (CONSOLE_DETACHED_TIMEOUT, CONSOLE_IDLE_TIMEOUT).
const (
	DefaultDetachedTimeout = time.Hour     // session sans aucun onglet attaché
	DefaultIdleTimeout     = 4 * time.Hour // aucune saisie, attachée ou non
)

const (
	pingEvery   = 25 * time.Second
	replayBytes = 64 << 10 // sortie récente rejouée à chaque onglet qui s'attache
	clientQueue = 512      // trames en attente par onglet ; au-delà, l'onglet trop lent est décroché
)

// Une console vit indépendamment du navigateur : le processus (docker exec avec TTY) et
// l'enregistrement continuent quand l'onglet se ferme. On s'y rattache depuis la section
// Sessions. Un seul onglet a la main (saisie, taille du terminal) ; les autres suivent en
// lecture seule et peuvent « prendre la main ». La session se termine quand le processus
// se termine, sur demande (bouton Terminer), après ConsoleDetached sans onglet attaché ou
// après ConsoleIdle sans saisie.

type frame struct {
	op   byte
	data []byte
}

// consoleClient est un onglet attaché à une session.
type consoleClient struct {
	conn     *ws.Conn
	who      Caller
	view     bool // lecture seule imposée (supervision) : ne prend jamais la main
	out      chan frame
	gone     chan struct{}
	once     sync.Once
	graceful atomic.Bool // fin de session : vider la file (message de fin) avant de fermer
}

func (c *consoleClient) drop() { c.once.Do(func() { close(c.gone) }) }

// send n'attend jamais : un onglet qui ne suit pas est décroché, pas la session.
func (c *consoleClient) send(f frame) {
	select {
	case c.out <- f:
	default:
		c.drop()
	}
}

func (c *consoleClient) sendJSON(v any) {
	b, _ := json.Marshal(v)
	c.send(frame{ws.OpText, b})
}

func (c *consoleClient) writer() {
	t := time.NewTicker(pingEvery)
	defer t.Stop()
	defer c.conn.Close()
	for {
		select {
		case f := <-c.out:
			if c.conn.Write(f.op, f.data) != nil {
				c.drop()
				return
			}
		case <-t.C:
			if c.conn.Ping() != nil {
				c.drop()
				return
			}
		case <-c.gone:
			for c.graceful.Load() {
				select {
				case f := <-c.out:
					if c.conn.Write(f.op, f.data) != nil {
						return
					}
				default:
					return
				}
			}
			return
		}
	}
}

// liveSession est une console ouverte, attachée ou non.
type liveSession struct {
	ID       string
	Instance string
	User     string
	UserName string
	Root     bool
	Start    time.Time

	owner  Caller
	tty    Terminal
	rec    *recordings.Recorder
	ctx    context.Context
	cancel context.CancelFunc
	ended  chan struct{}

	mu         sync.Mutex
	clients    map[*consoleClient]struct{}
	ctrl       *consoleClient
	tail       []byte
	lastInput  time.Time
	detachedAt time.Time // zéro tant qu'un onglet est attaché
	reason     string
	closed     bool
}

type ctlMsg struct {
	Type    string `json:"type"`
	ID      string `json:"id,omitempty"`
	Control *bool  `json:"control,omitempty"`
	By      string `json:"by,omitempty"`
	Reason  string `json:"reason,omitempty"`
	View    bool   `json:"view,omitempty"`
	Root    bool   `json:"root,omitempty"`
	Inst    string `json:"instance,omitempty"`
}

func ptr[T any](v T) *T { return &v }

// giveControl donne la main à c (l.mu tenu) et prévient l'onglet qui l'avait.
func (l *liveSession) giveControl(c *consoleClient) {
	if l.ctrl == c {
		return
	}
	if old := l.ctrl; old != nil {
		old.sendJSON(ctlMsg{Type: "control", Control: ptr(false), By: c.who.Name})
	}
	l.ctrl = c
	c.sendJSON(ctlMsg{Type: "control", Control: ptr(true)})
}

// attach ajoute un onglet : il reçoit l'état, la sortie récente puis le direct.
// Un onglet qui n'est pas en lecture seule prend la main.
func (l *liveSession) attach(c *consoleClient) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return false
	}
	l.clients[c] = struct{}{}
	l.detachedAt = time.Time{}
	c.sendJSON(ctlMsg{Type: "hello", ID: l.ID, Inst: l.Instance, Root: l.Root, View: c.view, Control: ptr(false)})
	if !c.view {
		l.giveControl(c)
	}
	if len(l.tail) > 0 {
		c.send(frame{ws.OpBinary, bytes.Clone(l.tail)})
	}
	return true
}

// detach retire un onglet ; renvoie false si la session est déjà terminée.
func (l *liveSession) detach(c *consoleClient) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.clients, c)
	if l.closed {
		return false
	}
	if l.ctrl == c {
		l.ctrl = nil
		for o := range l.clients { // la main passe à un autre onglet interactif s'il y en a
			if !o.view {
				l.giveControl(o)
				break
			}
		}
	}
	if len(l.clients) == 0 {
		l.detachedAt = time.Now()
	}
	return true
}

func (l *liveSession) take(c *consoleClient) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if c.view || l.closed || l.ctrl == c {
		return false
	}
	l.giveControl(c)
	return true
}

func (l *liveSession) hasControl(c *consoleClient) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.ctrl == c
}

func (l *liveSession) input(c *consoleClient, p []byte) {
	l.mu.Lock()
	ok := l.ctrl == c && !l.closed
	if ok {
		l.lastInput = time.Now()
	}
	l.mu.Unlock()
	if ok {
		l.rec.Input(p)
		_, _ = l.tty.Write(p)
	}
}

func (l *liveSession) broadcast(p []byte) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.tail = append(l.tail, p...)
	if len(l.tail) > replayBytes {
		l.tail = append([]byte(nil), l.tail[len(l.tail)-replayBytes:]...)
	}
	for c := range l.clients {
		c.send(frame{ws.OpBinary, bytes.Clone(p)})
	}
}

// stop termine la session (le premier motif l'emporte).
func (l *liveSession) stop(reason string) {
	l.mu.Lock()
	if l.reason == "" {
		l.reason = reason
	}
	l.mu.Unlock()
	l.cancel()
	_ = l.tty.Close()
}

// run relaie le terminal vers l'enregistrement et les onglets, puis clôt la session.
func (s *Server) runSession(l *liveSession) {
	buf := make([]byte, 16<<10)
	for {
		n, err := l.tty.Read(buf)
		if n > 0 {
			l.rec.Output(buf[:n])
			l.broadcast(buf[:n])
		}
		if err != nil {
			break
		}
	}
	l.cancel()
	_ = l.tty.Close()
	ectx, ecancel := context.WithTimeout(context.Background(), 3*time.Second)
	code, cerr := l.tty.ExitCode(ectx)
	ecancel()
	var exit *int
	if cerr == nil {
		exit = &code
	}
	meta, rerr := l.rec.Close(exit)
	s.liveMu.Lock()
	delete(s.live, l.ID)
	s.liveMu.Unlock()

	l.mu.Lock()
	l.closed = true
	if l.reason == "" {
		l.reason = "processus terminé"
	}
	reason := l.reason
	for c := range l.clients {
		c.graceful.Store(true)
		c.sendJSON(ctlMsg{Type: "end", Reason: reason})
		c.drop()
	}
	l.mu.Unlock()
	close(l.ended)

	args := map[string]any{"recording": meta.ID, "sha256": meta.SHA256, "bytes": meta.Bytes, "reason": reason}
	if exit != nil {
		args["exitCode"] = *exit
	}
	s.Record(l.owner, "ui:console.close", l.Instance, args, rerr)
}

// watchdog ferme la session détachée trop longtemps ou sans saisie depuis trop longtemps.
func (s *Server) watchdog(l *liveSession) {
	detached, idle := s.ConsoleDetached, s.ConsoleIdle
	if detached <= 0 && idle <= 0 {
		return
	}
	every := time.Minute
	for _, d := range []time.Duration{detached, idle} {
		if d > 0 && d/10 < every {
			every = d / 10
		}
	}
	every = max(every, 10*time.Millisecond)
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-l.ctx.Done():
			return
		case now := <-t.C:
			l.mu.Lock()
			why := ""
			if detached > 0 && len(l.clients) == 0 && !l.detachedAt.IsZero() && now.Sub(l.detachedAt) >= detached {
				why = "détachée depuis " + detached.String()
			} else if idle > 0 && now.Sub(l.lastInput) >= idle {
				why = "inactivité (" + idle.String() + " sans saisie)"
			}
			l.mu.Unlock()
			if why != "" {
				l.stop(why)
				return
			}
		}
	}
}

// serveClient relie un onglet à la session jusqu'à ce qu'il se détache ou que la session finisse.
// Messages binaires : saisie (de l'onglet qui a la main) et sortie du terminal. Messages texte
// du navigateur : {"type":"resize","cols":n,"rows":n} et {"type":"take"} ; du serveur : hello,
// control (main donnée ou reprise) et end (fin de session, avec le motif).
func (s *Server) serveClient(l *liveSession, who Caller, conn *ws.Conn, view bool) {
	conn.SetIdleTimeout(3 * pingEvery)
	c := &consoleClient{conn: conn, who: who, view: view, out: make(chan frame, clientQueue), gone: make(chan struct{})}
	go c.writer()
	if !l.attach(c) {
		c.graceful.Store(true)
		c.sendJSON(ctlMsg{Type: "end", Reason: "session terminée"})
		c.drop()
		return
	}
	reason := "onglet fermé"
	for {
		op, data, err := conn.Read()
		if err != nil {
			if os.IsTimeout(err) || errors.Is(err, os.ErrDeadlineExceeded) {
				reason = "connexion perdue"
			}
			break
		}
		if op == ws.OpText {
			var m struct {
				Type       string `json:"type"`
				Cols, Rows uint
			}
			if json.Unmarshal(data, &m) != nil {
				continue
			}
			switch {
			case m.Type == "resize" && m.Cols > 0 && m.Rows > 0 && l.hasControl(c):
				cs, rs := clamp(m.Cols, 20, 500, 100), clamp(m.Rows, 5, 200, 30)
				_ = l.tty.Resize(l.ctx, cs, rs)
				l.rec.Resize(cs, rs)
			case m.Type == "take":
				if l.take(c) {
					s.Record(who, "ui:console.take", l.Instance, map[string]any{"recording": l.ID, "of": l.User}, nil)
				}
			}
			continue
		}
		l.input(c, data)
	}
	if l.detach(c) {
		s.Record(who, "ui:console.detach", l.Instance, map[string]any{"recording": l.ID, "of": l.User, "reason": reason, "view": view}, nil)
	}
	c.drop()
}

type liveView struct {
	ID         string     `json:"id"`
	Instance   string     `json:"instance"`
	User       string     `json:"user"`
	UserName   string     `json:"userName"`
	Root       bool       `json:"root"`
	Start      time.Time  `json:"start"`
	Attached   int        `json:"attached"` // onglets interactifs attachés
	Watchers   int        `json:"watchers"` // onglets en lecture seule imposée (supervision)
	Controller string     `json:"controller,omitempty"`
	Detached   *time.Time `json:"detachedSince,omitempty"`
	ClosesAt   *time.Time `json:"closesAt,omitempty"` // fermeture automatique prévue si rien ne change
	LastInput  time.Time  `json:"lastInput"`
}

func (s *Server) liveViewOf(l *liveSession) liveView {
	l.mu.Lock()
	defer l.mu.Unlock()
	v := liveView{ID: l.ID, Instance: l.Instance, User: l.User, UserName: l.UserName, Root: l.Root, Start: l.Start, LastInput: l.lastInput.UTC()}
	for c := range l.clients {
		if c.view {
			v.Watchers++
		} else {
			v.Attached++
		}
	}
	if l.ctrl != nil {
		v.Controller = l.ctrl.who.Name
	}
	var closes time.Time
	if s.ConsoleIdle > 0 {
		closes = l.lastInput.Add(s.ConsoleIdle)
	}
	if !l.detachedAt.IsZero() {
		v.Detached = ptr(l.detachedAt.UTC())
		if d := l.detachedAt.Add(s.ConsoleDetached); s.ConsoleDetached > 0 && (closes.IsZero() || d.Before(closes)) {
			closes = d
		}
	}
	if !closes.IsZero() {
		v.ClosesAt = ptr(closes.UTC())
	}
	return v
}

func (s *Server) registerConsole(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/instances/{name}/console", s.console)
	mux.HandleFunc("GET /api/console/sessions", s.liveSessions)
	mux.HandleFunc("GET /api/console/sessions/{id}/attach", s.attachSession)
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

// console ouvre une nouvelle session dans l'instance et y attache l'onglet (WebSocket).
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
	// La session ne dépend pas de la requête : elle survit à l'onglet.
	ctx, cancel := context.WithCancel(context.Background())
	tty, err := s.OpenTTY(ctx, instances.ContainerName(inst.Name), docker.TTYOpts{
		Cmd: []string{"/bin/bash", "-l"}, User: user, WorkDir: "/work",
		Env: []string{"TERM=xterm-256color", "LANG=C.UTF-8"}, Cols: cols, Rows: rows,
	})
	if err != nil {
		cancel()
		_, _ = rec.Close(nil)
		s.Record(c, "ui:console.open", inst.Name, map[string]any{"recording": rec.ID(), "user": user}, err)
		writeErr(w, http.StatusBadGateway, "terminal impossible : "+err.Error())
		return
	}
	conn, err := ws.Accept(w, r, nil)
	if err != nil { // Accept a déjà répondu
		cancel()
		tty.Close()
		_, _ = rec.Close(nil)
		return
	}
	now := time.Now()
	l := &liveSession{ID: rec.ID(), Instance: inst.Name, User: c.ID, UserName: c.Name, Root: asRoot, Start: now.UTC(),
		owner: c, tty: tty, rec: rec, ctx: ctx, cancel: cancel, ended: make(chan struct{}),
		clients: map[*consoleClient]struct{}{}, lastInput: now}
	s.liveMu.Lock()
	if s.live == nil {
		s.live = map[string]*liveSession{}
	}
	s.live[l.ID] = l
	s.liveMu.Unlock()
	s.Record(c, "ui:console.open", inst.Name, map[string]any{"recording": rec.ID(), "inputRecorded": s.RecordInput, "user": user}, nil)
	go s.runSession(l)
	go s.watchdog(l)
	s.serveClient(l, c, conn, false)
}

func (s *Server) liveSessions(w http.ResponseWriter, r *http.Request) {
	c, ok := s.need(w, r)
	if !ok {
		return
	}
	s.liveMu.Lock()
	var ls []*liveSession
	for _, l := range s.live {
		if c.Admin || l.User == c.ID {
			ls = append(ls, l)
		}
	}
	s.liveMu.Unlock()
	out := []liveView{}
	for _, l := range ls {
		out = append(out, s.liveViewOf(l))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) liveByID(id string) *liveSession {
	s.liveMu.Lock()
	defer s.liveMu.Unlock()
	return s.live[id]
}

// attachSession rattache un onglet à une session en cours : son propriétaire ou un
// administrateur. ?view=1 : en lecture seule (ne prend pas la main).
func (s *Server) attachSession(w http.ResponseWriter, r *http.Request) {
	c, ok := s.need(w, r)
	if !ok {
		return
	}
	l := s.liveByID(r.PathValue("id"))
	if l == nil || (!c.Admin && l.User != c.ID) {
		writeErr(w, http.StatusNotFound, "session introuvable ou terminée")
		return
	}
	view := r.URL.Query().Get("view") == "1"
	if !view && c.ReadOnly {
		writeErr(w, http.StatusForbidden, "console réservée aux comptes qui peuvent agir")
		return
	}
	conn, err := ws.Accept(w, r, nil)
	if err != nil {
		return
	}
	s.Record(c, "ui:console.attach", l.Instance, map[string]any{"recording": l.ID, "of": l.User, "view": view}, nil)
	s.serveClient(l, c, conn, view)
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
	s.serveClient(l, c, conn, true)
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
	l.stop("terminée par " + c.Name)
	select { // la liste des sessions est à jour au retour
	case <-l.ended:
	case <-time.After(5 * time.Second):
	}
	w.WriteHeader(http.StatusNoContent)
}

// CloseConsoles termine toutes les sessions (arrêt du serveur) et attend leur clôture,
// pour que les enregistrements soient finalisés avec leur empreinte.
func (s *Server) CloseConsoles() {
	s.liveMu.Lock()
	var ls []*liveSession
	for _, l := range s.live {
		ls = append(ls, l)
	}
	s.liveMu.Unlock()
	for _, l := range ls {
		l.stop("arrêt du serveur")
	}
	deadline := time.After(8 * time.Second)
	for _, l := range ls {
		select {
		case <-l.ended:
		case <-deadline:
			return
		}
	}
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
