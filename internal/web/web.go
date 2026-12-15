// Package web sert l'interface d'administration et son API REST/JSON.
//
//	GET    /api/me                          session, modes d'authentification, catalogue (sans session)
//	GET    /api/instances                   instances visibles, avec leur état
//	POST   /api/instances                   création {name, distro, description, memoryMB, cpus, pids, tools}
//	POST   /api/instances/{nom}/start|stop  cycle de vie
//	DELETE /api/instances/{nom}[?purge=1]   suppression (purge : volume /work aussi)
//	GET    /api/tokens                      jetons (les siens ; tous pour un administrateur)
//	POST   /api/tokens                      {name, instances[], ttlHours} : le secret n'est renvoyé qu'ici
//	DELETE /api/tokens/{id}                 révocation
//	GET    /api/audit?n=100                 journal d'audit (filtré selon les droits)
//	GET    /api/audit/stream?n=500          suivi en direct (SSE) : instantané puis nouveaux événements
//	POST   /api/account/password            changement du mot de passe (compte local)
//	GET|POST /api/admin/users, PATCH|DELETE /api/admin/users/{id}   comptes (administrateur)
//
// Droits : un administrateur voit et gère tout ; un utilisateur gère les instances
// qu'il a créées (champ Owner) et les jetons qu'il a émis. Une instance créée par
// la CLI n'a pas de propriétaire : elle n'est visible que des administrateurs.
package web

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vLab-BZH/laboxpilot/internal/audit"
	"github.com/vLab-BZH/laboxpilot/internal/auth"
	"github.com/vLab-BZH/laboxpilot/internal/docker"
	"github.com/vLab-BZH/laboxpilot/internal/instances"
	"github.com/vLab-BZH/laboxpilot/internal/recordings"
	"github.com/vLab-BZH/laboxpilot/internal/tokens"
)

//go:embed static
var staticFS embed.FS

// NoAuthUser est l'identité implicite en mode « none » (le reverse proxy authentifie).
const NoAuthUser = "local"

// Server regroupe ce dont l'API a besoin.
type Server struct {
	Instances *instances.Manager
	Tokens    *tokens.Store
	Audit     *audit.Log
	AuditFile string

	Auth     *auth.Auth     // nil en mode none
	Accounts *auth.Accounts // nil en mode none
	Mode     string         // none, local, oidc ou both
	OIDCName string

	Version   string
	Commit    string    // révision du dépôt (-X main.commit), facultative
	BuildDate string    // date de construction (-X main.buildDate), facultative
	Started   time.Time // démarrage du serveur (fenêtre « À propos »)
	PublicURL string
	// Registration : closed, approval ou open (comptes locaux).
	Registration string

	// Console : terminal web enregistré. Les trois champs vont ensemble.
	Recordings  *recordings.Store
	OpenTTY     OpenTTYFunc
	RecordInput bool // enregistrer aussi la saisie (capte les mots de passe tapés)
	// Fermeture automatique des consoles : sans onglet attaché depuis ConsoleDetached,
	// sans saisie depuis ConsoleIdle. 0 : jamais.
	ConsoleDetached time.Duration
	ConsoleIdle     time.Duration

	// Metrics : usage des conteneurs et ressources de l'hôte (jauges) ; nil : pas de mesure.
	Metrics Metrics

	liveMu sync.Mutex
	live   map[string]*liveSession

	hostMu   sync.Mutex
	host     *docker.HostInfo
	hostErr  error
	hostSeen time.Time
}

// Metrics est ce que les jauges attendent de Docker (docker.Client le satisfait).
type Metrics interface {
	Stats(ctx context.Context, container string) (docker.Stats, error)
	Info(ctx context.Context) (docker.HostInfo, error)
}

// Handler renvoie le gestionnaire de l'interface : API, authentification et fichiers statiques.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/me", s.me)
	mux.HandleFunc("GET /api/about", s.about)
	mux.HandleFunc("GET /api/instances", s.listInstances)
	mux.HandleFunc("GET /api/instances/stats", s.instanceStats)
	mux.HandleFunc("GET /api/volumes", s.listVolumes)
	mux.HandleFunc("POST /api/instances", s.createInstance)
	mux.HandleFunc("POST /api/instances/{name}/start", s.startInstance)
	mux.HandleFunc("POST /api/instances/{name}/stop", s.stopInstance)
	mux.HandleFunc("DELETE /api/instances/{name}", s.deleteInstance)
	mux.HandleFunc("POST /api/instances/{name}/root", s.setRoot)
	mux.HandleFunc("POST /api/instances/{name}/forward", s.setForward)
	mux.HandleFunc("POST /api/instances/{name}/services", s.setServices)
	mux.HandleFunc("GET /api/instances/{name}/services/plan", s.servicesPlan)
	mux.HandleFunc("GET /api/instances/{name}/dockerfile", s.instanceDockerfile)
	mux.HandleFunc("PUT /api/instances/{name}/ports", s.setPorts)
	mux.HandleFunc("PUT /api/instances/{name}/resources", s.setResources)
	mux.HandleFunc("PUT /api/admin/limits", s.setLimits)
	mux.HandleFunc("PUT /api/instances/{name}/networks", s.setNetworks)
	mux.HandleFunc("PUT /api/instances/{name}/description", s.setDescription)
	mux.HandleFunc("PUT /api/instances/{name}/mounts", s.setMounts)
	mux.HandleFunc("GET /api/networks", s.listNetworks)
	mux.HandleFunc("PUT /api/networks/{name}/internet", s.setInternet)
	mux.HandleFunc("POST /api/networks", s.createNetwork)
	mux.HandleFunc("DELETE /api/networks/{name}", s.deleteNetwork)
	mux.HandleFunc("GET /api/instances/{name}/snapshots", s.listInstanceSnapshots)
	mux.HandleFunc("POST /api/instances/{name}/snapshots", s.createSnapshot)
	mux.HandleFunc("POST /api/instances/{name}/restore", s.restoreSnapshot)
	mux.HandleFunc("GET /api/instances/{name}/restore-plan", s.restorePlan)
	mux.HandleFunc("GET /api/snapshots", s.listSnapshots)
	mux.HandleFunc("DELETE /api/snapshots", s.deleteSnapshot)
	mux.HandleFunc("GET /api/admin/orphans", s.listOrphans)
	mux.HandleFunc("POST /api/admin/orphans/purge", s.purgeOrphans)
	mux.HandleFunc("GET /api/admin/traces", s.tracesStats)
	mux.HandleFunc("POST /api/admin/traces/purge", s.purgeTraces)
	mux.HandleFunc("GET /api/admin/systemctl", s.systemctlStatus)
	mux.HandleFunc("POST /api/admin/systemctl/check", s.checkSystemctl)
	mux.HandleFunc("GET /api/host-addresses", s.listHostAddrs)
	mux.HandleFunc("PUT /api/admin/host-addresses", s.setHostAddrs)
	mux.HandleFunc("POST /api/admin/host-addresses/detect", s.detectHostAddrs)
	mux.HandleFunc("GET /api/tokens", s.listTokens)
	mux.HandleFunc("POST /api/tokens", s.createToken)
	mux.HandleFunc("DELETE /api/tokens/{id}", s.revokeToken)
	mux.HandleFunc("GET /api/audit", s.readAudit)
	mux.HandleFunc("GET /api/audit/stream", s.streamAudit)
	if s.Accounts != nil {
		mux.HandleFunc("POST /api/account/password", s.changePassword)
		mux.HandleFunc("GET /api/admin/users", s.adminUsers)
		mux.HandleFunc("POST /api/admin/users", s.adminCreateUser)
		mux.HandleFunc("PATCH /api/admin/users/{id}", s.adminPatchUser)
		mux.HandleFunc("DELETE /api/admin/users/{id}", s.adminDeleteUser)
	}
	if s.Auth != nil {
		s.Auth.Register(mux)
	}
	if s.Recordings != nil && s.OpenTTY != nil {
		s.registerConsole(mux)
	}
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, http.StatusNotFound, "route inconnue")
	})
	mux.Handle("/", s.static())

	var h http.Handler = mux
	if s.Auth != nil {
		h = s.Auth.Middleware(h, func(p string) bool { return p == "/api/me" })
	}
	return secure(sameOrigin(h))
}

