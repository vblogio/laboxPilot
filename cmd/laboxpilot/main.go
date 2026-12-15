// Commande laboxpilot : serveur MCP d'instances de travail et petite CLI
// d'administration (instances, jetons, journal d'audit).
//
//	laboxpilot [serve]                         démarre le serveur
//	laboxpilot healthcheck                     sonde (pour Docker)
//	laboxpilot instance create|list|start|stop|rm|root|ports ...
//	laboxpilot token create|list|revoke ...
//	laboxpilot audit verify
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/vLab-BZH/laboxpilot/internal/audit"
	"github.com/vLab-BZH/laboxpilot/internal/docker"
	"github.com/vLab-BZH/laboxpilot/internal/instances"
	"github.com/vLab-BZH/laboxpilot/internal/mcp"
	"github.com/vLab-BZH/laboxpilot/internal/recordings"
	"github.com/vLab-BZH/laboxpilot/internal/tokens"
	"github.com/vLab-BZH/laboxpilot/internal/web"
)

// version : version publiée du code (ligne la plus récente du tableau « Versions »
// du README, vérifié par TestVersionREADME), affichée dans « À propos ».
// Remplaçables au build : -ldflags "-X main.version=... -X main.commit=... -X main.buildDate=...".
var (
	version   = "1.0.2"
	commit    = ""
	buildDate = ""
)

type config struct {
	Listen      string
	DataDir     string
	DockerHost  string
	PublicURL   string
	Images      map[string]string
	MaxBodyMB   int
	MaxOutputKB int
	WorkRoot    string  // racine des dossiers de l'hôte montables sur /work ; vide : désactivé
	BindRoots   string  // racines (séparées par :) des dossiers de l'hôte montables en volume supplémentaire ; vide : WorkRoot
	MaxSnap     int     // snapshots gardés par instance (SNAPSHOT_MAX)
	MaxInstMem  int     // INSTANCE_MAX_MEMORY_MB : maximum de mémoire par instance (0 : automatique)
	MaxInstCPUs float64 // INSTANCE_MAX_CPUS : maximum de vCPU par instance (0 : automatique)
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(key)); err == nil && v > 0 {
		return v
	}
	return def
}

func loadConfig() config {
	return config{
		Listen:     env("LISTEN_ADDR", ":8080"),
		DataDir:    env("DATA_DIR", "/data"),
		DockerHost: env("DOCKER_HOST", "unix:///var/run/docker.sock"),
		PublicURL:  strings.TrimRight(env("PUBLIC_URL", "http://localhost:8080"), "/"),
		Images: map[string]string{
			"debian": env("IMAGE_DEBIAN", "laboxpilot/debian:13"),
			"ubuntu": env("IMAGE_UBUNTU", "laboxpilot/ubuntu:24.04"),
		},
		MaxBodyMB:   envInt("MAX_BODY_MB", 8),
		MaxOutputKB: envInt("MAX_OUTPUT_KB", 256),
		WorkRoot:    os.Getenv("WORK_ROOT"),
		BindRoots:   os.Getenv("BIND_ROOTS"),
		MaxSnap:     envInt("SNAPSHOT_MAX", instances.DefaultMaxSnapshots),
		MaxInstMem:  envInt("INSTANCE_MAX_MEMORY_MB", 0),
		MaxInstCPUs: envFloat("INSTANCE_MAX_CPUS"),
	}
}

// envFloat lit un nombre décimal (point ou virgule) ; vide : 0.
func envFloat(key string) float64 {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return 0
	}
	f, err := strconv.ParseFloat(strings.Replace(v, ",", ".", 1), 64)
	if err != nil {
		fatal(fmt.Errorf("%s invalide (nombre attendu, ex. 4 ou 2.5)", key))
	}
	return f
}

// workOption traduit --work-volume / --work-bind (exclusifs).
func workOption(vol, bind string) *instances.WorkMount {
	switch {
	case vol != "" && bind != "":
		fatal(errors.New("--work-volume et --work-bind sont exclusifs"))
	case vol != "":
		return &instances.WorkMount{Type: "volume", Source: vol}
	case bind != "":
		return &instances.WorkMount{Type: "bind", Source: bind}
	}
	return nil
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "erreur :", err)
	os.Exit(1)
}

