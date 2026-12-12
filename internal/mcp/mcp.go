// Package mcp expose les instances à un client MCP (Model Context Protocol)
// en transport « Streamable HTTP » : JSON-RPC 2.0 par POST sur une route par
// instance (/mcp/<instance>), réponses JSON, sans flux ni session. Le jeton
// Bearer est vérifié ici (portée de l'instance) et chaque appel d'outil est
// consigné dans le journal d'audit.
package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/vLab-BZH/laboxpilot/internal/audit"
	"github.com/vLab-BZH/laboxpilot/internal/docker"
	"github.com/vLab-BZH/laboxpilot/internal/instances"
	"github.com/vLab-BZH/laboxpilot/internal/tokens"
)

// Versions du protocole acceptées, la plus récente d'abord.
var protocolVersions = []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}

// ProtocolVersions renvoie les versions du protocole MCP acceptées, la plus récente d'abord.
func ProtocolVersions() []string { return slices.Clone(protocolVersions) }

// Runner exécute des actions dans le conteneur d'une instance (docker.Client).
type Runner interface {
	Exec(ctx context.Context, name string, o docker.ExecOpts) (*docker.ExecResult, error)
	PutFile(ctx context.Context, name, file string, data []byte, mode int64, uid, gid int) error
	GetFile(ctx context.Context, name, file string, max int64) ([]byte, error)
}

// Instances donne accès à la configuration des instances.
type Instances interface {
	Get(name string) (instances.Instance, bool)
}

// Tokens vérifie les jetons.
type Tokens interface {
	Lookup(secret string) (tokens.Token, bool)
}

// Server répond aux requêtes MCP.
type Server struct {
	Instances Instances
	Runner    Runner
	Tokens    Tokens
	Audit     *audit.Log // nil : pas de journal
	MaxBody   int64      // taille maximale d'une requête (défaut 8 Mio)
	MaxOutput int        // octets de sortie conservés par flux (défaut 256 Kio)
	Version   string
}

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

const (
	errParse          = -32700
	errInvalidRequest = -32600
	errMethod         = -32601
	errParams         = -32602
)

func (s *Server) maxBody() int64 {
	if s.MaxBody > 0 {
		return s.MaxBody
	}
	return 8 << 20
}

func (s *Server) maxOutput() int {
	if s.MaxOutput > 0 {
		return s.MaxOutput
	}
	return 256 << 10
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "méthode non prise en charge", http.StatusMethodNotAllowed)
		return
	}
	// Authentification d'abord : un inconnu ne doit pas savoir quelles instances existent.
	secret, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	tok, ok := s.Tokens.Lookup(strings.TrimSpace(secret))
	if !ok {
		w.Header().Set("WWW-Authenticate", `Bearer realm="laboxpilot"`)
		http.Error(w, "jeton manquant, invalide ou expiré", http.StatusUnauthorized)
		return
	}
	name := r.PathValue("instance")
	if !tok.Allows(name) {
		http.Error(w, "ce jeton ne donne pas accès à cette instance", http.StatusForbidden)
		return
	}
	inst, ok := s.Instances.Get(name)
	if !ok {
		http.Error(w, "instance introuvable", http.StatusNotFound)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, s.maxBody()))
	if err != nil {
		reply(w, response{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &rpcError{errInvalidRequest, "requête trop volumineuse"}})
		return
	}
	var req request
	if err := json.Unmarshal(body, &req); err != nil || req.JSONRPC != "2.0" {
		reply(w, response{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &rpcError{errParse, "message JSON-RPC 2.0 attendu (les lots ne sont pas pris en charge)"}})
		return
	}
	if len(req.ID) == 0 || req.Method == "" {
		w.WriteHeader(http.StatusAccepted) // notification
		return
	}
	res := response{JSONRPC: "2.0", ID: req.ID}
	res.Result, res.Error = s.call(r.Context(), &session{inst: inst, tok: tok}, req)
	reply(w, res)
}

func reply(w http.ResponseWriter, res response) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(res)
}

// session regroupe ce qu'un appel d'outil doit connaître.
type session struct {
	inst instances.Instance
	tok  tokens.Token
}

func (s *Server) call(ctx context.Context, ses *session, req request) (any, *rpcError) {
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		v := protocolVersions[0]
		if slices.Contains(protocolVersions, p.ProtocolVersion) {
			v = p.ProtocolVersion
		}
		return map[string]any{
			"protocolVersion": v,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": "laboxpilot", "title": "laBoxPilot : " + ses.inst.Name, "version": s.Version},
			"instructions":    instructions(ses.inst),
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		var list []toolDef
		for _, d := range defs {
			if ses.inst.ToolEnabled(d.Name) {
				if d.Name == "exec" && ses.inst.Root {
					d = execRootDef()
				}
				list = append(list, d)
			}
		}
		return map[string]any{"tools": list}, nil
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if json.Unmarshal(req.Params, &p) != nil {
			return nil, &rpcError{errParams, "paramètres invalides"}
		}
		h, ok := handlers[p.Name]
		if !ok {
			return nil, &rpcError{errParams, "outil inconnu : " + p.Name}
		}
		if len(p.Arguments) == 0 || string(p.Arguments) == "null" {
			p.Arguments = json.RawMessage("{}")
		}
		if !ses.inst.ToolEnabled(p.Name) {
			return toolError(argError("outil désactivé pour cette instance : " + p.Name)), nil
		}
		start := time.Now()
		out, rec, err := h(&toolCall{s: s, ctx: ctx, inst: ses.inst}, p.Arguments)
		s.record(ses, p.Name, rec, err, time.Since(start))
		if err != nil {
			return toolError(err), nil
		}
		text, _ := json.MarshalIndent(out, "", " ")
		return map[string]any{
			"content":           []any{map[string]any{"type": "text", "text": string(text)}},
			"structuredContent": out,
		}, nil
	}
	return nil, &rpcError{errMethod, "méthode inconnue : " + req.Method}
}

// record consigne l'appel dans le journal d'audit.
func (s *Server) record(ses *session, tool string, rec *auditInfo, err error, d time.Duration) {
	if s.Audit == nil {
		return
	}
	ev := audit.Event{
		TokenID: ses.tok.ID, TokenName: ses.tok.Name, Instance: ses.inst.Name,
		Tool: tool, OK: err == nil, DurationMs: d.Milliseconds(),
	}
	if rec != nil {
		ev.Args, ev.ExitCode = rec.args, rec.exitCode
	}
	if err != nil {
		ev.Error = err.Error()
	}
	if e := s.Audit.Append(ev); e != nil {
		slog.Error("audit", "err", e)
	}
}

// toolError renvoie une erreur d'outil lisible par le modèle (isError).
func toolError(err error) map[string]any {
	msg := err.Error()
	var arg argError
	var de *docker.Error
	switch {
	case errors.As(err, &arg):
	case errors.Is(err, docker.ErrTooLarge), errors.Is(err, docker.ErrNotRegular):
	case docker.IsNotFound(err):
		msg = "introuvable : " + msg
	case errors.As(err, &de) && de.Status == http.StatusConflict:
		msg = "l'instance n'est pas démarrée"
	case errors.Is(err, context.DeadlineExceeded):
		msg = "délai dépassé"
	default:
		slog.Error("mcp", "err", err)
		msg = "erreur interne (voir les journaux du serveur)"
	}
	return map[string]any{"content": []any{map[string]any{"type": "text", "text": msg}}, "isError": true}
}