// static sert l'application (une page, JS et CSS embarqués, sans compilation).
func (s *Server) static() http.Handler {
	sub, _ := fs.Sub(staticFS, "static")
	files := http.FileServerFS(sub)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		if r.URL.Path == "/" || r.URL.Path == "" {
			files.ServeHTTP(w, r)
			return
		}
		name := strings.TrimPrefix(r.URL.Path, "/")
		if f, err := sub.Open(name); err == nil {
			_ = f.Close()
			files.ServeHTTP(w, r)
			return
		}
		r.URL.Path = "/" // route de l'application : on rend la page, le JS lit l'URL
		files.ServeHTTP(w, r)
	})
}

// secure ajoute les en-têtes de sécurité : aucun script en ligne ni externe. Les styles
// en ligne sont tolérés (style-src) parce que xterm.js injecte lui-même des balises
// <style> pour la taille des caractères et le thème, ce que la CSP ne permet pas
// d'autoriser autrement (leur contenu change avec la police et le thème). Un style
// injecté ne peut pas exécuter de code : le risque résiduel est l'apparence.
func secure(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; "+
			"script-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		next.ServeHTTP(w, r)
	})
}

// sameOrigin refuse les requêtes qui modifient l'état et viennent d'un autre site
// (défense en profondeur en plus de SameSite=Lax) : le navigateur signale l'origine
// par Sec-Fetch-Site et Origin ; sans ces en-têtes (curl, tests), il n'y a pas de
// cookie ambiant à protéger.
func sameOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
		default:
			if sf := r.Header.Get("Sec-Fetch-Site"); sf != "" && sf != "same-origin" && sf != "none" {
				writeErr(w, http.StatusForbidden, "requête inter-sites refusée")
				return
			}
			if o := r.Header.Get("Origin"); o != "" && !strings.HasSuffix(o, "://"+r.Host) {
				writeErr(w, http.StatusForbidden, "origine refusée")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err == nil {
		err = json.Unmarshal(b, v)
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, "requête JSON invalide")
		return false
	}
	return true
}

// --- Identité et droits -----------------------------------------------------------------

// Caller est l'utilisateur d'une requête.
type Caller struct {
	ID    string
	Name  string
	Admin bool
	// ReadOnly : jamais vrai pour l'instant (réservé au rôle « lecteur » de la spec).
	ReadOnly bool
}

// Who renvoie l'utilisateur de la requête ; false si personne n'est connecté.
func (s *Server) Who(r *http.Request) (Caller, bool) {
	if s.Mode == "none" {
		return Caller{ID: NoAuthUser, Name: "Utilisateur", Admin: true}, true
	}
	u := auth.UserFrom(r.Context())
	if u == nil {
		return Caller{}, false
	}
	return Caller{ID: u.ID, Name: u.Name, Admin: u.Role == auth.RoleAdmin}, true
}

// need exige une session ; elle répond 401 sinon.
func (s *Server) need(w http.ResponseWriter, r *http.Request) (Caller, bool) {
	c, ok := s.Who(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "connexion nécessaire")
	}
	return c, ok
}

func (s *Server) needAdmin(w http.ResponseWriter, r *http.Request) (Caller, bool) {
	c, ok := s.need(w, r)
	if ok && !c.Admin {
		writeErr(w, http.StatusForbidden, "réservé aux administrateurs")
		return c, false
	}
	return c, ok
}

// CanSee : un administrateur voit tout, un utilisateur ses instances.
func (c Caller) CanSee(i instances.Instance) bool {
	return c.Admin || (i.Owner != "" && i.Owner == c.ID)
}

// Instance renvoie l'instance du chemin si l'appelant y a droit (404 sinon, pour
// ne pas révéler l'existence des instances des autres).
func (s *Server) Instance(w http.ResponseWriter, r *http.Request) (instances.Instance, Caller, bool) {
	c, ok := s.need(w, r)
	if !ok {
		return instances.Instance{}, c, false
	}
	inst, found := s.Instances.Get(r.PathValue("name"))
	if !found || !c.CanSee(inst) {
		writeErr(w, http.StatusNotFound, instances.ErrNotFound.Error())
		return instances.Instance{}, c, false
	}
	return inst, c, true
}

// Record journalise une action de l'interface.
func (s *Server) Record(c Caller, tool, instance string, args map[string]any, err error) {
	ev := audit.Event{Time: time.Now().UTC(), User: c.ID, Instance: instance, Tool: tool, Args: args, OK: err == nil}
	if err != nil {
		ev.Error = err.Error()
	}
	if aerr := s.Audit.Append(ev); aerr != nil {
		slog.Error("audit", "err", aerr)
	}
}

// --- Session et catalogue -----------------------------------------------------------------

