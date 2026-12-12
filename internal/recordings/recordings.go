// Package recordings enregistre les sessions de console au format asciicast v2
// (celui d'asciinema) : un fichier .cast par session et un fichier .json de
// métadonnées contenant l'empreinte SHA-256 du .cast, que le journal d'audit
// reprend pour détecter une altération.
//
// Seule la sortie du terminal est enregistrée par défaut. La saisie est une
// option, car elle capte les mots de passe tapés.
package recordings

import (
	"bufio"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// MaxBytes est la taille maximale d'un enregistrement ; au-delà, il s'arrête
// (la session continue) et est marqué tronqué.
const MaxBytes = 64 << 20

var (
	ErrNotFound = errors.New("enregistrement introuvable")
	idRe        = regexp.MustCompile(`^[0-9a-f]{12}$`)
	nameRe      = regexp.MustCompile(`^[a-z][a-z0-9-]{0,30}$`)
)

// Meta décrit un enregistrement.
type Meta struct {
	ID            string    `json:"id"`
	Instance      string    `json:"instance"`
	User          string    `json:"user"` // identifiant du compte
	UserName      string    `json:"userName,omitempty"`
	Origin        string    `json:"origin"` // console : session ouverte par un humain dans l'interface
	Start         time.Time `json:"start"`
	End           time.Time `json:"end,omitzero"`
	ExitCode      *int      `json:"exitCode,omitempty"`
	Cols          uint      `json:"cols"`
	Rows          uint      `json:"rows"`
	Bytes         int64     `json:"bytes"`
	SHA256        string    `json:"sha256,omitempty"`
	Truncated     bool      `json:"truncated,omitempty"`
	InputRecorded bool      `json:"inputRecorded,omitempty"`
	// State : running, done ou interrupted (le serveur s'est arrêté pendant la session).
	State string `json:"state"`
}

// Store range les enregistrements sous dir/<instance>/.
type Store struct {
	dir    string
	mu     sync.Mutex
	active map[string]bool
}

// Open prépare le dossier des enregistrements (0700).
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return &Store{dir: dir, active: map[string]bool{}}, nil
}

func (s *Store) paths(instance, id string) (cast, meta string) {
	base := filepath.Join(s.dir, instance, id)
	return base + ".cast", base + ".json"
}

// Recorder écrit une session.
type Recorder struct {
	s       *Store
	meta    Meta
	mu      sync.Mutex
	f       *os.File
	w       *bufio.Writer
	hash    *hashWriter
	started time.Time
	carry   []byte // fin d'un caractère UTF-8 coupé entre deux lectures
	closed  bool
}

type hashWriter struct {
	sum interface {
		Write([]byte) (int, error)
		Sum([]byte) []byte
	}
}

// Start ouvre un enregistrement. recordInput : enregistrer aussi la saisie.
func (s *Store) Start(instance, user, userName string, cols, rows uint, recordInput bool) (*Recorder, error) {
	if !nameRe.MatchString(instance) {
		return nil, errors.New("recordings : nom d'instance invalide")
	}
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	id := hex.EncodeToString(b)
	if err := os.MkdirAll(filepath.Join(s.dir, instance), 0o700); err != nil {
		return nil, err
	}
	castPath, _ := s.paths(instance, id)
	f, err := os.OpenFile(castPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	r := &Recorder{s: s, f: f, started: now, hash: &hashWriter{sum: sha256.New()}}
	r.w = bufio.NewWriterSize(io.MultiWriter(f, r.hash.sum), 32<<10)
	r.meta = Meta{ID: id, Instance: instance, User: user, UserName: userName, Origin: "console", Start: now,
		Cols: cols, Rows: rows, InputRecorded: recordInput, State: "running"}
	hdr, _ := json.Marshal(map[string]any{
		"version": 2, "width": cols, "height": rows, "timestamp": now.Unix(),
		"title": fmt.Sprintf("laBoxPilot : %s (%s)", instance, userName),
		"env":   map[string]string{"TERM": "xterm-256color", "SHELL": "/bin/bash"},
	})
	r.w.Write(append(hdr, '\n'))
	r.meta.Bytes = int64(len(hdr) + 1)
	if err := r.writeMeta(); err != nil {
		f.Close()
		os.Remove(castPath)
		return nil, err
	}
	s.mu.Lock()
	s.active[id] = true
	s.mu.Unlock()
	return r, nil
}

// ID renvoie l'identifiant de l'enregistrement.
func (r *Recorder) ID() string { return r.meta.ID }

func (r *Recorder) writeMeta() error {
	_, metaPath := r.s.paths(r.meta.Instance, r.meta.ID)
	b, err := json.MarshalIndent(r.meta, "", "  ")
	if err != nil {
		return err
	}
	tmp := metaPath + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, metaPath)
}

func (r *Recorder) event(kind string, data string) {
	if r.closed || r.meta.Truncated {
		return
	}
	line, _ := json.Marshal([]any{round(time.Since(r.started).Seconds()), kind, data})
	if r.meta.Bytes+int64(len(line))+1 > MaxBytes {
		r.meta.Truncated = true
		return
	}
	r.w.Write(line)
	r.w.WriteByte('\n')
	r.meta.Bytes += int64(len(line)) + 1
}

func round(f float64) float64 { return float64(int64(f*1e6)) / 1e6 }