const usage = `usage : laboxpilot <commande>

  serve                                         démarre le serveur (défaut)
  healthcheck                                   sonde de santé
  instance create <nom> [--distro debian|ubuntu] [--memory Mo] [--cpus N] [--pids N]
                        [--tools exec,read_file,...] [--description texte] [--root]
                        [--work-volume laboxpilot-<x>-work | --work-bind sous/dossier]
  instance list | start <nom> | stop <nom> | rm <nom> [--purge]
  instance root <nom> [--off]                   autorise (ou retire) les commandes en root
  instance ports <nom> [IP:]HÔTE:CONT[/udp]...  publie ces ports sur l'hôte (remplace la liste, recrée
                                                le conteneur ; IP par défaut 127.0.0.1 ; aucun : tout retirer)
  instance mounts <nom> SOURCE:CIBLE[:ro]...   volumes supplémentaires : volume Docker ou /dossier/hôte
                                                sous BIND_ROOTS (remplace la liste, recrée le conteneur)
  token create --name <nom> --instance <nom,...|*> [--ttl 720h]
  token list | revoke <id>
  audit verify | show [-n 20]
  version
`

func main() {
	args := os.Args[1:]
	cmd := "serve"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd, args = args[0], args[1:]
	}
	switch cmd {
	case "serve":
		serve()
	case "healthcheck":
		healthcheck()
	case "instance":
		instanceCmd(args)
	case "token":
		tokenCmd(args)
	case "audit":
		auditCmd(args)
	case "version":
		fmt.Println(version)
	case "help":
		fmt.Print(usage)
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
}

func serve() {
	cfg := loadConfig()
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		fatal(err)
	}
	eng, err := docker.New(cfg.DockerHost)
	if err != nil {
		fatal(err)
	}
	mgr, err := instances.Open(cfg.DataDir, eng, cfg.Images)
	if err != nil {
		fatal(err)
	}
	if err := mgr.SetWorkRoot(cfg.WorkRoot); err != nil {
		fatal(err)
	}
	if err := mgr.SetBindRoots(strings.Split(cfg.BindRoots, ":")); err != nil {
		fatal(err)
	}
	mgr.SetMaxSnapshots(cfg.MaxSnap)
	if err := mgr.SetDefaultLimits(cfg.MaxInstMem, cfg.MaxInstCPUs); err != nil {
		fatal(err)
	}
	// Installation du systemctl de remplacement dans les conteneurs dont l'image ne l'a pas.
	mgr.SetRunner(eng, filepath.Join(cfg.DataDir, "boot"))
	go func() {
		if err := mgr.PrefetchSystemctl(context.Background()); err != nil {
			slog.Warn("systemctl de remplacement non récupéré au démarrage (nouvel essai à l'activation)", "err", err)
		} else {
			slog.Info("systemctl de remplacement prêt", "version", instances.SystemctlVersion)
		}
	}()
	tk, err := tokens.Open(cfg.DataDir)
	if err != nil {
		fatal(err)
	}
	al, err := audit.Open(filepath.Join(cfg.DataDir, "audit", "audit.jsonl"))
	if err != nil {
		fatal(err)
	}
	defer al.Close()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	if err := eng.Ping(pctx); err != nil {
		slog.Warn("Docker injoignable au démarrage", "host", cfg.DockerHost, "err", err)
	}
	cancel()

	srv := &mcp.Server{
		Instances: mgr, Runner: eng, Tokens: tk, Audit: al, Version: version,
		MaxBody: int64(cfg.MaxBodyMB) << 20, MaxOutput: cfg.MaxOutputKB << 10,
	}
	mode := strings.ToLower(env("AUTH_MODE", "local"))
	registration := strings.ToLower(env("REGISTRATION", "closed"))
	if registration != "closed" && registration != "approval" && registration != "open" {
		fatal(errors.New("REGISTRATION invalide (closed, approval ou open)"))
	}
	a, accounts, err := authentication(ctx, mode, cfg.DataDir, registration)
	if err != nil {
		fatal(err)
	}
	rec, err := recordings.Open(filepath.Join(cfg.DataDir, "recordings"))
	if err != nil {
		fatal(err)
	}
	ui := &web.Server{
		Recordings: rec, RecordInput: envBool("CONSOLE_RECORD_INPUT", false),
		ConsoleDetached: envDuration("CONSOLE_DETACHED_TIMEOUT", web.DefaultDetachedTimeout),
		ConsoleIdle:     envDuration("CONSOLE_IDLE_TIMEOUT", web.DefaultIdleTimeout),
		OpenTTY: func(ctx context.Context, container string, o docker.TTYOpts) (web.Terminal, error) {
			t, err := eng.ExecTTY(ctx, container, o)
			if err != nil {
				return nil, err
			}
			return t, nil
		},
		Instances: mgr, Tokens: tk, Audit: al, AuditFile: filepath.Join(cfg.DataDir, "audit", "audit.jsonl"),
		Auth: a, Accounts: accounts, Mode: mode, OIDCName: env("OIDC_NAME", "SSO"),
		Version: version, Commit: commit, BuildDate: buildDate, Started: time.Now(),
		PublicURL: cfg.PublicURL, Registration: registration,
		Metrics: eng,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, "ok") })
	mux.Handle("/mcp/{instance}", srv) // jeton d'API, hors session
	mux.Handle("/", ui.Handler())
	hs := &http.Server{
		Addr: cfg.Listen, ReadHeaderTimeout: 10 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Content-Type-Options", "nosniff")
			mux.ServeHTTP(w, r)
		}),
	}
	hs.RegisterOnShutdown(al.StopFollowers) // termine les suivis en direct du journal
	hs.RegisterOnShutdown(ui.CloseConsoles) // clôt les consoles et finalise leurs enregistrements
	go func() {
		<-ctx.Done()
		sctx, c := context.WithTimeout(context.Background(), 10*time.Second)
		defer c()
		_ = hs.Shutdown(sctx)
	}()
	// Adresses IP de l'hôte (sélecteurs d'exposition des ports) : détectées en tâche de fond
	// au démarrage par un conteneur jetable en réseau host ; HOST_ADDR_DETECT=false pour s'en passer.
	if envBool("HOST_ADDR_DETECT", true) {
		go func() {
			// Docker (ou son proxy) peut démarrer après laBoxPilot : quelques essais espacés.
			for try, wait := 1, 5*time.Second; ; try, wait = try+1, wait*2 {
				dctx, c := context.WithTimeout(ctx, time.Minute)
				list, err := mgr.DetectHostAddrs(dctx)
				c()
				if err == nil {
					slog.Info("adresses de l'hôte détectées", "n", len(list))
					return
				}
				if try == 5 {
					slog.Warn("détection des adresses de l'hôte abandonnée", "err", err)
					return
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(wait):
				}
			}
		}()
	}
	slog.Info("laBoxPilot démarré", "version", version, "listen", cfg.Listen, "instances", len(mgr.List()))
	if err := hs.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		fatal(err)
	}
}

