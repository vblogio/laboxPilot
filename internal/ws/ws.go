// Package ws est un serveur WebSocket minimal (RFC 6455), bibliothèque standard
// seulement : poignée de main, trames masquées du client, fragmentation,
// ping/pong et fermeture. Pas d'extensions (pas de compression).
package ws

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Codes d'opération.
const (
	OpText   = 0x1
	OpBinary = 0x2
	OpClose  = 0x8
	OpPing   = 0x9
	OpPong   = 0xA
)

// MaxMessage borne la taille d'un message reçu (la saisie d'un terminal est minuscule).
const MaxMessage = 1 << 20

const guid = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

var (
	ErrNotWebSocket = errors.New("ws : requête WebSocket attendue")
	ErrTooBig       = errors.New("ws : message trop grand")
	ErrProtocol     = errors.New("ws : violation du protocole")
)

// Conn est une connexion WebSocket côté serveur.
type Conn struct {
	c    net.Conn
	br   *bufio.Reader
	wmu  sync.Mutex
	done bool
	idle time.Duration // > 0 : délai maximal entre deux trames reçues (pong compris)
}

// Accept effectue la poignée de main. origin (facultatif) valide l'en-tête Origin ;
// sans lui, seule une origine de même hôte est acceptée (ou l'absence d'origine :
// un client qui n'est pas un navigateur).
func Accept(w http.ResponseWriter, r *http.Request, origin func(string) bool) (*Conn, error) {
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") || !headerHas(r.Header, "Connection", "upgrade") ||
		r.Method != http.MethodGet || r.Header.Get("Sec-WebSocket-Version") != "13" {
		http.Error(w, "WebSocket attendu", http.StatusBadRequest)
		return nil, ErrNotWebSocket
	}
	if o := r.Header.Get("Origin"); o != "" {
		ok := strings.HasSuffix(o, "://"+r.Host)
		if origin != nil {
			ok = origin(o)
		}
		if !ok {
			http.Error(w, "origine refusée", http.StatusForbidden)
			return nil, errors.New("ws : origine refusée")
		}
	}
	key := r.Header.Get("Sec-WebSocket-Key")
	if k, err := base64.StdEncoding.DecodeString(key); err != nil || len(k) != 16 {
		http.Error(w, "clé invalide", http.StatusBadRequest)
		return nil, ErrNotWebSocket
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "détournement impossible", http.StatusInternalServerError)
		return nil, errors.New("ws : le serveur ne permet pas le détournement")
	}
	conn, rw, err := hj.Hijack()
	if err != nil {
		return nil, err
	}
	sum := sha1.Sum([]byte(key + guid))
	resp := "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " +
		base64.StdEncoding.EncodeToString(sum[:]) + "\r\n\r\n"
	_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.WriteString(conn, resp); err != nil {
		conn.Close()
		return nil, err
	}
	_ = conn.SetWriteDeadline(time.Time{})
	return &Conn{c: conn, br: rw.Reader}, nil
}

func headerHas(h http.Header, name, token string) bool {
	for _, v := range h.Values(name) {
		for _, p := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(p), token) {
				return true
			}
		}
	}
	return false
}

// Read renvoie le prochain message de données (texte ou binaire). Les trames de
// contrôle sont traitées ici : ping reçoit un pong, close est acquittée et
// renvoie io.EOF. Les messages texte doivent être de l'UTF-8 valide.
func (c *Conn) Read() (op byte, data []byte, err error) {
	var msg []byte
	var msgOp byte
	for {
		if c.idle > 0 {
			_ = c.c.SetReadDeadline(time.Now().Add(c.idle))
		}
		fin, o, payload, err := c.frame()
		if err != nil {
			return 0, nil, err
		}
		switch o {
		case OpPing:
			_ = c.write(OpPong, payload)
			continue
		case OpPong:
			continue
		case OpClose:
			_ = c.write(OpClose, payload)
			return 0, nil, io.EOF
		case OpText, OpBinary:
			if msg != nil || msgOp != 0 {
				return 0, nil, ErrProtocol // nouveau message au milieu d'un fragmenté
			}
			msgOp = o
		case 0x0: // continuation
			if msgOp == 0 {
				return 0, nil, ErrProtocol
			}
		default:
			return 0, nil, ErrProtocol
		}
		if len(msg)+len(payload) > MaxMessage {
			return 0, nil, ErrTooBig
		}
		msg = append(msg, payload...)
		if fin {
			if msgOp == OpText && !utf8.Valid(msg) {
				return 0, nil, ErrProtocol
			}
			return msgOp, msg, nil
		}
		if msg == nil {
			msg = []byte{}
		}
	}
}