// splitUTF8 garde en réserve la fin incomplète d'un caractère multi-octets
// pour la rattacher à la lecture suivante, et remplace les octets invalides.
func (r *Recorder) splitUTF8(p []byte) string {
	p = append(r.carry, p...)
	r.carry = nil
	cut := len(p)
	for i := 1; i <= utf8.UTFMax-1 && i <= len(p); i++ { // fin possible d'un caractère coupé
		b := p[len(p)-i]
		if b&0xC0 == 0x80 { // octet de suite : continuer à remonter
			continue
		}
		if b >= 0xC0 && !utf8.FullRune(p[len(p)-i:]) {
			cut = len(p) - i
		}
		break
	}
	r.carry = append([]byte(nil), p[cut:]...)
	return strings.ToValidUTF8(string(p[:cut]), "�")
}

// Output enregistre des octets écrits par le terminal.
func (r *Recorder) Output(p []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if s := r.splitUTF8(p); s != "" {
		r.event("o", s)
	}
}

// Input enregistre la saisie, si l'option est activée.
func (r *Recorder) Input(p []byte) {
	if !r.meta.InputRecorded {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.event("i", strings.ToValidUTF8(string(p), "�"))
}

// Resize enregistre un changement de taille du terminal.
func (r *Recorder) Resize(cols, rows uint) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.event("r", fmt.Sprintf("%dx%d", cols, rows))
}

// Close termine l'enregistrement et renvoie ses métadonnées finales.
func (r *Recorder) Close(exitCode *int) (Meta, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return r.meta, nil
	}
	r.closed = true
	if len(r.carry) > 0 {
		r.closed = false
		r.event("o", "�")
		r.closed = true
	}
	err := r.w.Flush()
	if cerr := r.f.Close(); err == nil {
		err = cerr
	}
	r.meta.End = time.Now().UTC()
	r.meta.ExitCode = exitCode
	r.meta.State = "done"
	r.meta.SHA256 = hex.EncodeToString(r.hash.sum.Sum(nil))
	r.s.mu.Lock()
	delete(r.s.active, r.meta.ID)
	r.s.mu.Unlock()
	if werr := r.writeMeta(); err == nil {
		err = werr
	}
	return r.meta, err
}

// List renvoie les enregistrements, du plus récent au plus ancien.
func (s *Store) List() ([]Meta, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, err
	}
	var out []Meta
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		files, _ := filepath.Glob(filepath.Join(s.dir, e.Name(), "*.json"))
		for _, f := range files {
			if m, err := s.readMeta(f); err == nil {
				out = append(out, m)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Start.After(out[j].Start) })
	return out, nil
}

func (s *Store) readMeta(file string) (Meta, error) {
	var m Meta
	b, err := os.ReadFile(file)
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(b, &m); err != nil || !idRe.MatchString(m.ID) || !nameRe.MatchString(m.Instance) {
		return Meta{}, errors.New("métadonnées invalides")
	}
	s.mu.Lock()
	live := s.active[m.ID]
	s.mu.Unlock()
	if m.State == "running" && !live {
		m.State = "interrupted"
	}
	return m, nil
}

// Get renvoie les métadonnées et le chemin du .cast d'un enregistrement.
func (s *Store) Get(id string) (Meta, string, error) {
	if !idRe.MatchString(id) {
		return Meta{}, "", ErrNotFound
	}
	files, _ := filepath.Glob(filepath.Join(s.dir, "*", id+".json"))
	if len(files) != 1 {
		return Meta{}, "", ErrNotFound
	}
	m, err := s.readMeta(files[0])
	if err != nil {
		return Meta{}, "", ErrNotFound
	}
	cast, _ := s.paths(m.Instance, m.ID)
	return m, cast, nil
}

// Verify recalcule l'empreinte du .cast et la compare à celle des métadonnées.
func (s *Store) Verify(id string) (bool, error) {
	m, cast, err := s.Get(id)
	if err != nil {
		return false, err
	}
	if m.SHA256 == "" {
		return false, errors.New("session non terminée : pas d'empreinte")
	}
	f, err := os.Open(cast)
	if err != nil {
		return false, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return false, err
	}
	return hex.EncodeToString(h.Sum(nil)) == m.SHA256, nil
}

// Remove supprime un enregistrement (rétention).
func (s *Store) Remove(id string) error {
	m, cast, err := s.Get(id)
	if err != nil {
		return err
	}
	_, meta := s.paths(m.Instance, m.ID)
	if err := os.Remove(cast); err != nil && !os.IsNotExist(err) {
		return err
	}
	return os.Remove(meta)
}

// Purge supprime tous les enregistrements, sauf ceux des sessions en cours
// (et les fichiers de moins de 10 s, qu'une session vient peut-être d'ouvrir).
// Renvoie le nombre de sessions supprimées et les octets libérés.
func (s *Store) Purge() (n int, freed int64, err error) {
	dirs, err := os.ReadDir(s.dir)
	if err != nil {
		return 0, 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	recent := time.Now().Add(-10 * time.Second)
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		sub := filepath.Join(s.dir, d.Name())
		files, _ := os.ReadDir(sub)
		ids := map[string]bool{}
		for _, f := range files {
			name := f.Name()
			ext := filepath.Ext(name)
			if f.IsDir() || (ext != ".cast" && ext != ".json") {
				continue
			}
			id := strings.TrimSuffix(name, ext)
			info, ierr := f.Info()
			if ierr != nil || s.active[id] || info.ModTime().After(recent) {
				continue
			}
			if rerr := os.Remove(filepath.Join(sub, name)); rerr != nil && !os.IsNotExist(rerr) {
				if err == nil {
					err = rerr
				}
				continue
			}
			freed += info.Size()
			ids[id] = true
		}
		n += len(ids)
		_ = os.Remove(sub) // dossier d'instance vide : supprimé, sinon gardé
	}
	return n, freed, err
}
