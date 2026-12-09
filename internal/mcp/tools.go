package mcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/vLab-BZH/laboxpilot/internal/docker"
	"github.com/vLab-BZH/laboxpilot/internal/instances"
)

const (
	workDir      = "/work"
	maxFileBytes = 5 << 20 // taille maximale d'un fichier lu ou écrit
	maxCommand   = 64 << 10
	maxEntries   = 1000
	maxTimeout   = 900
	auditTrunc   = 500 // runes conservées par argument dans le journal
)

// argError est une erreur due aux arguments : son message est montré tel quel.
type argError string

func (e argError) Error() string { return string(e) }

func argf(format string, a ...any) error { return argError(fmt.Sprintf(format, a...)) }

// auditInfo : ce qu'un outil verse au journal (jamais le contenu des fichiers).
type auditInfo struct {
	args     map[string]any
	exitCode *int
}

type toolCall struct {
	s    *Server
	ctx  context.Context
	inst instances.Instance
}

type handler func(c *toolCall, raw json.RawMessage) (any, *auditInfo, error)

type toolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

func obj(required []string, props map[string]any) map[string]any {
	m := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		m["required"] = required
	}
	return m
}

var defs = []toolDef{
	{
		Name: "exec",
		Description: "Exécute une commande bash (bash -lc) dans l'instance, en tant qu'utilisateur non-root « agent », " +
			"dans /work par défaut. Renvoie stdout, stderr et le code de sortie. La commande est interrompue au bout de " +
			"timeout_seconds (120 par défaut, 900 au plus) ; pour un processus long, le lancer en arrière-plan " +
			"(nohup ... &) et suivre son journal.",
		InputSchema: obj([]string{"command"}, map[string]any{
			"command":         map[string]any{"type": "string", "description": "Commande ou script bash."},
			"cwd":             map[string]any{"type": "string", "description": "Répertoire de travail (défaut /work)."},
			"timeout_seconds": map[string]any{"type": "integer", "minimum": 1, "maximum": maxTimeout, "description": "Délai maximal (défaut 120)."},
		}),
	},
	{
		Name:        "read_file",
		Description: "Lit un fichier de /work. Le contenu est renvoyé en UTF-8, ou en base64 s'il n'est pas du texte.",
		InputSchema: obj([]string{"path"}, map[string]any{
			"path":      map[string]any{"type": "string", "description": "Chemin dans /work (relatif à /work ou absolu)."},
			"max_bytes": map[string]any{"type": "integer", "minimum": 1, "maximum": maxFileBytes, "description": "Taille maximale renvoyée (défaut 262144)."},
		}),
	},
	{
		Name:        "write_file",
		Description: "Écrit un fichier dans /work (5 Mio au plus). Crée les dossiers manquants et remplace le fichier existant, sauf overwrite:false.",
		InputSchema: obj([]string{"path", "content"}, map[string]any{
			"path":        map[string]any{"type": "string", "description": "Chemin dans /work."},
			"content":     map[string]any{"type": "string", "description": "Contenu du fichier."},
			"encoding":    map[string]any{"type": "string", "enum": []string{"utf-8", "base64"}, "description": "Codage de content (défaut utf-8)."},
			"mode":        map[string]any{"type": "string", "description": "Droits en octal (défaut 0644)."},
			"create_dirs": map[string]any{"type": "boolean", "description": "Créer les dossiers parents (défaut true)."},
			"overwrite":   map[string]any{"type": "boolean", "description": "Remplacer un fichier existant (défaut true)."},
		}),
	},
	{
		Name:        "list_dir",
		Description: "Liste le contenu d'un dossier de /work (1000 entrées au plus), avec type, taille et date de modification.",
		InputSchema: obj(nil, map[string]any{
			"path": map[string]any{"type": "string", "description": "Dossier dans /work (défaut /work)."},
		}),
	},
}

