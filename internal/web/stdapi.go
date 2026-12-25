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
	mux.Handle("POST /api/admin/users", s.audited("ui:user.create", std, func(_ *http.Request, body userBody) map[string]any {
		return map[string]any{"user": body.Username, "role": value(body.Role)}
	}))
	mux.Handle("PATCH /api/admin/users/{id}", s.audited("ui:user.update", std, func(r *http.Request, body userBody) map[string]any {
		return map[string]any{"user": r.PathValue("id"), "role": body.Role, "status": body.Status, "password": body.Password != nil}
	}))
	mux.Handle("DELETE /api/admin/users/{id}", s.audited("ui:user.delete", std, func(r *http.Request, _ userBody) map[string]any {
		return map[string]any{"user": r.PathValue("id")}
	}))
}

// userBody : champs d'une requête d'administration qui vont au journal. Décodé
// comme dans stdapi (clés insensibles à la casse) : {"Role":"admin"} agit, il
// doit donc aussi être journalisé.
type userBody struct {
	Username string  `json:"username"`
	Role     *string `json:"role"`
	Status   *string `json:"status"`
	Password *string `json:"password"`
}

func value(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// meExtra : champs propres à laBoxPilot dans GET /api/me (catalogue, limites, console).
func (s *Server) meExtra(r *http.Request) map[string]any {
	m := map[string]any{
		"publicUrl": s.PublicURL, "distros": s.Instances.Distros(),
		"tools": instances.KnownTools, "defaultTools": instances.DefaultTools,
		"console": s.Recordings != nil && s.OpenTTY != nil,
	}
	m["limits"] = s.Instances.Limits(r.Context())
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
func (s *Server) audited(tool string, next http.Handler, args func(r *http.Request, body userBody) map[string]any) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, ok := s.Who(r)
		if !ok || !c.Admin {
			next.ServeHTTP(w, r)
			return
		}
		var body userBody
		if r.Body != nil && r.Method != http.MethodDelete {
			raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
			if err != nil {
				// Ne pas transmettre un corps tronqué : il pourrait rester un JSON
				// valide (remplissage d'espaces) et agir sans être journalisé.
				writeErr(w, http.StatusBadRequest, "requête JSON invalide")
				return
			}
			if json.Unmarshal(raw, &body) != nil {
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