func healthcheck() {
	addr := loadConfig().Listen
	if strings.HasPrefix(addr, ":") {
		addr = "127.0.0.1" + addr
	}
	c := http.Client{Timeout: 4 * time.Second}
	resp, err := c.Get("http://" + addr + "/healthz")
	if err != nil || resp.StatusCode != http.StatusOK {
		os.Exit(1)
	}
}

// parse analyse les options même placées après les arguments positionnels
// (« instance create dev --distro ubuntu ») et renvoie ces derniers.
func parse(fs *flag.FlagSet, args []string) []string {
	var pos []string
	for {
		_ = fs.Parse(args)
		if fs.NArg() == 0 {
			return pos
		}
		pos = append(pos, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

func split(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func manager() (*instances.Manager, config) {
	cfg := loadConfig()
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		fatal(err)
	}
	eng, err := docker.New(cfg.DockerHost)
	if err != nil {
		fatal(err)
	}
	m, err := instances.Open(cfg.DataDir, eng, cfg.Images)
	if err != nil {
		fatal(err)
	}
	if err := m.SetWorkRoot(cfg.WorkRoot); err != nil {
		fatal(err)
	}
	if err := m.SetBindRoots(strings.Split(cfg.BindRoots, ":")); err != nil {
		fatal(err)
	}
	m.SetMaxSnapshots(cfg.MaxSnap)
	if err := m.SetDefaultLimits(cfg.MaxInstMem, cfg.MaxInstCPUs); err != nil {
		fatal(err)
	}
	return m, cfg
}

func instanceCmd(args []string) {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	sub, args := args[0], args[1:]
	fs := flag.NewFlagSet("instance "+sub, flag.ExitOnError)
	distro := fs.String("distro", "debian", "distribution (debian, ubuntu)")
	memory := fs.Int("memory", 0, "mémoire en Mo (défaut 2048)")
	cpus := fs.Float64("cpus", 0, "CPU (défaut 2)")
	pids := fs.Int64("pids", 0, "nombre maximal de processus (défaut 512)")
	tools := fs.String("tools", "", "outils MCP activés, séparés par des virgules (défaut : tous)")
	desc := fs.String("description", "", "description")
	purge := fs.Bool("purge", false, "supprimer aussi le volume /work (irréversible)")
	root := fs.Bool("root", false, "create : autoriser les commandes en root (apt install...)")
	off := fs.Bool("off", false, "root : retirer l'accès root")
	workVol := fs.String("work-volume", "", "create : reprendre ce volume laboxpilot-<nom>-work existant pour /work")
	workBind := fs.String("work-bind", "", "create : monter ce sous-dossier de WORK_ROOT sur /work")
	pos := parse(fs, args)
	m, _ := manager()
	ctx := context.Background()
	need := func() string {
		if len(pos) != 1 {
			fatal(fmt.Errorf("un nom d'instance est attendu"))
		}
		return pos[0]
	}
	switch sub {
	case "create":
		inst, err := m.Create(ctx, need(), *distro, instances.Options{
			Description: *desc, MemoryMB: *memory, CPUs: *cpus, Pids: *pids, Tools: split(*tools), Root: *root,
			Work: workOption(*workVol, *workBind),
		})
		if err != nil {
			fatal(err)
		}
		wm := inst.WorkMount()
		fmt.Printf("instance %q créée et démarrée (%s, %d Mo, %g CPU, /work : %s %s)\n", inst.Name, inst.Image, inst.MemoryMB, inst.CPUs, wm.Type, wm.Source)
	case "root":
		inst, recreated, err := m.SetRoot(ctx, need(), !*off)
		if err != nil {
			fatal(err)
		}
		switch {
		case !inst.Root:
			fmt.Printf("accès root retiré sur %q (conteneur conservé)\n", inst.Name)
		case recreated:
			fmt.Printf("accès root autorisé sur %q : conteneur recréé avec les capacités d'apt (/work conservé)\n", inst.Name)
		default:
			fmt.Printf("accès root autorisé sur %q\n", inst.Name)
		}
	case "ports":
		if len(pos) < 1 {
			fatal(fmt.Errorf("un nom d'instance est attendu"))
		}
		var ports []instances.Port
		for _, a := range pos[1:] {
			p, err := instances.ParsePort(a)
			if err != nil {
				fatal(err)
			}
			ports = append(ports, p)
		}
		inst, recreated, err := m.SetPorts(ctx, pos[0], ports)
		if err != nil {
			fatal(err)
		}
		if !recreated {
			fmt.Printf("ports inchangés sur %q\n", inst.Name)
			return
		}
		fmt.Printf("conteneur %q recréé (/work conservé), ports publiés :", inst.Name)
		if len(inst.Ports) == 0 {
			fmt.Print(" aucun")
		}
		for _, p := range inst.Ports {
			fmt.Print(" ", p)
		}
		fmt.Println()
	case "mounts":
		if len(pos) < 1 {
			fatal(fmt.Errorf("un nom d'instance est attendu"))
		}
		var mounts []instances.Mount
		for _, a := range pos[1:] {
			mt, err := instances.ParseMount(a)
			if err != nil {
				fatal(err)
			}
			mounts = append(mounts, mt)
		}
		inst, recreated, err := m.SetMounts(ctx, pos[0], mounts, true)
		if err != nil {
			fatal(err)
		}
		if !recreated {
			fmt.Printf("volumes inchangés sur %q\n", inst.Name)
			return
		}
		fmt.Printf("conteneur %q recréé (/work conservé), volumes supplémentaires :", inst.Name)
		if len(inst.Mounts) == 0 {
			fmt.Print(" aucun")
		}
		for _, mt := range inst.Mounts {
			fmt.Print(" ", mt)
		}
		fmt.Println()
	case "list":
		w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "NOM\tÉTAT\tDISTRIBUTION\tMÉMOIRE\tCPU\tROOT\tOUTILS")
		for _, i := range m.List() {
			st, err := m.Status(ctx, i.Name)
			if err != nil {
				st = "?"
			}
			r := "non"
			if i.Root {
				r = "oui"
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%d Mo\t%g\t%s\t%s\n", i.Name, st, i.Distro, i.MemoryMB, i.CPUs, r, strings.Join(i.EnabledTools(), ","))
		}
		w.Flush()
	case "start":
		if err := m.Start(ctx, need()); err != nil {
			fatal(err)
		}
	case "stop":
		if err := m.Stop(ctx, need()); err != nil {
			fatal(err)
		}
	case "rm":
		if err := m.Remove(ctx, need(), *purge); err != nil {
			fatal(err)
		}
		if *purge {
			fmt.Println("instance et volume /work supprimés")
		} else {
			fmt.Println("instance supprimée ; le volume /work est conservé (--purge pour le supprimer)")
		}
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
}

func tokenCmd(args []string) {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	sub, args := args[0], args[1:]
	fs := flag.NewFlagSet("token "+sub, flag.ExitOnError)
	name := fs.String("name", "", "nom du jeton")
	inst := fs.String("instance", "", "instances autorisées, séparées par des virgules, ou * pour toutes")
	ttl := fs.Duration("ttl", 0, "durée de validité (ex. 720h ; défaut : sans expiration)")
	pos := parse(fs, args)
	cfg := loadConfig()
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		fatal(err)
	}
	st, err := tokens.Open(cfg.DataDir)
	if err != nil {
		fatal(err)
	}
	switch sub {
	case "create":
		scope := split(*inst)
		secret, info, err := st.Create(*name, scope, *ttl)
		if err != nil {
			fatal(err)
		}
		fmt.Printf("Jeton %q créé (affiché une seule fois, conservez-le) :\n\n  %s\n\n", info.Name, secret)
		for _, s := range scope {
			if s == tokens.Any {
				fmt.Printf("URL : %s/mcp/<instance>\n", cfg.PublicURL)
				continue
			}
			fmt.Printf("URL : %s/mcp/%s\n", cfg.PublicURL, s)
		}
		fmt.Printf("\nClaude Code : claude mcp add --transport http <nom> <URL> --header \"Authorization: Bearer %s\"\n", secret)
	case "list":
		w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "ID\tNOM\tINSTANCES\tCRÉÉ\tEXPIRE\tDERNIER USAGE")
		for _, t := range st.List() {
			exp, last := "jamais", "jamais"
			if !t.Expires.IsZero() {
				exp = t.Expires.Format("2006-01-02 15:04")
			}
			if !t.LastUsed.IsZero() {
				last = t.LastUsed.Format("2006-01-02 15:04")
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", t.ID, t.Name, strings.Join(t.Scope, ","), t.Created.Format("2006-01-02 15:04"), exp, last)
		}
		w.Flush()
	case "revoke":
		if len(pos) != 1 {
			fatal(fmt.Errorf("un identifiant de jeton est attendu (token list)"))
		}
		if err := st.Revoke(pos[0]); err != nil {
			fatal(err)
		}
		fmt.Println("jeton révoqué")
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
}

func auditCmd(args []string) {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	sub, args := args[0], args[1:]
	fs := flag.NewFlagSet("audit "+sub, flag.ExitOnError)
	last := fs.Int("n", 20, "nombre d'entrées affichées (0 : toutes)")
	parse(fs, args)
	file := filepath.Join(loadConfig().DataDir, "audit", "audit.jsonl")
	if _, err := os.Stat(file); os.IsNotExist(err) {
		fmt.Println("0 entrée : aucun appel enregistré pour l'instant")
		return
	}
	switch sub {
	case "verify":
		n, err := audit.Verify(file)
		if err != nil {
			fatal(fmt.Errorf("%s : %w", file, err))
		}
		fmt.Printf("%d entrées, chaîne intacte\n", n)
	case "show":
		events, err := audit.Read(file, *last)
		if err != nil {
			fatal(err)
		}
		for _, e := range events {
			status := "ok"
			if !e.OK {
				status = "ERREUR"
			}
			exit := ""
			if e.ExitCode != nil {
				exit = fmt.Sprintf(" exit=%d", *e.ExitCode)
			}
			var ab bytes.Buffer
			enc := json.NewEncoder(&ab)
			enc.SetEscapeHTML(false)
			_ = enc.Encode(e.Args)
			args := strings.TrimSpace(ab.String())
			fmt.Printf("%s  %s  %s  %s  %s%s  %dms  %s", e.Time.Local().Format("2006-01-02 15:04:05"),
				e.TokenName, e.Instance, e.Tool, status, exit, e.DurationMs, args)
			if e.Error != "" {
				fmt.Printf("  erreur=%q", e.Error)
			}
			fmt.Println()
		}
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
}