// execRootDef est la définition d'exec pour une instance où l'accès root est
// activé : elle ajoute l'argument as_root.
func execRootDef() toolDef {
	d := defs[0]
	props := map[string]any{"as_root": map[string]any{"type": "boolean",
		"description": "Exécuter en root (défaut false), par exemple pour apt-get install. À n'utiliser que si nécessaire ; chaque appel est journalisé."}}
	for k, v := range d.InputSchema["properties"].(map[string]any) {
		props[k] = v
	}
	d.InputSchema = obj([]string{"command"}, props)
	d.Description += " L'accès root est activé pour cette instance : as_root:true lance la commande en root."
	return d
}

var handlers = map[string]handler{
	"exec": execTool, "read_file": readFile, "write_file": writeFile, "list_dir": listDir,
}

func instructions(i instances.Instance) string {
	return fmt.Sprintf("Instance « %s » (%s, %d Mo de mémoire, %g CPU). Les commandes tournent en tant qu'utilisateur non-root « agent ». "+
		"Le dossier /work est le répertoire de travail et le seul volume persistant si l'instance est recréée. "+
		"Les outils de fichiers sont limités à /work, pas exec. Outils activés : %s.%s",
		i.Name, i.Distro, i.MemoryMB, i.CPUs, strings.Join(i.EnabledTools(), ", "), rootNote(i))
}

func rootNote(i instances.Instance) string {
	if !i.Root || !i.ToolEnabled("exec") {
		return ""
	}
	return " L'accès root est activé : exec accepte as_root:true (apt-get install, etc.). Les paquets installés hors de /work " +
		"sont perdus si le conteneur est recréé."
}

// resolve normalise un chemin et le confine à /work.
func resolve(p string) (string, error) {
	if p == "" || strings.ContainsRune(p, 0) {
		return "", argf("chemin invalide")
	}
	if !path.IsAbs(p) {
		p = path.Join(workDir, p)
	}
	p = path.Clean(p)
	if p != workDir && !strings.HasPrefix(p, workDir+"/") {
		return "", argf("chemin hors de /work : %s", p)
	}
	return p, nil
}

// isText indique si data peut être renvoyée comme texte : UTF-8 valide, sans
// octet de contrôle autre que tabulation, saut de ligne, retour chariot,
// saut de page et échappement (journaux colorés).
func isText(data []byte) bool {
	if !utf8.Valid(data) {
		return false
	}
	for _, c := range data {
		if (c < 0x20 && c != '\t' && c != '\n' && c != '\r' && c != '\f' && c != 0x1b) || c == 0x7f {
			return false
		}
	}
	return true
}

func trunc(s string) string {
	if utf8.RuneCountInString(s) <= auditTrunc {
		return s
	}
	return string([]rune(s)[:auditTrunc]) + "…"
}

func decode(raw json.RawMessage, v any) error {
	if err := json.Unmarshal(raw, v); err != nil {
		return argf("arguments invalides : %v", err)
	}
	return nil
}