type meResponse struct {
	Version      string                   `json:"version"`
	Mode         string                   `json:"mode"`
	Local        bool                     `json:"local"`
	OIDC         bool                     `json:"oidc"`
	OIDCName     string                   `json:"oidcName,omitempty"`
	Registration string                   `json:"registration"`
	Setup        bool                     `json:"setup,omitempty"`
	PublicURL    string                   `json:"publicUrl"`
	Distros      []string                 `json:"distros"`
	Tools        []string                 `json:"tools"`
	DefaultTools []string                 `json:"defaultTools"`
	Console      bool                     `json:"console"`
	Limits       instances.ResourceLimits `json:"limits"`
	RecordInput  bool                     `json:"recordInput,omitempty"`

	User        *meUser `json:"user,omitempty"`
	Admin       bool    `json:"admin"`
	Logout      string  `json:"logout,omitempty"`
	CanChangePW bool    `json:"canChangePassword,omitempty"`
	Pending     int     `json:"pending,omitempty"`
}

type meUser struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Email    string `json:"email,omitempty"`
	Role     string `json:"role"`
	Provider string `json:"provider,omitempty"`
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	m := meResponse{
		Version: s.Version, Mode: s.Mode, Local: s.Mode == "local" || s.Mode == "both",
		OIDC: s.Mode == "oidc" || s.Mode == "both", OIDCName: s.OIDCName, Registration: s.Registration,
		PublicURL: s.PublicURL, Distros: s.Instances.Distros(),
		Tools: instances.KnownTools, DefaultTools: instances.DefaultTools,
		Console: s.Recordings != nil && s.OpenTTY != nil, RecordInput: s.RecordInput,
		Limits: s.Instances.Limits(r.Context()),
	}
	if m.Local && s.Accounts != nil {
		m.Setup = s.Accounts.NeedsSetup()
	}
	if s.Mode == "none" {
		m.User = &meUser{ID: NoAuthUser, Name: "Utilisateur", Role: auth.RoleAdmin}
		m.Admin = true
	} else if u := auth.UserFrom(r.Context()); u != nil {
		m.User = &meUser{ID: u.ID, Name: u.Name, Email: u.Email, Role: u.Role, Provider: u.Provider}
		m.Admin = u.Role == auth.RoleAdmin
		m.Logout = "/auth/logout"
		m.CanChangePW = u.Provider == auth.ProviderLocal
		if m.Admin && s.Accounts != nil {
			m.Pending = s.Accounts.PendingCount()
		}
	}
	writeJSON(w, http.StatusOK, m)
}

// --- Instances ---------------------------------------------------------------------------------

type instanceView struct {
	instances.Instance
	Status string   `json:"status"`
	Tools  []string `json:"tools"` // outils effectivement activés
	MCP    string   `json:"mcp"`   // chemin du point d'entrée MCP
	// Compose : docker-compose équivalent (affichage seulement).
	Compose string `json:"compose"`
	// Déclarés par l'image du conteneur (labels) : paquets installés de base
	// et systemctl de remplacement ; vides pour une image qui ne les pose pas.
	Packages  []string `json:"packages,omitempty"`
	Systemctl string   `json:"systemctl,omitempty"`
	Boot      bool     `json:"boot,omitempty"` // services activés relancés au démarrage du conteneur
	// Services : option « services au démarrage » (lbp-boot), voulue par la configuration.
	Services bool `json:"services"`
	// Internet : accès Internet autorisé, par réseau de l'instance (propre et
	// supplémentaires) ; absent si Docker n'a pas répondu.
	Internet map[string]bool `json:"internet,omitempty"`
}

func (s *Server) view(ctx context.Context, i instances.Instance) instanceView {
	nets, err := s.Instances.ManagedNetworks(ctx)
	if err != nil {
		slog.Warn("réseaux gérés", "err", err)
	}
	return s.viewNets(ctx, i, nets)
}

// viewNets : view avec la liste des réseaux gérés déjà lue (nil : inconnue).
func (s *Server) viewNets(ctx context.Context, i instances.Instance, nets []instances.ManagedNetwork) instanceView {
	st, err := s.Instances.State(ctx, i.Name)
	if err != nil {
		st.Status = "inconnu"
	}
	var internet map[string]bool
	for _, n := range nets {
		if n.Name == instances.NetworkName(i.Name) || slices.Contains(i.Networks, n.Name) {
			if internet == nil {
				internet = map[string]bool{}
			}
			internet[n.Name] = n.Internet
		}
	}
	return instanceView{Instance: i, Status: st.Status, Tools: i.EnabledTools(), MCP: "/mcp/" + i.Name, Compose: i.ComposeNet(internet),
		Packages: st.Packages, Systemctl: st.Systemctl, Boot: st.Boot, Services: i.Services(), Internet: internet}
}

