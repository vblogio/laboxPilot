package ws

import (
	"bufio"
	"bytes"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// hijackWriter donne à Accept un côté d'un tube mémoire.
type hijackWriter struct {
	*httptest.ResponseRecorder
	conn net.Conn
}

func (h hijackWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return h.conn, bufio.NewReadWriter(bufio.NewReader(h.conn), bufio.NewWriter(h.conn)), nil
}

const key = "dGhlIHNhbXBsZSBub25jZQ==" // exemple de la RFC 6455

func handshake(t *testing.T) (*Conn, net.Conn, *bufio.Reader) {
	t.Helper()
	srv, cli := net.Pipe()
	r := httptest.NewRequest("GET", "/ws", nil)
	r.Host = "exemple.test"
	r.Header.Set("Upgrade", "websocket")
	r.Header.Set("Connection", "keep-alive, Upgrade")
	r.Header.Set("Sec-WebSocket-Version", "13")
	r.Header.Set("Sec-WebSocket-Key", key)
	r.Header.Set("Origin", "https://exemple.test")
	type res struct {
		c   *Conn
		err error
	}
	ch := make(chan res, 1)
	go func() {
		c, err := Accept(hijackWriter{httptest.NewRecorder(), srv}, r, nil)
		ch <- res{c, err}
	}()
	br := bufio.NewReader(cli)
	resp, err := http.ReadResponse(br, r)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha1.Sum([]byte(key + guid))
	if resp.StatusCode != 101 || resp.Header.Get("Sec-WebSocket-Accept") != base64.StdEncoding.EncodeToString(sum[:]) {
		t.Fatalf("poignée de main : %d %v", resp.StatusCode, resp.Header)
	}
	a := <-ch
	if a.err != nil {
		t.Fatal(a.err)
	}
	t.Cleanup(func() { cli.Close(); srv.Close() })
	return a.c, cli, br
}

// maskedFrame construit une trame du client (masquée).
func maskedFrame(fin bool, op byte, payload []byte) []byte {
	var b bytes.Buffer
	first := op
	if fin {
		first |= 0x80
	}
	b.WriteByte(first)
	switch n := len(payload); {
	case n < 126:
		b.WriteByte(0x80 | byte(n))
	case n < 1<<16:
		b.WriteByte(0x80 | 126)
		binary.Write(&b, binary.BigEndian, uint16(n))
	default:
		b.WriteByte(0x80 | 127)
		binary.Write(&b, binary.BigEndian, uint64(n))
	}
	mask := []byte{1, 2, 3, 4}
	b.Write(mask)
	for i, c := range payload {
		b.WriteByte(c ^ mask[i%4])
	}
	return b.Bytes()
}

func serverFrame(t *testing.T, br *bufio.Reader) (byte, []byte) {
	t.Helper()
	var h [2]byte
	if _, err := io.ReadFull(br, h[:]); err != nil {
		t.Fatal(err)
	}
	n := int(h[1] & 0x7F)
	if h[1]&0x80 != 0 {
		t.Fatal("le serveur ne doit pas masquer")
	}
	if n == 126 {
		var l [2]byte
		io.ReadFull(br, l[:])
		n = int(binary.BigEndian.Uint16(l[:]))
	}
	p := make([]byte, n)
	io.ReadFull(br, p)
	return h[0] & 0x0F, p
}

func TestEchangeEtFragmentation(t *testing.T) {
	c, cli, br := handshake(t)
	go func() {
		cli.Write(maskedFrame(true, OpText, []byte("bonjour")))
		cli.Write(maskedFrame(false, OpBinary, []byte("ab")))
		cli.Write(maskedFrame(true, OpPing, []byte("p"))) // contrôle intercalé
		cli.Write(maskedFrame(true, 0x0, []byte("cd")))
		cli.Write(maskedFrame(true, OpBinary, bytes.Repeat([]byte("x"), 70000)))
	}()
	op, d, err := c.Read()
	if err != nil || op != OpText || string(d) != "bonjour" {
		t.Fatalf("texte : %d %q %v", op, d, err)
	}
	pong := make(chan [2]any, 1)
	go func() { o, p := serverFrame(t, br); pong <- [2]any{o, string(p)} }()
	op, d, err = c.Read()
	if err != nil || op != OpBinary || string(d) != "abcd" {
		t.Fatalf("fragmenté : %d %q %v", op, d, err)
	}
	if p := <-pong; p[0] != byte(OpPong) || p[1] != "p" {
		t.Fatalf("pong : %v", p)
	}
	if _, d, err = c.Read(); err != nil || len(d) != 70000 {
		t.Fatalf("grand message : %d %v", len(d), err)
	}
	go c.Write(OpBinary, bytes.Repeat([]byte("y"), 300))
	if o, p := serverFrame(t, br); o != OpBinary || len(p) != 300 {
		t.Fatalf("envoi : %d %d", o, len(p))
	}
}

func TestFermeture(t *testing.T) {
	c, cli, br := handshake(t)
	go cli.Write(maskedFrame(true, OpClose, []byte{0x03, 0xE8}))
	go func() { serverFrame(t, br) }()
	if _, _, err := c.Read(); err != io.EOF {
		t.Fatalf("fermeture : %v", err)
	}
}

func TestProtocoleRefuse(t *testing.T) {
	for name, frame := range map[string][]byte{
		"non masquée":            {0x81, 0x01, 'x'},
		"RSV":                    append([]byte{0xC1, 0x80}, 1, 2, 3, 4),
		"opcode inconnu":         maskedFrame(true, 0x3, nil),
		"continuation orpheline": maskedFrame(true, 0x0, []byte("x")),
		"ping fragmenté":         maskedFrame(false, OpPing, nil),
		"texte non UTF-8":        maskedFrame(true, OpText, []byte{0xff, 0xfe}),
	} {
		c, cli, _ := handshake(t)
		go cli.Write(frame)
		if _, _, err := c.Read(); err == nil {
			t.Errorf("%s : erreur attendue", name)
		}
	}
}

func TestOrigineEtEntetes(t *testing.T) {
	mk := func(mod func(*http.Request)) int {
		r := httptest.NewRequest("GET", "/ws", nil)
		r.Host = "exemple.test"
		r.Header.Set("Upgrade", "websocket")
		r.Header.Set("Connection", "Upgrade")
		r.Header.Set("Sec-WebSocket-Version", "13")
		r.Header.Set("Sec-WebSocket-Key", key)
		mod(r)
		rec := httptest.NewRecorder()
		_, err := Accept(rec, r, nil)
		if err == nil {
			t.Fatal("Accept ne devrait pas réussir sans détournement ou avec une requête refusée")
		}
		return rec.Code
	}
	if c := mk(func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") }); c != 403 {
		t.Fatalf("origine étrangère : %d", c)
	}
	if c := mk(func(r *http.Request) { r.Header.Del("Upgrade") }); c != 400 {
		t.Fatalf("sans Upgrade : %d", c)
	}
	if c := mk(func(r *http.Request) { r.Header.Set("Sec-WebSocket-Key", "court") }); c != 400 {
		t.Fatalf("clé invalide : %d", c)
	}
	_ = strings.ToLower
}