func (c *Conn) frame() (fin bool, op byte, payload []byte, err error) {
	var h [2]byte
	if _, err = io.ReadFull(c.br, h[:]); err != nil {
		return
	}
	fin = h[0]&0x80 != 0
	if h[0]&0x70 != 0 { // RSV : aucune extension négociée
		err = ErrProtocol
		return
	}
	op = h[0] & 0x0F
	if h[1]&0x80 == 0 { // le client doit masquer
		err = ErrProtocol
		return
	}
	n := uint64(h[1] & 0x7F)
	switch n {
	case 126:
		var b [2]byte
		if _, err = io.ReadFull(c.br, b[:]); err != nil {
			return
		}
		n = uint64(binary.BigEndian.Uint16(b[:]))
	case 127:
		var b [8]byte
		if _, err = io.ReadFull(c.br, b[:]); err != nil {
			return
		}
		n = binary.BigEndian.Uint64(b[:])
	}
	if op >= 0x8 && (n > 125 || !fin) { // contrôle : court et non fragmenté
		err = ErrProtocol
		return
	}
	if n > MaxMessage {
		err = ErrTooBig
		return
	}
	var mask [4]byte
	if _, err = io.ReadFull(c.br, mask[:]); err != nil {
		return
	}
	payload = make([]byte, n)
	if _, err = io.ReadFull(c.br, payload); err != nil {
		return
	}
	for i := range payload {
		payload[i] ^= mask[i%4]
	}
	return
}

func (c *Conn) write(op byte, data []byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if c.done {
		return net.ErrClosed
	}
	hdr := []byte{0x80 | op}
	switch n := len(data); {
	case n < 126:
		hdr = append(hdr, byte(n))
	case n < 1<<16:
		hdr = append(hdr, 126, byte(n>>8), byte(n))
	default:
		hdr = append(hdr, 127)
		hdr = binary.BigEndian.AppendUint64(hdr, uint64(n))
	}
	_ = c.c.SetWriteDeadline(time.Now().Add(15 * time.Second))
	if _, err := c.c.Write(append(hdr, data...)); err != nil {
		return err
	}
	return nil
}

// Write envoie un message (OpText ou OpBinary).
func (c *Conn) Write(op byte, data []byte) error { return c.write(op, data) }

// Ping envoie un ping (maintien de la connexion derrière un proxy).
func (c *Conn) Ping() error { return c.write(OpPing, nil) }

// Close envoie la trame de fermeture (code 1000) et ferme la connexion.
func (c *Conn) Close() error {
	_ = c.write(OpClose, []byte{0x03, 0xE8})
	c.wmu.Lock()
	c.done = true
	c.wmu.Unlock()
	return c.c.Close()
}

// SetIdleTimeout ferme la lecture si aucune trame (données, ping ou pong) n'arrive
// pendant d. Avec des pings réguliers du serveur, détecte un navigateur disparu.
// Remplace SetReadDeadline ; 0 désactive.
func (c *Conn) SetIdleTimeout(d time.Duration) { c.idle = d }

// SetReadDeadline borne la prochaine lecture.
func (c *Conn) SetReadDeadline(t time.Time) error { return c.c.SetReadDeadline(t) }