func (s *Server) listInstances(w http.ResponseWriter, r *http.Request) {
	c, ok := s.need(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	nets, err := s.Instances.ManagedNetworks(ctx)
	if err != nil {
		slog.Warn("réseaux gérés", "err", err)
	}
	out := []instanceView{}
	for _, i := range s.Instances.List() {
		if c.CanSee(i) {
			out = append(out, s.viewNets(ctx, i, nets))
		}
	}
	writeJSON(w, http.StatusOK, out)
}

type volumesResponse struct {
	Free     []string `json:"free"`               // volumes de travail existants non montés
	WorkRoot string   `json:"workRoot,omitempty"` // racine des dossiers de l'hôte montables (WORK_ROOT)
	// Volumes supplémentaires : volumes Docker existants (hors volumes de
	// travail) et racines des dossiers de l'hôte montables (BIND_ROOTS).
	Volumes   []string `json:"volumes"`
	BindRoots []string `json:"bindRoots,omitempty"`
}

// listVolumes donne aux administrateurs les choix possibles pour /work à la
// création et pour les volumes supplémentaires.
func (s *Server) listVolumes(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.needAdmin(w, r); !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	free, err := s.Instances.FreeVolumes(ctx)
	if err != nil {
		slog.Warn("liste des volumes", "err", err)
		free = []string{}
	}
	vols, err := s.Instances.Volumes(ctx)
	if err != nil {
		slog.Warn("liste des volumes", "err", err)
		vols = []string{}
	}
	writeJSON(w, http.StatusOK, volumesResponse{Free: free, WorkRoot: s.Instances.WorkRoot(), Volumes: vols, BindRoots: s.Instances.BindRoots()})
}

type usageView struct {
	MemMB float64 `json:"memMB"` // mémoire utilisée (hors cache inactif)
	CPUs  float64 `json:"cpus"`  // processeurs consommés
}

type hostView struct {
	CPUs  int     `json:"cpus"`
	MemMB float64 `json:"memMB"`
}

type statsResponse struct {
	Host      *hostView            `json:"host,omitempty"` // absent si /info est refusé (INFO=0 sur le proxy)
	Instances map[string]usageView `json:"instances"`      // instances démarrées visibles
}

// hostInfo garde les ressources de l'hôte 10 minutes (1 minute après un échec).
func (s *Server) hostInfo(ctx context.Context) *docker.HostInfo {
	s.hostMu.Lock()
	defer s.hostMu.Unlock()
	ttl := 10 * time.Minute
	if s.hostErr != nil {
		ttl = time.Minute
	}
	if s.hostSeen.IsZero() || time.Since(s.hostSeen) > ttl {
		hi, err := s.Metrics.Info(ctx)
		s.hostSeen, s.hostErr, s.host = time.Now(), err, nil
		if err == nil {
			s.host = &hi
		} else {
			slog.Warn("docker info (jauges : part de l'hôte indisponible)", "err", err)
		}
	}
	return s.host
}

// instanceStats donne l'usage mémoire et CPU des instances démarrées visibles,
// mesuré en parallèle (Docker prend environ une seconde par conteneur).
func (s *Server) instanceStats(w http.ResponseWriter, r *http.Request) {
	c, ok := s.need(w, r)
	if !ok {
		return
	}
	out := statsResponse{Instances: map[string]usageView{}}
	if s.Metrics == nil {
		writeJSON(w, http.StatusOK, out)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if hi := s.hostInfo(ctx); hi != nil {
		out.Host = &hostView{CPUs: hi.CPUs, MemMB: float64(hi.MemBytes) / (1 << 20)}
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, i := range s.Instances.List() {
		if !c.CanSee(i) {
			continue
		}
		wg.Add(1)
		go func(name string) {
			defer wg.Done()
			st, err := s.Metrics.Stats(ctx, instances.ContainerName(name))
			if err != nil || st.MemLimit == 0 && st.MemBytes == 0 { // arrêtée ou absente
				return
			}
			mu.Lock()
			out.Instances[name] = usageView{MemMB: float64(st.MemBytes) / (1 << 20), CPUs: st.CPUs}
			mu.Unlock()
		}(i.Name)
	}
	wg.Wait()
	writeJSON(w, http.StatusOK, out)
}

func instanceErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, instances.ErrNotFound):
		writeErr(w, http.StatusNotFound, err.Error())
	case errors.Is(err, instances.ErrExists):
		writeErr(w, http.StatusConflict, err.Error())
	case errors.Is(err, instances.ErrInvalid):
		writeErr(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, instances.ErrImageMissing):
		slog.Error("instance", "err", err)
		writeErr(w, http.StatusServiceUnavailable, err.Error())
	default:
		slog.Error("instance", "err", err)
		writeErr(w, http.StatusBadGateway, "Docker a refusé l'opération : "+err.Error())
	}
}

