// Package mcp expose les instances à un client MCP (Model Context Protocol)
// sur une route par instance (/mcp/<instance>). Le protocole (JSON-RPC 2.0 par
// POST, « Streamable HTTP » sans flux ni session) est celui de vBlogLib/mcp ;
// ce paquet vérifie le jeton Bearer (portée de l'instance), déclare les outils
// de l'instance et consigne chaque appel dans le journal d'audit.
package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	vmcp "gitea.vlab.bzh/vLab-BZH/vBlogLib/mcp"
	"github.com/vLab-BZH/laboxpilot/internal/audit"
	"github.com/vLab-BZH/laboxpilot/internal/docker"
	"github.com/vLab-BZH/laboxpilot/internal/instances"
	"github.com/vLab-BZH/laboxpilot/internal/tokens"
)

// protocolVersions : versions du protocole MCP acceptées par vBlogLib/mcp, la plus
// récente d'abord (affichées dans l'interface ; la lib ne les exporte pas).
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
	s.protocol(&session{inst: inst, tok: tok}).ServeHTTP(w, r)
}

// session regroupe ce qu'un appel d'outil doit connaître.
type session struct {
	inst instances.Instance
	tok  tokens.Token
}

// protocol construit le serveur vBlogLib/mcp de l'instance : consignes, outils
// activés (exec avec as_root si l'accès root est ouvert), journal d'audit. Il est
// refait à chaque requête : la configuration de l'instance peut changer entre deux
// appels, et la construction ne coûte que quelques allocations.
func (s *Server) protocol(ses *session) *vmcp.Server {
	p := &vmcp.Server{
		Name: "laboxpilot", Title: "laBoxPilot : " + ses.inst.Name, Version: s.Version,
		Instructions: instructions(ses.inst), MaxBody: s.maxBody(),
		Enabled:   func(_ context.Context, tool string) bool { return ses.inst.ToolEnabled(tool) },
		ErrorText: errorText,
	}
	for _, d := range defs {
		if d.Name == "exec" && ses.inst.Root {
			d = execRootDef()
		}
		h := handlers[d.Name]
		name := d.Name
		p.Add(vmcp.Tool{
			Name: d.Name, Description: d.Description, Schema: d.InputSchema, ReadOnly: d.ReadOnly,
			Handler: func(ctx context.Context, raw json.RawMessage) (any, error) {
				start := time.Now()
				out, rec, err := h(&toolCall{s: s, ctx: ctx, inst: ses.inst}, raw)
				s.record(ses, name, rec, err, time.Since(start))
				return out, err
			},
		})
	}
	return p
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

// errorText traduit les erreurs Docker en message lisible par le modèle ; les
// autres (ok=false) sont journalisées et masquées par vBlogLib/mcp.
func errorText(err error) (string, bool) {
	var de *docker.Error
	switch {
	case errors.Is(err, docker.ErrTooLarge), errors.Is(err, docker.ErrNotRegular):
		return err.Error(), true
	case docker.IsNotFound(err):
		return "introuvable : " + err.Error(), true
	case errors.As(err, &de) && de.Status == http.StatusConflict:
		return "l'instance n'est pas démarrée", true
	}
	return "", false
}
