// Package tokens gère les jetons d'accès personnels au serveur MCP. Un jeton
// est limité à certaines instances (ou à toutes avec "*"), peut expirer, et
// n'est conservé que haché (SHA-256) dans DATA_DIR/.tokens.json (0600).
//
// Le fichier est partagé entre le serveur et la CLI : il est relu à chaque
// opération.
package tokens

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	fileName   = ".tokens.json"
	prefix     = "lbp_"
	MaxNameLen = 80
	maxTokens  = 200
	touchEvery = time.Minute
	// Any est la portée « toutes les instances ».
	Any = "*"
)

var (
	ErrNotFound = errors.New("jeton introuvable")
	ErrInvalid  = errors.New("jeton invalide : nom et portée obligatoires")
	ErrTooMany  = errors.New("trop de jetons : en révoquer avant d'en créer")
)

// Token est un jeton enregistré. Le secret n'existe qu'à sa création.
type Token struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Owner    string    `json:"owner,omitempty"` // compte qui a créé le jeton ; vide : créé par la CLI
	Hash     string    `json:"hash"`
	Scope    []string  `json:"scope"`
	Created  time.Time `json:"created"`
	Expires  time.Time `json:"expires,omitzero"`
	LastUsed time.Time `json:"lastUsed,omitzero"`
}

// Allows indique si le jeton donne accès à l'instance.
func (t Token) Allows(instance string) bool {
	return slices.Contains(t.Scope, Any) || slices.Contains(t.Scope, instance)
}

// Info est la vue d'un jeton (sans hachage).
type Info struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Owner    string    `json:"owner,omitempty"`
	Scope    []string  `json:"scope"`
	Created  time.Time `json:"created"`
	Expires  time.Time `json:"expires,omitzero"`
	LastUsed time.Time `json:"lastUsed,omitzero"`
}

func (t *Token) info() Info {
	return Info{ID: t.ID, Name: t.Name, Owner: t.Owner, Scope: slices.Clone(t.Scope), Created: t.Created, Expires: t.Expires, LastUsed: t.LastUsed}
}

// Store conserve les jetons.
type Store struct {
	mu     sync.Mutex
	file   string
	tokens []*Token
	now    func() time.Time
}

// Open charge (ou crée) les jetons de dir.
func Open(dir string) (*Store, error) {
	s := &Store{file: filepath.Join(dir, fileName), now: time.Now}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s, s.reload()
}

// reload relit le fichier à chaque opération (quelques centaines d'octets) :
// la date de modification ne suffit pas à détecter un changement, deux
// écritures rapprochées pouvant porter la même.
func (s *Store) reload() error {
	b, err := os.ReadFile(s.file)
	if errors.Is(err, os.ErrNotExist) {
		s.tokens = nil
		return nil
	}
	if err != nil {
		return err
	}
	var l []*Token
	if err := json.Unmarshal(b, &l); err != nil {
		return errors.New(s.file + " invalide : " + err.Error())
	}
	s.tokens = l
	return nil
}

func (s *Store) save() error {
	b, err := json.MarshalIndent(s.tokens, "", " ")
	if err != nil {
		return err
	}
	tmp := s.file + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.file)
}

func random(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func hash(secret string) string {
	h := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(h[:])
}

// Create crée un jeton valable pour les instances de scope ; ttl nul : sans
// expiration. Le secret n'est renvoyé qu'ici.
func (s *Store) Create(name string, scope []string, ttl time.Duration) (string, Info, error) {
	return s.CreateFor("", name, scope, ttl)
}

// CreateFor est Create pour le compte owner (vide : créé par la CLI).
func (s *Store) CreateFor(owner, name string, scope []string, ttl time.Duration) (string, Info, error) {
	name = strings.Join(strings.Fields(name), " ")
	if name == "" || utf8.RuneCountInString(name) > MaxNameLen || len(scope) == 0 {
		return "", Info{}, ErrInvalid
	}
	for _, sc := range scope {
		if sc == "" {
			return "", Info{}, ErrInvalid
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.reload(); err != nil {
		return "", Info{}, err
	}
	if len(s.tokens) >= maxTokens {
		return "", Info{}, ErrTooMany
	}
	secret := prefix + random(32)
	now := s.now().UTC()
	t := &Token{ID: random(9), Name: name, Owner: owner, Hash: hash(secret), Scope: slices.Clone(scope), Created: now}
	if ttl > 0 {
		t.Expires = now.Add(ttl)
	}
	s.tokens = append(s.tokens, t)
	if err := s.save(); err != nil {
		s.tokens = s.tokens[:len(s.tokens)-1]
		return "", Info{}, err
	}
	return secret, t.info(), nil
}

// Lookup renvoie le jeton correspondant au secret s'il existe et n'a pas expiré.
func (s *Store) Lookup(secret string) (Token, bool) {
	if !strings.HasPrefix(secret, prefix) {
		return Token{}, false
	}
	h := hash(secret)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.reload() != nil {
		return Token{}, false
	}
	now := s.now()
	for _, t := range s.tokens {
		if t.Hash != h {
			continue
		}
		if !t.Expires.IsZero() && now.After(t.Expires) {
			return Token{}, false
		}
		if now.Sub(t.LastUsed) > touchEvery {
			t.LastUsed = now.UTC()
			_ = s.save()
		}
		return *t, true
	}
	return Token{}, false
}

// List renvoie les jetons, les plus récents d'abord.
func (s *Store) List() []Info {
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = s.reload()
	out := make([]Info, 0, len(s.tokens))
	for _, t := range s.tokens {
		out = append(out, t.info())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.After(out[j].Created) })
	return out
}

// Revoke supprime un jeton.
func (s *Store) Revoke(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.reload(); err != nil {
		return err
	}
	for i, t := range s.tokens {
		if t.ID == id {
			s.tokens = append(s.tokens[:i], s.tokens[i+1:]...)
			return s.save()
		}
	}
	return ErrNotFound
}