func (s *Server) createInstance(w http.ResponseWriter, r *http.Request) {
	c, ok := s.need(w, r)
	if !ok {
		return
	}
	var req struct {
		Name        string   `json:"name"`
		Distro      string   `json:"distro"`
		Description string   `json:"description"`
		MemoryMB    int      `json:"memoryMB"`
		CPUs        float64  `json:"cpus"`
		Pids        int64    `json:"pids"`
		Tools       []string `json:"tools"`
		Root        bool     `json:"root"`
		// Work : volume de travail ; absent : nouveau volume nommé.
		Work *instances.WorkMount `json:"work"`
		// Snapshot : image de snapshot dont part l'instance (clonage) ; remplace distro.
		Snapshot string `json:"snapshot"`
		// Configuration reprise d'un snapshot (time navigator).
		Forward  bool              `json:"forward"`
		Ports    []instances.Port  `json:"ports"`
		Mounts   []instances.Mount `json:"mounts"`
		Networks []string          `json:"networks"`
		Internet bool              `json:"internet"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.Snapshot != "" && !s.snapshotAllowed(w, r, c, req.Snapshot) {
		return
	}
	if req.Root && !c.Admin {
		writeErr(w, http.StatusForbidden, "l'accès root est réservé aux administrateurs")
		return
	}
	if !c.Admin && (req.Forward || len(req.Ports) > 0 || req.Internet) {
		writeErr(w, http.StatusForbidden, "routage IP, ports publiés et accès Internet sont réservés aux administrateurs")
		return
	}
	if len(req.Networks) > 0 {
		nets, err := s.Instances.ManagedNetworks(r.Context())
		if err != nil {
			instanceErr(w, err)
			return
		}
		for _, n := range req.Networks {
			k := slices.IndexFunc(nets, func(x instances.ManagedNetwork) bool { return x.Name == n })
			if k < 0 || !s.canUseNetwork(c, nets[k]) {
				writeErr(w, http.StatusForbidden, "réseau "+n+" : pas un réseau partagé utilisable")
				return
			}
		}
	}
	if req.Work != nil && strings.TrimSpace(req.Work.Source) != "" && req.Work.Source != instances.VolumeName(req.Name) && !c.Admin {
		writeErr(w, http.StatusForbidden, "le choix du volume de travail est réservé aux administrateurs")
		return
	}
	owner := c.ID
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	inst, err := s.Instances.Create(ctx, req.Name, req.Distro, instances.Options{
		Description: strings.TrimSpace(req.Description), Owner: owner,
		MemoryMB: req.MemoryMB, CPUs: req.CPUs, Pids: req.Pids, Tools: req.Tools, Root: req.Root, Work: req.Work,
		Snapshot: req.Snapshot,
		Forward:  req.Forward, Ports: req.Ports, Mounts: req.Mounts, Networks: req.Networks, Internet: req.Internet, Admin: c.Admin,
	})
	args := map[string]any{"distro": req.Distro, "memoryMB": req.MemoryMB, "cpus": req.CPUs}
	if req.Snapshot != "" {
		args["snapshot"] = req.Snapshot
		delete(args, "distro")
	}
	if req.Root {
		args["root"] = true
	}
	if req.Forward {
		args["forward"] = true
	}
	if req.Internet {
		args["internet"] = true
	}
	if len(req.Ports) > 0 {
		args["ports"] = req.Ports
	}
	if len(req.Mounts) > 0 {
		args["mounts"] = req.Mounts
	}
	if len(req.Networks) > 0 {
		args["networks"] = req.Networks
	}
	if err == nil {
		wm := inst.WorkMount()
		args["work"] = wm.Type + ":" + wm.Source
	} else if req.Work != nil {
		args["work"] = req.Work.Type + ":" + req.Work.Source
	}
	s.Record(c, "ui:instance.create", req.Name, args, err)
	if err != nil {
		instanceErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, s.view(ctx, inst))
}

func (s *Server) startInstance(w http.ResponseWriter, r *http.Request) { s.lifecycle(w, r, "start") }
func (s *Server) stopInstance(w http.ResponseWriter, r *http.Request)  { s.lifecycle(w, r, "stop") }

func (s *Server) lifecycle(w http.ResponseWriter, r *http.Request, action string) {
	inst, c, ok := s.Instance(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	var err error
	if action == "start" {
		err = s.Instances.Start(ctx, inst.Name)
	} else {
		err = s.Instances.Stop(ctx, inst.Name)
	}
	s.Record(c, "ui:instance."+action, inst.Name, nil, err)
	if err != nil {
		instanceErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.view(ctx, inst))
}

// setRoot active ou désactive l'accès root d'une instance (administrateurs).
// L'activation peut recréer le conteneur : /work est conservé, pas le reste.
func (s *Server) setRoot(w http.ResponseWriter, r *http.Request) {
	inst, c, ok := s.Instance(w, r)
	if !ok {
		return
	}
	if !c.Admin {
		writeErr(w, http.StatusForbidden, "l'accès root est réservé aux administrateurs")
		return
	}
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if !decode(w, r, &req) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), snapshotTimeout) // snapshot automatique + recréation
	defer cancel()
	updated, recreated, err := s.Instances.SetRoot(ctx, inst.Name, req.Enabled)
	s.Record(c, "ui:instance.root", inst.Name, map[string]any{"enabled": req.Enabled, "recreated": recreated}, err)
	if err != nil {
		instanceErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.view(ctx, updated))
}

// systemctlStatus : état de systemctl3.py côté serveur (cache, empreinte), administrateurs.
func (s *Server) systemctlStatus(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.needAdmin(w, r); !ok {
		return
	}
	writeJSON(w, http.StatusOK, s.Instances.SystemctlStatus())
}

// checkSystemctl revérifie le cache (le récupère à nouveau si besoin) et lit la
// dernière version publiée en amont.
func (s *Server) checkSystemctl(w http.ResponseWriter, r *http.Request) {
	c, ok := s.needAdmin(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	st := s.Instances.CheckSystemctl(ctx)
	var err error
	if !st.Valid {
		err = errors.New(st.Error)
	}
	s.Record(c, "ui:systemctl.check", "", map[string]any{"valid": st.Valid, "latest": st.Latest}, err)
	writeJSON(w, http.StatusOK, st)
}

// installTimeout borne l'installation du systemctl de remplacement (apt, dnf…).
const installTimeout = 10 * time.Minute

// servicesPlan renvoie ce que l'activation de systemctl fera dans le conteneur
// (distribution détectée, commandes, fichiers, équivalent Dockerfile).
// Administrateurs ; le conteneur doit tourner (détection en agent, sans rien modifier).
func (s *Server) servicesPlan(w http.ResponseWriter, r *http.Request) {
	inst, c, ok := s.Instance(w, r)
	if !ok {
		return
	}
	if !c.Admin {
		writeErr(w, http.StatusForbidden, "systemctl est réservé aux administrateurs")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	p, err := s.Instances.ServicesPlan(ctx, inst.Name)
	if err != nil {
		instanceErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

// instanceDockerfile renvoie le Dockerfile équivalent de l'instance
// (propriétaire ou administrateur, comme le Compose) : le conteneur démarré
// est inspecté en agent, sans rien modifier.
func (s *Server) instanceDockerfile(w http.ResponseWriter, r *http.Request) {
	inst, _, ok := s.Instance(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	d, err := s.Instances.Dockerfile(ctx, inst.Name)
	if err != nil {
		instanceErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

// setServices active ou coupe le démarrage des services d'une instance
// (administrateurs : l'activation donne les capacités root au conteneur). Le
// conteneur est recréé : /work est conservé, le reste repart d'un snapshot
// automatique.
func (s *Server) setServices(w http.ResponseWriter, r *http.Request) {
	inst, c, ok := s.Instance(w, r)
	if !ok {
		return
	}
	if !c.Admin {
		writeErr(w, http.StatusForbidden, "systemctl est réservé aux administrateurs")
		return
	}
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if !decode(w, r, &req) {
		return
	}
	// Snapshots automatiques + recréations, et installation éventuelle (paquets) du systemctl de remplacement.
	ctx, cancel := context.WithTimeout(r.Context(), 2*snapshotTimeout+installTimeout)
	defer cancel()
	updated, recreated, err := s.Instances.SetServices(ctx, inst.Name, req.Enabled)
	s.Record(c, "ui:instance.services", inst.Name, map[string]any{"enabled": req.Enabled, "recreated": recreated}, err)
	if err != nil {
		instanceErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.view(ctx, updated))
}

// setForward autorise ou interdit le routage IP d'une instance
// (administrateurs). Le conteneur est recréé : /work est conservé, le reste
// repart d'un snapshot automatique.
func (s *Server) setForward(w http.ResponseWriter, r *http.Request) {
	inst, c, ok := s.Instance(w, r)
	if !ok {
		return
	}
	if !c.Admin {
		writeErr(w, http.StatusForbidden, "le routage IP est réservé aux administrateurs")
		return
	}
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if !decode(w, r, &req) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), snapshotTimeout) // snapshot automatique + recréation
	defer cancel()
	updated, recreated, err := s.Instances.SetForward(ctx, inst.Name, req.Enabled)
	s.Record(c, "ui:instance.forward", inst.Name, map[string]any{"enabled": req.Enabled, "recreated": recreated}, err)
	if err != nil {
		instanceErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.view(ctx, updated))
}

// setPorts remplace les ports publiés sur l'hôte (administrateurs). Le
// conteneur est recréé : /work est conservé, pas le reste.
func (s *Server) setPorts(w http.ResponseWriter, r *http.Request) {
	inst, c, ok := s.Instance(w, r)
	if !ok {
		return
	}
	if !c.Admin {
		writeErr(w, http.StatusForbidden, "la publication de ports est réservée aux administrateurs")
		return
	}
	var req struct {
		Ports []instances.Port `json:"ports"`
	}
	if !decode(w, r, &req) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), snapshotTimeout) // snapshot automatique + recréation
	defer cancel()
	updated, recreated, err := s.Instances.SetPorts(ctx, inst.Name, req.Ports)
	list := make([]string, 0, len(updated.Ports))
	for _, p := range updated.Ports {
		list = append(list, p.String())
	}
	args := map[string]any{"recreated": recreated, "ports": list}
	if err != nil {
		args["requested"] = req.Ports
	}
	s.Record(c, "ui:instance.ports", inst.Name, args, err)
	if err != nil {
		instanceErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.view(ctx, updated))
}

// setMounts remplace les volumes supplémentaires d'une instance (recréation du
// conteneur, snapshot automatique avant). Administrateur : tout volume Docker
// et dossiers de l'hôte sous BIND_ROOTS ; utilisateur : volumes Docker
// laboxpilot-<instance>-... seulement (règles dans instances.SetMounts).
func (s *Server) setMounts(w http.ResponseWriter, r *http.Request) {
	inst, c, ok := s.Instance(w, r)
	if !ok {
		return
	}
	var req struct {
		Mounts []instances.Mount `json:"mounts"`
	}
	if !decode(w, r, &req) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), snapshotTimeout) // snapshot automatique + recréation
	defer cancel()
	updated, recreated, err := s.Instances.SetMounts(ctx, inst.Name, req.Mounts, c.Admin)
	list := make([]string, 0, len(updated.Mounts))
	for _, m := range updated.Mounts {
		list = append(list, m.String())
	}
	args := map[string]any{"recreated": recreated, "mounts": list}
	if err != nil {
		args["requested"] = req.Mounts
	}
	s.Record(c, "ui:instance.mounts", inst.Name, args, err)
	if err != nil {
		instanceErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.view(ctx, updated))
}

// networkView est un réseau géré visible de l'appelant.
type networkView struct {
	instances.ManagedNetwork
	Attached []string `json:"attached"` // instances visibles qui y sont reliées en réseau supplémentaire
	// Usable : l'appelant peut y brancher ses instances (réseau partagé à lui,
	// ou tout réseau partagé pour un administrateur).
	Usable bool `json:"usable"`
}

// canUseNetwork : brancher une instance sur un réseau supplémentaire n'est
// possible que sur un réseau partagé (le réseau propre d'une instance lui est
// réservé) ; un administrateur les utilise tous, un utilisateur les siens.
func (s *Server) canUseNetwork(c Caller, n instances.ManagedNetwork) bool {
	if !n.Shared {
		return false
	}
	return c.Admin || (n.Owner != "" && n.Owner == c.ID)
}

// canSeeNetwork : un administrateur voit tout réseau géré ; un utilisateur,
// ses réseaux partagés et les réseaux propres de ses instances.
func (s *Server) canSeeNetwork(c Caller, n instances.ManagedNetwork) bool {
	if c.Admin || s.canUseNetwork(c, n) {
		return true
	}
	if n.Instance == "" {
		return false
	}
	o, ok := s.Instances.Get(n.Instance)
	return ok && c.CanSee(o)
}

// listNetworks renvoie les réseaux gérés par laBoxPilot que l'appelant voit.
func (s *Server) listNetworks(w http.ResponseWriter, r *http.Request) {
	c, ok := s.need(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	nets, err := s.Instances.ManagedNetworks(ctx)
	if err != nil {
		instanceErr(w, err)
		return
	}
	list := s.Instances.List()
	out := []networkView{}
	for _, n := range nets {
		if !s.canSeeNetwork(c, n) {
			continue
		}
		v := networkView{ManagedNetwork: n, Attached: []string{}, Usable: s.canUseNetwork(c, n)}
		for _, i := range list {
			if c.CanSee(i) && slices.Contains(i.Networks, n.Name) {
				v.Attached = append(v.Attached, i.Name)
			}
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, out)
}

// setDescription modifie la description d'une instance (propriétaire ou
// administrateur, comme le reste de la configuration). Sans recréation.
func (s *Server) setDescription(w http.ResponseWriter, r *http.Request) {
	inst, c, ok := s.Instance(w, r)
	if !ok {
		return
	}
	var req struct {
		Description string `json:"description"`
	}
	if !decode(w, r, &req) {
		return
	}
	updated, err := s.Instances.SetDescription(inst.Name, req.Description)
	s.Record(c, "ui:instance.description", inst.Name, map[string]any{"description": updated.Description}, err)
	if err != nil {
		instanceErr(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	writeJSON(w, http.StatusOK, s.view(ctx, updated))
}

// setNetworks remplace les réseaux supplémentaires d'une instance (à chaud, sans
// recréation). Un réseau ajouté doit être utilisable par l'appelant.
func (s *Server) setNetworks(w http.ResponseWriter, r *http.Request) {
	inst, c, ok := s.Instance(w, r)
	if !ok {
		return
	}
	var req struct {
		Networks []string `json:"networks"`
	}
	if !decode(w, r, &req) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	nets, err := s.Instances.ManagedNetworks(ctx)
	if err != nil {
		instanceErr(w, err)
		return
	}
	for _, n := range req.Networks {
		if slices.Contains(inst.Networks, n) {
			continue // déjà relié : le garder ou le retirer est toujours permis
		}
		k := slices.IndexFunc(nets, func(m instances.ManagedNetwork) bool { return m.Name == n })
		if k >= 0 && nets[k].Instance != "" && s.canSeeNetwork(c, nets[k]) {
			writeErr(w, http.StatusForbidden, fmt.Sprintf("réseau %q : réseau propre de l'instance %s, réservé à elle ; brancher les instances sur un réseau partagé (vue Topologie)", n, nets[k].Instance))
			return
		}
		if k < 0 || !s.canUseNetwork(c, nets[k]) {
			writeErr(w, http.StatusForbidden, fmt.Sprintf("réseau %q non autorisé", n))
			return
		}
	}
	updated, err := s.Instances.SetNetworks(ctx, inst.Name, req.Networks)
	args := map[string]any{"networks": updated.Networks}
	if err != nil {
		args["requested"] = req.Networks
	}
	s.Record(c, "ui:instance.networks", inst.Name, args, err)
	if err != nil {
		instanceErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.view(ctx, updated))
}

// createNetwork crée un réseau partagé, toujours interne (échanges entre
// instances seulement). Tout utilisateur peut créer les siens.
func (s *Server) createNetwork(w http.ResponseWriter, r *http.Request) {
	c, ok := s.need(w, r)
	if !ok {
		return
	}
	var req struct {
		Name   string `json:"name"`
		Subnet string `json:"subnet"`
	}
	if !decode(w, r, &req) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	n, err := s.Instances.CreateSharedNetwork(ctx, instances.SharedNetworkOptions{Name: req.Name, Subnet: req.Subnet, Owner: c.ID})
	s.Record(c, "ui:network.create", "", map[string]any{"network": n.Name, "requested": req.Name, "subnet": req.Subnet}, err)
	if err != nil {
		instanceErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, networkView{ManagedNetwork: n, Attached: []string{}, Usable: true})
}

// deleteNetwork supprime un réseau partagé inutilisé (administrateur ou propriétaire).
func (s *Server) deleteNetwork(w http.ResponseWriter, r *http.Request) {
	c, ok := s.need(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	name := r.PathValue("name")
	nets, err := s.Instances.ManagedNetworks(ctx)
	if err != nil {
		instanceErr(w, err)
		return
	}
	k := slices.IndexFunc(nets, func(n instances.ManagedNetwork) bool { return n.Name == name })
	if k < 0 || !s.canSeeNetwork(c, nets[k]) {
		writeErr(w, http.StatusNotFound, "réseau introuvable")
		return
	}
	if !nets[k].Shared || !s.canUseNetwork(c, nets[k]) {
		writeErr(w, http.StatusForbidden, "seul un réseau partagé se supprime, par son propriétaire ou un administrateur")
		return
	}
	err = s.Instances.RemoveSharedNetwork(ctx, name)
	s.Record(c, "ui:network.delete", "", map[string]any{"network": name}, err)
	if err != nil {
		instanceErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// setInternet autorise ou coupe l'accès Internet d'un réseau géré
// (administrateurs) : le réseau est recréé et ses conteneurs rattachés à chaud.
func (s *Server) setInternet(w http.ResponseWriter, r *http.Request) {
	c, ok := s.needAdmin(w, r)
	if !ok {
		return
	}
	var req struct {
		Allowed bool `json:"allowed"`
	}
	if !decode(w, r, &req) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	name := r.PathValue("name")
	n, err := s.Instances.SetInternet(ctx, name, req.Allowed)
	s.Record(c, "ui:instance.internet", n.Instance, map[string]any{"network": name, "allowed": req.Allowed}, err)
	if err != nil {
		instanceErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, n)
}

func (s *Server) deleteInstance(w http.ResponseWriter, r *http.Request) {
	inst, c, ok := s.Instance(w, r)
	if !ok {
		return
	}
	purge := r.URL.Query().Get("purge") == "1"
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	err := s.Instances.Remove(ctx, inst.Name, purge)
	s.Record(c, "ui:instance.remove", inst.Name, map[string]any{"purge": purge}, err)
	if err != nil {
		instanceErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- Jetons -----------------------------------------------------------------------------------------

type tokenView struct {
	tokens.Info
	OwnerName string `json:"ownerName,omitempty"`
	Mine      bool   `json:"mine"`
}

func (s *Server) ownerName(id string) string {
	switch {
	case id == "":
		return "CLI"
	case s.Accounts == nil:
		return id
	}
	if a, ok := s.Accounts.Get(id); ok {
		return a.Name
	}
	return id
}

func (s *Server) listTokens(w http.ResponseWriter, r *http.Request) {
	c, ok := s.need(w, r)
	if !ok {
		return
	}
	out := []tokenView{}
	for _, t := range s.Tokens.List() {
		if c.Admin || (t.Owner != "" && t.Owner == c.ID) {
			out = append(out, tokenView{Info: t, OwnerName: s.ownerName(t.Owner), Mine: t.Owner == c.ID})
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) createToken(w http.ResponseWriter, r *http.Request) {
	c, ok := s.need(w, r)
	if !ok {
		return
	}
	var req struct {
		Name      string   `json:"name"`
		Instances []string `json:"instances"`
		TTLHours  int      `json:"ttlHours"`
	}
	if !decode(w, r, &req) {
		return
	}
	if len(req.Instances) == 0 || req.TTLHours < 0 || req.TTLHours > 24*365 {
		writeErr(w, http.StatusBadRequest, "nom, instances et durée (0 à 8760 h) obligatoires")
		return
	}
	for _, n := range req.Instances {
		if n == tokens.Any {
			if !c.Admin {
				writeErr(w, http.StatusForbidden, "la portée « toutes les instances » est réservée aux administrateurs")
				return
			}
			continue
		}
		inst, found := s.Instances.Get(n)
		if !found || !c.CanSee(inst) {
			writeErr(w, http.StatusBadRequest, "instance inconnue : "+n)
			return
		}
	}
	secret, info, err := s.Tokens.CreateFor(c.ID, req.Name, slices.Compact(slices.Sorted(slices.Values(req.Instances))),
		time.Duration(req.TTLHours)*time.Hour)
	s.Record(c, "ui:token.create", "", map[string]any{"name": req.Name, "scope": req.Instances, "ttlHours": req.TTLHours}, err)
	switch {
	case errors.Is(err, tokens.ErrInvalid), errors.Is(err, tokens.ErrTooMany):
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	case err != nil:
		slog.Error("jeton", "err", err)
		writeErr(w, http.StatusInternalServerError, "erreur interne")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"secret": secret, "token": tokenView{Info: info, OwnerName: c.Name, Mine: true}})
}

func (s *Server) revokeToken(w http.ResponseWriter, r *http.Request) {
	c, ok := s.need(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	allowed := c.Admin
	for _, t := range s.Tokens.List() {
		if t.ID == id && t.Owner != "" && t.Owner == c.ID {
			allowed = true
		}
	}
	if !allowed {
		writeErr(w, http.StatusNotFound, tokens.ErrNotFound.Error())
		return
	}
	err := s.Tokens.Revoke(id)
	s.Record(c, "ui:token.revoke", "", map[string]any{"id": id}, err)
	if errors.Is(err, tokens.ErrNotFound) {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "erreur interne")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- Journal d'audit ---------------------------------------------------------------------------------

func (s *Server) readAudit(w http.ResponseWriter, r *http.Request) {
	c, ok := s.need(w, r)
	if !ok {
		return
	}
	events, err := audit.Read(s.AuditFile, 0)
	if err != nil {
		writeJSON(w, http.StatusOK, []audit.Event{})
		return
	}
	writeJSON(w, http.StatusOK, s.lastVisible(c, events, auditCount(r, 100)))
}

// auditCount lit le paramètre n (1 à 1000).
func auditCount(r *http.Request, def int) int {
	if v := r.URL.Query().Get("n"); v != "" {
		if k, err := strconv.Atoi(v); err == nil && k >= 1 && k <= 1000 {
			return k
		}
	}
	return def
}

// canSeeEvent : un administrateur voit tout ; un utilisateur ses propres actions
// et ce qui touche ses instances.
func (s *Server) canSeeEvent(c Caller, ev audit.Event) bool {
	if c.Admin || ev.User == c.ID {
		return true
	}
	inst, found := s.Instances.Get(ev.Instance)
	return found && c.CanSee(inst)
}

// lastVisible renvoie les n derniers événements visibles, du plus récent au plus ancien.
func (s *Server) lastVisible(c Caller, events []audit.Event, n int) []audit.Event {
	out := make([]audit.Event, 0, min(n, len(events)))
	for i := len(events) - 1; i >= 0 && len(out) < n; i-- {
		if s.canSeeEvent(c, events[i]) {
			out = append(out, events[i])
		}
	}
	return out
}

// Durées du suivi en direct : commentaire de maintien (proxys, NAT) et durée de vie
// d'une connexion. À l'échéance, le navigateur se reconnecte seul : la session est
// alors revérifiée et un nouvel instantané envoyé.
var (
	streamPing   = 25 * time.Second
	streamMaxAge = 10 * time.Minute
)

// streamAudit suit le journal en Server-Sent Events (tail -f) : un événement
// « snapshot » (les n derniers visibles, du plus récent au plus ancien) puis un
// message par nouvel événement visible.
func (s *Server) streamAudit(w http.ResponseWriter, r *http.Request) {
	c, ok := s.need(w, r)
	if !ok {
		return
	}
	if s.Audit == nil {
		writeErr(w, http.StatusNotFound, "journal indisponible")
		return
	}
	snap, events, stop, err := s.Audit.Follow(256)
	if err != nil {
		slog.Error("audit", "err", err)
		writeErr(w, http.StatusInternalServerError, "erreur interne")
		return
	}
	defer stop()
	rc := http.NewResponseController(w)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no") // pas de mise en tampon par un reverse proxy nginx
	w.WriteHeader(http.StatusOK)

	send := func(event string, v any) bool {
		b, err := json.Marshal(v)
		if err != nil {
			return false
		}
		if event != "" {
			if _, err := io.WriteString(w, "event: "+event+"\n"); err != nil {
				return false
			}
		}
		if _, err := io.WriteString(w, "data: "+string(b)+"\n\n"); err != nil {
			return false
		}
		return rc.Flush() == nil
	}
	if _, err := io.WriteString(w, "retry: 3000\n\n"); err != nil {
		return
	}
	if !send("snapshot", s.lastVisible(c, snap, auditCount(r, 500))) {
		return
	}
	ping := time.NewTicker(streamPing)
	defer ping.Stop()
	end := time.NewTimer(streamMaxAge)
	defer end.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-end.C:
			return
		case <-ping.C:
			if _, err := io.WriteString(w, ": ping\n\n"); err != nil || rc.Flush() != nil {
				return
			}
		case ev, open := <-events:
			if !open { // décroché (retard) ou arrêt du serveur : le client se reconnecte
				return
			}
			if s.canSeeEvent(c, ev) && !send("", ev) {
				return
			}
		}
	}
}

// --- Compte et administration --------------------------------------------------------------------

func accountErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, auth.ErrNoAccount):
		writeErr(w, http.StatusNotFound, err.Error())
	case errors.Is(err, auth.ErrBadCredentials):
		writeErr(w, http.StatusForbidden, "mot de passe actuel incorrect")
	case errors.Is(err, auth.ErrInvalidAccount), errors.Is(err, auth.ErrLastAdmin), errors.Is(err, auth.ErrAccountExists):
		writeErr(w, http.StatusBadRequest, err.Error())
	default:
		slog.Error("compte", "err", err)
		writeErr(w, http.StatusInternalServerError, "erreur interne")
	}
}

func (s *Server) changePassword(w http.ResponseWriter, r *http.Request) {
	c, ok := s.need(w, r)
	if !ok {
		return
	}
	var req struct {
		Current string `json:"current"`
		New     string `json:"new"`
	}
	if !decode(w, r, &req) {
		return
	}
	if err := s.Accounts.ChangePassword(c.ID, req.Current, req.New); err != nil {
		accountErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) adminUsers(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.needAdmin(w, r); !ok {
		return
	}
	writeJSON(w, http.StatusOK, s.Accounts.List())
}

func (s *Server) adminCreateUser(w http.ResponseWriter, r *http.Request) {
	c, ok := s.needAdmin(w, r)
	if !ok {
		return
	}
	var req struct {
		Username, Name, Email, Password, Role string
	}
	if !decode(w, r, &req) {
		return
	}
	acc, err := s.Accounts.CreateLocal(auth.NewAccount{Username: req.Username, Name: req.Name, Email: req.Email,
		Password: req.Password, Role: req.Role, Status: auth.StatusActive})
	s.Record(c, "ui:user.create", "", map[string]any{"user": req.Username, "role": req.Role}, err)
	if err != nil {
		accountErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, acc.Info())
}

func (s *Server) adminPatchUser(w http.ResponseWriter, r *http.Request) {
	c, ok := s.needAdmin(w, r)
	if !ok {
		return
	}
	var req struct {
		Name     *string `json:"name"`
		Email    *string `json:"email"`
		Role     *string `json:"role"`
		Status   *string `json:"status"`
		Password *string `json:"password"`
	}
	if !decode(w, r, &req) {
		return
	}
	id := r.PathValue("id")
	acc, err := s.Accounts.Update(id, auth.Patch{Name: req.Name, Email: req.Email, Role: req.Role, Status: req.Status, Password: req.Password})
	s.Record(c, "ui:user.update", "", map[string]any{"user": id, "role": req.Role, "status": req.Status, "password": req.Password != nil}, err)
	if err != nil {
		accountErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, acc.Info())
}

func (s *Server) adminDeleteUser(w http.ResponseWriter, r *http.Request) {
	c, ok := s.needAdmin(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if id == c.ID {
		writeErr(w, http.StatusBadRequest, "vous ne pouvez pas supprimer votre propre compte")
		return
	}
	err := s.Accounts.Delete(id)
	s.Record(c, "ui:user.delete", "", map[string]any{"user": id}, err)
	if err != nil {
		accountErr(w, err)
		return
	}
	// Ses jetons ne doivent pas lui survivre.
	for _, t := range s.Tokens.List() {
		if t.Owner == id {
			_ = s.Tokens.Revoke(t.ID)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}