func execTool(c *toolCall, raw json.RawMessage) (any, *auditInfo, error) {
	var a struct {
		Command string `json:"command"`
		Cwd     string `json:"cwd"`
		Timeout int    `json:"timeout_seconds"`
		AsRoot  bool   `json:"as_root"`
	}
	if err := decode(raw, &a); err != nil {
		return nil, nil, err
	}
	rec := &auditInfo{args: map[string]any{"command": trunc(a.Command), "cwd": a.Cwd, "timeout_seconds": a.Timeout}}
	if a.AsRoot {
		rec.args["as_root"] = true
	}
	switch {
	case a.AsRoot && !c.inst.Root:
		return nil, rec, argf("accès root désactivé pour cette instance (un administrateur peut l'activer dans l'interface)")
	case strings.TrimSpace(a.Command) == "":
		return nil, rec, argf("command est obligatoire")
	case len(a.Command) > maxCommand:
		return nil, rec, argf("commande trop longue (%d octets au plus)", maxCommand)
	case a.Timeout < 0 || a.Timeout > maxTimeout:
		return nil, rec, argf("timeout_seconds entre 1 et %d", maxTimeout)
	}
	if a.Timeout == 0 {
		a.Timeout = 120
	}
	cwd := workDir
	if a.Cwd != "" {
		if strings.ContainsRune(a.Cwd, 0) {
			return nil, rec, argf("cwd invalide")
		}
		cwd = a.Cwd
		if !path.IsAbs(cwd) {
			cwd = path.Join(workDir, cwd)
		}
		cwd = path.Clean(cwd)
	}
	ctx, cancel := context.WithTimeout(c.ctx, time.Duration(a.Timeout+30)*time.Second)
	defer cancel()
	user := instances.User
	if a.AsRoot {
		user = instances.RootUser
	}
	start := time.Now()
	res, err := c.s.Runner.Exec(ctx, instances.ContainerName(c.inst.Name), docker.ExecOpts{
		Cmd:       []string{"timeout", "-k", "5", strconv.Itoa(a.Timeout), "bash", "-lc", a.Command},
		User:      user,
		WorkDir:   cwd,
		MaxOutput: c.s.maxOutput(),
	})
	if err != nil {
		return nil, rec, err
	}
	rec.exitCode = &res.ExitCode
	timedOut := (res.ExitCode == 124 || res.ExitCode == 137) && time.Since(start) >= time.Duration(a.Timeout)*time.Second-time.Second
	return map[string]any{
		"exit_code": res.ExitCode, "stdout": res.Stdout, "stderr": res.Stderr,
		"timed_out": timedOut, "truncated": res.Truncated,
	}, rec, nil
}

func readFile(c *toolCall, raw json.RawMessage) (any, *auditInfo, error) {
	var a struct {
		Path     string `json:"path"`
		MaxBytes int    `json:"max_bytes"`
	}
	if err := decode(raw, &a); err != nil {
		return nil, nil, err
	}
	rec := &auditInfo{args: map[string]any{"path": a.Path}}
	p, err := resolve(a.Path)
	if err != nil {
		return nil, rec, err
	}
	if a.MaxBytes < 0 || a.MaxBytes > maxFileBytes {
		return nil, rec, argf("max_bytes entre 1 et %d", maxFileBytes)
	}
	if a.MaxBytes == 0 {
		a.MaxBytes = 256 << 10
	}
	data, err := c.s.Runner.GetFile(c.ctx, instances.ContainerName(c.inst.Name), p, maxFileBytes)
	if err != nil {
		return nil, rec, err
	}
	size := len(data)
	truncated := false
	if size > a.MaxBytes {
		data, truncated = data[:a.MaxBytes], true
	}
	// Une coupe au milieu d'un caractère ne doit pas faire passer le texte pour binaire.
	for i := 0; truncated && i < 3 && len(data) > 0 && !utf8.Valid(data); i++ {
		data = data[:len(data)-1]
	}
	out := map[string]any{"path": p, "size": size, "truncated": truncated}
	if isText(data) {
		out["encoding"], out["content"] = "utf-8", string(data)
	} else {
		out["encoding"], out["content"] = "base64", base64.StdEncoding.EncodeToString(data)
	}
	return out, rec, nil
}

