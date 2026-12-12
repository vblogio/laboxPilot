// Package audit tient le journal des appels MCP : un fichier JSON Lines en
// ajout seul (0600) dont chaque ligne est chaînée à la précédente par un
// hachage SHA-256, pour détecter toute modification, suppression ou
// insertion après coup.
//
// Chaque ligne : {"event":{...},"prev":"<hash précédent>","hash":"<sha256(prev + event)>"}.
//
// Follow permet de suivre le journal en direct (équivalent de tail -f) : un
// instantané cohérent du fichier puis chaque événement ajouté ensuite.
package audit

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Event est un appel enregistré.
type Event struct {
	Time       time.Time      `json:"time"`
	User       string         `json:"user,omitempty"` // compte connecté à l'interface web (vide : appel MCP)
	TokenID    string         `json:"tokenId,omitempty"`
	TokenName  string         `json:"tokenName,omitempty"`
	Instance   string         `json:"instance"`
	Tool       string         `json:"tool"`
	Args       map[string]any `json:"args,omitempty"`
	OK         bool           `json:"ok"`
	Error      string         `json:"error,omitempty"`
	ExitCode   *int           `json:"exitCode,omitempty"`
	DurationMs int64          `json:"durationMs"`
}

type entry struct {
	Event json.RawMessage `json:"event"`
	Prev  string          `json:"prev"`
	Hash  string          `json:"hash"`
}

const genesis = "0000000000000000000000000000000000000000000000000000000000000000"

func chain(prev string, event []byte) string {
	h := sha256.New()
	h.Write([]byte(prev))
	h.Write(event)
	return hex.EncodeToString(h.Sum(nil))
}

// Log est un journal ouvert en ajout.
type Log struct {
	mu   sync.Mutex
	f    *os.File
	path string
	last string
	subs map[chan Event]struct{}
}

// Open ouvre (ou crée) le journal et reprend la chaîne au dernier hachage.
func Open(file string) (*Log, error) {
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return nil, err
	}
	last := genesis
	if _, err := os.Stat(file); err == nil {
		if _, last, err = verify(file); err != nil {
			return nil, fmt.Errorf("journal d'audit corrompu : %w", err)
		}
	}
	f, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	return &Log{f: f, path: file, last: last, subs: map[chan Event]struct{}{}}, nil
}

// Close ferme le journal.
func (l *Log) Close() error { return l.f.Close() }

// Append ajoute un événement et le force sur disque.
func (l *Log) Append(ev Event) error {
	if ev.Time.IsZero() {
		ev.Time = time.Now().UTC()
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	e := entry{Event: raw, Prev: l.last, Hash: chain(l.last, raw)}
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	if _, err := l.f.Write(append(line, '\n')); err != nil {
		return err
	}
	if err := l.f.Sync(); err != nil {
		return err
	}
	l.last = e.Hash
	for ch := range l.subs {
		select {
		case ch <- ev:
		default: // abonné trop lent : on le décroche, il se réabonnera (nouvel instantané)
			delete(l.subs, ch)
			close(ch)
		}
	}
	return nil
}

// Follow renvoie tout le journal (du plus ancien au plus récent) et un canal qui
// reçoit chaque événement ajouté ensuite, sans trou ni doublon : la lecture et
// l'abonnement se font sous le verrou d'écriture. Le canal est fermé par stop,
// par StopFollowers, ou si l'abonné prend plus de buf événements de retard.
func (l *Log) Follow(buf int) (snapshot []Event, events <-chan Event, stop func(), err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	snapshot, err = Read(l.path, 0)
	if err != nil && !os.IsNotExist(err) {
		return nil, nil, nil, err
	}
	ch := make(chan Event, buf)
	l.subs[ch] = struct{}{}
	stop = func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		if _, ok := l.subs[ch]; ok {
			delete(l.subs, ch)
			close(ch)
		}
	}
	return snapshot, ch, stop, nil
}

// Reset vide le journal (maintenance) et repart d'une chaîne neuve depuis le
// hachage initial. Renvoie le nombre d'entrées supprimées. Les abonnés sont
// décrochés : ils se réabonnent et reçoivent un instantané vide.
func (l *Log) Reset() (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	n, _, _ := verify(l.path) // simple décompte : une chaîne rompue se purge aussi
	if err := l.f.Truncate(0); err != nil {
		return 0, err
	}
	if err := l.f.Sync(); err != nil {
		return 0, err
	}
	l.last = genesis
	for ch := range l.subs {
		delete(l.subs, ch)
		close(ch)
	}
	return n, nil
}

// StopFollowers ferme tous les abonnements (arrêt du serveur).
func (l *Log) StopFollowers() {
	l.mu.Lock()
	defer l.mu.Unlock()
	for ch := range l.subs {
		delete(l.subs, ch)
		close(ch)
	}
}

// Read renvoie les n derniers événements du journal (tous si n <= 0), du plus
// ancien au plus récent. Elle ne contrôle pas la chaîne : voir Verify.
func Read(file string, n int) ([]Event, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	var out []Event
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var e entry
		if err := json.Unmarshal(line, &e); err != nil {
			return nil, fmt.Errorf("entrée illisible : %w", err)
		}
		var ev Event
		if err := json.Unmarshal(e.Event, &ev); err != nil {
			return nil, fmt.Errorf("événement illisible : %w", err)
		}
		out = append(out, ev)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if n > 0 && len(out) > n {
		out = out[len(out)-n:]
	}
	return out, nil
}

// Verify relit le journal et contrôle la chaîne ; renvoie le nombre d'entrées.
func Verify(file string) (int, error) {
	n, _, err := verify(file)
	return n, err
}

func verify(file string) (int, string, error) {
	f, err := os.Open(file)
	if err != nil {
		return 0, "", err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	prev, n := genesis, 0
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		n++
		var e entry
		if err := json.Unmarshal(line, &e); err != nil {
			return n, prev, fmt.Errorf("ligne %d illisible : %w", n, err)
		}
		if e.Prev != prev {
			return n, prev, fmt.Errorf("ligne %d : chaîne rompue (entrée supprimée, insérée ou déplacée)", n)
		}
		if chain(e.Prev, e.Event) != e.Hash {
			return n, prev, fmt.Errorf("ligne %d : contenu modifié", n)
		}
		prev = e.Hash
	}
	if err := sc.Err(); err != nil {
		return n, prev, err
	}
	return n, prev, nil
}
