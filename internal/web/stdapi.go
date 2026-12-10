package web

// Routes standard des outils vBlog (vBlogLib/stdapi) : GET /api/me, compte et
// administration des comptes. laBoxPilot y ajoute ses champs de /api/me, le
// journal d'audit des actions d'administration et la révocation des jetons
// d'un compte supprimé.

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"

	"gitea.vlab.bzh/vLab-BZH/vBlogLib/auth"
	"gitea.vlab.bzh/vLab-BZH/vBlogLib/stdapi"
	"github.com/vLab-BZH/laboxpilot/internal/instances"
)

// registerStdAPI branche les routes standard sur mux. Sans comptes (mode none),
// seule GET /api/me est servie.
func (s *Server) registerStdAPI(mux *http.ServeMux) {
	api := &stdapi.Handler{
		Auth: s.Auth, Accounts: s.Accounts, Mode: s.Mode, OIDCName: s.OIDCName,
		Title: "laBoxPilot", Version: s.Version,
		OnUserRemoved: s.revokeUserTokens,
		Extra:         s.meExtra,
	}
	std := http.NewServeMux()
	api.Register(std)
	mux.Handle("GET /api/me", std)
	if s.Accounts == nil {
		return
	}
	mux.Handle("POST /api/account/password", std)
	mux.Handle("PATCH /api/account", std)
	mux.Handle("GET /api/admin/users", std)
	mux.Handle("POST /api/admin/users", s.audited("ui:user.create", std, func(_ *http.Request, body map[string]any) map[string]any {
		return map[string]any{"user": body["username"], "role": body["role"]}
	}))
	mux.Handle("PATCH /api/admin/users/{id}", s.audited("ui:user.update", std, func(r *http.Request, body map[string]any) map[string]any {
		_, pw := body["password"]
		return map[string]any{"user": r.PathValue("id"), "role": body["role"], "status": body["status"], "password": pw}
	}))
	mux.Handle("DELETE /api/admin/users/{id}", s.audited("ui:user.delete", std, func(r *http.Request, _ map[string]any) map[string]any {
		return map[string]any{"user": r.PathValue("id")}
	}))
}

// meExtra : champs propres à laBoxPilot dans GET /api/me (catalogue, limites, console).
func (s *Server) meExtra(*http.Request) map[string]any {
	m := map[string]any{
		"publicUrl": s.PublicURL, "distros": s.Instances.Distros(),
		"tools": instances.KnownTools, "defaultTools": instances.DefaultTools,
		"console": s.Recordings != nil && s.OpenTTY != nil,
		"limits":  limits{MinMemoryMB: instances.MinMemoryMB, MaxMemoryMB: instances.MaxMemoryMB, MinCPUs: instances.MinCPUs, MaxCPUs: instances.MaxCPUs},
	}
	if s.RecordInput {
		m["recordInput"] = true
	}
	return m
}

// revokeUserTokens : les jetons d'un compte supprimé ne doivent pas lui survivre.
func (s *Server) revokeUserTokens(id string) {
	for _, t := range s.Tokens.List() {
		if t.Owner == id {
			_ = s.Tokens.Revoke(t.ID)
		}
	}
}

// statusRecorder retient le statut et, en cas d'erreur, le message {"error"}.
type statusRecorder struct {
	http.ResponseWriter
	status int
	body   bytes.Buffer
}

func (w *statusRecorder) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusRecorder) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	if w.status >= 400 && w.body.Len() < 4096 {
		w.body.Write(b)
	}
	return w.ResponseWriter.Write(b)
}

type auditError string

func (e auditError) Error() string { return string(e) }

// audited journalise une action d'administration servie par stdapi : seuls les
// appels d'un administrateur avec un corps JSON valide sont consignés (comme
// avant la migration). args extrait du corps ce qui va au journal, jamais un
// mot de passe.
func (s *Server) audited(tool string, next http.Handler, args func(r *http.Request, body map[string]any) map[string]any) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, ok := s.Who(r)
		if !ok || !c.Admin {
			next.ServeHTTP(w, r)
			return
		}
		var body map[string]any
		if r.Body != nil && r.Method != http.MethodDelete {
			raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
			if err != nil || json.Unmarshal(raw, &body) != nil {
				r.Body = io.NopCloser(bytes.NewReader(raw))
				next.ServeHTTP(w, r) // stdapi répond 400 : rien à journaliser
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(raw))
		}
		rec := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		var err error
		if rec.status >= 400 {
			var e struct {
				Error string `json:"error"`
			}
			_ = json.Unmarshal(rec.body.Bytes(), &e)
			if e.Error == "" {
				e.Error = http.StatusText(rec.status)
			}
			err = auditError(e.Error)
		}
		s.Record(c, tool, "", args(r, body), err)
	})
}

// oidcLoginRedirect : en OIDC seul, une navigation sans session est renvoyée vers
// /auth/login par une redirection serveur (302). vBlogLib v0.2.0 répond par une
// page à script en ligne, que la CSP de l'interface (script-src 'self') bloque :
// la page resterait blanche. L'application route sur le chemin (pas de
// fragment), rien n'est perdu.
func (s *Server) oidcLoginRedirect(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if r.Method != http.MethodGet || strings.HasPrefix(p, "/api/") || strings.HasPrefix(p, "/auth/") || s.signedIn(r) {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		http.Redirect(w, r, "/auth/login?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusFound)
	})
}

// signedIn : la session est valide et son compte actif (mêmes règles que auth.Middleware).
func (s *Server) signedIn(r *http.Request) bool {
	ses, ok := s.Auth.Sessions.Get(r)
	if !ok {
		return false
	}
	acc, ok := s.Accounts.Get(ses.ID)
	return ok && acc.Status == auth.StatusActive
}