func writeFile(c *toolCall, raw json.RawMessage) (any, *auditInfo, error) {
	var a struct {
		Path       string `json:"path"`
		Content    string `json:"content"`
		Encoding   string `json:"encoding"`
		Mode       string `json:"mode"`
		CreateDirs *bool  `json:"create_dirs"`
		Overwrite  *bool  `json:"overwrite"`
	}
	if err := decode(raw, &a); err != nil {
		return nil, nil, err
	}
	rec := &auditInfo{args: map[string]any{"path": a.Path, "encoding": a.Encoding, "mode": a.Mode}}
	p, err := resolve(a.Path)
	if err != nil {
		return nil, rec, err
	}
	if p == workDir {
		return nil, rec, argf("path doit désigner un fichier")
	}
	var data []byte
	switch a.Encoding {
	case "", "utf-8":
		data = []byte(a.Content)
	case "base64":
		if data, err = base64.StdEncoding.DecodeString(a.Content); err != nil {
			return nil, rec, argf("content n'est pas du base64 valide")
		}
	default:
		return nil, rec, argf("encoding : utf-8 ou base64")
	}
	if len(data) > maxFileBytes {
		return nil, rec, argf("fichier trop volumineux (%d octets au plus)", maxFileBytes)
	}
	rec.args["bytes"] = len(data)
	mode := int64(0o644)
	if a.Mode != "" {
		if mode, err = strconv.ParseInt(a.Mode, 8, 32); err != nil || mode < 0 || mode > 0o777 {
			return nil, rec, argf("mode : octal entre 0 et 0777 (ex. 0644)")
		}
	}
	name := instances.ContainerName(c.inst.Name)
	if a.CreateDirs == nil || *a.CreateDirs {
		res, err := c.s.Runner.Exec(c.ctx, name, docker.ExecOpts{Cmd: []string{"mkdir", "-p", "--", path.Dir(p)}, User: instances.User})
		if err != nil {
			return nil, rec, err
		}
		if res.ExitCode != 0 {
			return nil, rec, argf("création des dossiers impossible : %s", strings.TrimSpace(res.Stderr))
		}
	}
	if a.Overwrite != nil && !*a.Overwrite {
		res, err := c.s.Runner.Exec(c.ctx, name, docker.ExecOpts{Cmd: []string{"test", "!", "-e", p}, User: instances.User})
		if err != nil {
			return nil, rec, err
		}
		if res.ExitCode != 0 {
			return nil, rec, argf("le fichier existe déjà (overwrite:true pour le remplacer) : %s", p)
		}
	}
	if err := c.s.Runner.PutFile(c.ctx, name, p, data, mode, instances.UID, instances.GID); err != nil {
		return nil, rec, err
	}
	return map[string]any{"path": p, "bytes": len(data)}, rec, nil
}

func listDir(c *toolCall, raw json.RawMessage) (any, *auditInfo, error) {
	var a struct {
		Path string `json:"path"`
	}
	if err := decode(raw, &a); err != nil {
		return nil, nil, err
	}
	rec := &auditInfo{args: map[string]any{"path": a.Path}}
	if a.Path == "" {
		a.Path = workDir
	}
	p, err := resolve(a.Path)
	if err != nil {
		return nil, rec, err
	}
	res, err := c.s.Runner.Exec(c.ctx, instances.ContainerName(c.inst.Name), docker.ExecOpts{
		Cmd:       []string{"find", p, "-mindepth", "1", "-maxdepth", "1", "-printf", `%y\t%s\t%T@\t%f\0`},
		User:      instances.User,
		MaxOutput: 4 << 20,
	})
	if err != nil {
		return nil, rec, err
	}
	if res.ExitCode != 0 {
		return nil, rec, argf("%s", strings.TrimSpace(res.Stderr))
	}
	type entry struct {
		Name     string `json:"name"`
		Type     string `json:"type"`
		Size     int64  `json:"size"`
		Modified string `json:"modified"`
	}
	entries := []entry{}
	for _, line := range strings.Split(res.Stdout, "\x00") {
		f := strings.SplitN(line, "\t", 4)
		if len(f) != 4 {
			continue
		}
		size, _ := strconv.ParseInt(f[1], 10, 64)
		sec, _ := strconv.ParseFloat(f[2], 64)
		typ := map[string]string{"f": "file", "d": "dir", "l": "symlink"}[f[0]]
		if typ == "" {
			typ = "other"
		}
		entries = append(entries, entry{Name: f[3], Type: typ, Size: size, Modified: time.Unix(int64(sec), 0).UTC().Format(time.RFC3339)})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	truncated := len(entries) > maxEntries
	if truncated {
		entries = entries[:maxEntries]
	}
	return map[string]any{"path": p, "entries": entries, "truncated": truncated}, rec, nil
}
