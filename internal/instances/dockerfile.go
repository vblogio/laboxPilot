package instances

import (
	"context"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/vLab-BZH/laboxpilot/internal/docker"
)

// Dockerfile équivalent d'une instance : un brouillon de Dockerfile autonome
// (sans contexte de build) qui reproduit à peu près l'image de l'instance,
// à partir de l'image amont de la distribution. Si le conteneur tourne, il est
// inspecté en agent, sans rien modifier : paquets ajoutés, comptes, services
// activés, fichiers modifiés (docker diff). Sinon, seule la configuration
// connue de laBoxPilot sert. Lecture seule : laBoxPilot ne s'en sert pas.

// DockerfileResult est le Dockerfile équivalent d'une instance.
type DockerfileResult struct {
	Dockerfile string `json:"dockerfile"`
	// Live : conteneur inspecté (démarré) ; sinon configuration seule.
	Live bool `json:"live"`
	// Notes : limites de ce brouillon, affichées au-dessus.
	Notes []string `json:"notes,omitempty"`
}

// Differ liste les modifications du système de fichiers d'un conteneur
// (docker diff) ; docker.Client le satisfait.
type Differ interface {
	Changes(ctx context.Context, name string) ([]docker.Change, error)
}

// UpstreamImages : image amont des images d'instances (ligne FROM de
// images/<distro>/Dockerfile), utilisée quand le conteneur est arrêté.
var UpstreamImages = map[string]string{"debian": "debian:trixie-slim", "ubuntu": "ubuntu:24.04"}

// DiffRoots : dossiers dont les fichiers modifiés sont relevés.
var DiffRoots = []string{"/etc", "/opt", "/usr/local", "/srv"}

// maxDiffPaths borne le nombre de chemins classés dans le conteneur.
const maxDiffPaths = 4000

// dfProbe lit, en agent, ce qu'il faut pour le Dockerfile (rien n'est modifié).
const dfProbe = `cat /etc/os-release 2>/dev/null || cat /usr/lib/os-release 2>/dev/null
echo "@@manual"
command -v apt-mark >/dev/null 2>&1 && apt-mark showmanual 2>/dev/null
echo "@@dpkg"
command -v dpkg-query >/dev/null 2>&1 && dpkg-query -W -f='${db:Status-Abbrev}|${Package}|${Priority}|${Version}\n' 2>/dev/null
echo "@@history"
[ -r /var/log/apt/history.log ] && echo "@present" && grep -E '^(Commandline|Install|Remove|Purge):' /var/log/apt/history.log
echo "@@wants"
for f in /etc/systemd/system/*.wants/*; do
  if [ -e "$f" ] || [ -L "$f" ]; then
    p=$(command -v dpkg >/dev/null 2>&1 && dpkg -S "systemd/system/${f##*/}" 2>/dev/null | head -n 1 | cut -d: -f1)
    echo "$f|$p"
  fi
done
echo "@@passwd"
cat /etc/passwd 2>/dev/null
echo "@@tools"
grep -q Draheim ` + SystemctlPath + ` 2>/dev/null && echo systemctl
[ -x ` + BootPath + ` ] && echo lbp-boot
true`

// dfClassify classe les chemins passés en arguments (en agent) : fichier de
// configuration d'un paquet modifié (M), fichier hors paquet (F), illisible
// (U), lien symbolique hors paquet vers un fichier hors paquet (L). Les
// fichiers de paquets intacts, les liens vers des fichiers de paquets (posés
// par leurs scripts d'installation) et les dossiers sont ignorés.
const dfClassify = `{ dpkg-query -W -f='${Conffiles}\n' 2>/dev/null | awk 'NF>=2{print "C " $2 " " $1}'
  cat /var/lib/dpkg/info/*.list 2>/dev/null | sed 's/^/P - /'
  for p in "$@"; do printf 'Q - %s\n' "$p"; done
} | awk '$1=="C"{p=$0; sub(/^C [^ ]+ /,"",p); c[p]=$2; next}
  $1=="P"{p=$0; sub(/^P - /,"",p); k[p]=1; next}
  $1=="Q"{p=$0; sub(/^Q - /,"",p); if (p in c) print "C " c[p] " " p; else if (p in k) print "P - " p; else print "F - " p}' |
while read -r kind sum p; do
  if [ -L "$p" ]; then
    # Lien vers un fichier de paquet : créé par le script du paquet (sites-enabled/default...).
    [ "$kind" = P ] || dpkg -S "$(readlink -f "$p")" >/dev/null 2>&1 || echo "L $p -> $(readlink "$p")"
  elif [ -d "$p" ]; then :
  elif [ "$kind" = C ]; then cur=$(md5sum <"$p" 2>/dev/null | cut -d' ' -f1); [ "$cur" = "$sum" ] || echo "M $p"
  elif [ "$kind" = F ]; then if [ -r "$p" ]; then echo "F $p"; else echo "U $p"; fi
  fi
done
true`

// dfNoise : fichiers générés (caches, comptes et leurs sauvegardes, verrous,
// /etc/shells tenu par add-shell des paquets), et
// dossiers gérés par les paquets ou repris ailleurs dans le Dockerfile.
var dfNoise = regexp.MustCompile(`^/etc/(ld\.so\.cache|\.pwd\.lock|(passwd|group|shadow|gshadow|subuid|subgid)-?|mtab|machine-id|hostname|hosts|resolv\.conf|shells)$` +
	`|^/etc/(alternatives|ssl/certs|rc[0-6S]\.d|systemd/system/[^/]+\.wants)/` +
	`|^` + regexp.QuoteMeta(BootPath) + `$`)

// dfInput : ce que le rendu utilise (fonction pure, testable).
type dfInput struct {
	Inst      Instance
	Labels    map[string]string // labels du conteneur (ceux de l'image compris)
	Live      bool
	Probe     string   // sortie de dfProbe
	Files     string   // sortie de dfClassify
	Deleted   []string // fichiers supprimés (docker diff, Kind 2)
	DiffError string
	Now       time.Time
}

// Dockerfile renvoie le Dockerfile équivalent de l'instance.
func (m *Manager) Dockerfile(ctx context.Context, name string) (DockerfileResult, error) {
	m.mu.Lock()
	if err := m.must(name); err != nil {
		m.mu.Unlock()
		return DockerfileResult{}, err
	}
	inst, run := *m.find(name), m.run
	m.mu.Unlock()
	cn := ContainerName(name)
	info, err := m.eng.Inspect(ctx, cn)
	if err != nil {
		return DockerfileResult{}, err
	}
	in := dfInput{Inst: inst, Labels: info.Labels, Now: m.now()}
	if info.Running && run != nil {
		res, err := run.Exec(ctx, cn, docker.ExecOpts{Cmd: []string{"/bin/sh", "-c", dfProbe}, User: User, MaxOutput: 2 << 20})
		if err != nil {
			return DockerfileResult{}, fmt.Errorf("inspection du conteneur : %w", err)
		}
		in.Live, in.Probe = true, res.Stdout
		if d, ok := run.(Differ); ok {
			paths, deleted, err := diffPaths(ctx, d, cn)
			in.Deleted = deleted
			if err != nil {
				in.DiffError = err.Error()
			} else if len(paths) > 0 {
				args := append([]string{"/bin/sh", "-c", dfClassify, "sh"}, paths...)
				r, err := run.Exec(ctx, cn, docker.ExecOpts{Cmd: args, User: User, MaxOutput: 2 << 20})
				if err != nil {
					in.DiffError = err.Error()
				} else {
					in.Files = r.Stdout
				}
			}
		} else {
			in.DiffError = "docker diff indisponible"
		}
	}
	return renderDockerfile(in), nil
}

// diffPaths renvoie les chemins ajoutés ou modifiés sous DiffRoots (hors
// bruit) et les fichiers supprimés.
func diffPaths(ctx context.Context, d Differ, cn string) (paths, deleted []string, err error) {
	ch, err := d.Changes(ctx, cn)
	if err != nil {
		return nil, nil, err
	}
	for _, c := range ch {
		if !underRoots(c.Path) || dfNoise.MatchString(c.Path) {
			continue
		}
		if c.Kind == 2 {
			deleted = append(deleted, c.Path)
		} else if len(paths) < maxDiffPaths {
			paths = append(paths, c.Path)
		}
	}
	sort.Strings(paths)
	sort.Strings(deleted)
	return paths, deleted, nil
}

func underRoots(p string) bool {
	for _, r := range DiffRoots {
		if strings.HasPrefix(p, r+"/") {
			return true
		}
	}
	return false
}

// sections découpe la sortie de dfProbe : "os" puis les blocs @@nom.
func sections(out string) map[string][]string {
	s := map[string][]string{}
	cur := "os"
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "@@") {
			cur = strings.TrimPrefix(l, "@@")
			continue
		}
		if strings.TrimSpace(l) != "" {
			s[cur] = append(s[cur], l)
		}
	}
	return s
}

// aptEntry : une commande apt de /var/log/apt/history.log.
type aptEntry struct {
	cmd      string
	explicit []string // paquets installés explicitement (sans « automatic »)
	all      []string // tous les paquets installés, dépendances comprises
}

var aptPkg = regexp.MustCompile(`([a-z0-9][a-z0-9.+-]*)(?::[a-z0-9]+)? \(([^)]*)\)`)

func parseHistory(lines []string) []aptEntry {
	var out []aptEntry
	for _, l := range lines {
		k, v, _ := strings.Cut(l, ": ")
		switch k {
		case "Commandline":
			out = append(out, aptEntry{cmd: v})
		case "Install":
			if len(out) == 0 || len(out[len(out)-1].all) > 0 {
				out = append(out, aptEntry{})
			}
			e := &out[len(out)-1]
			for _, m := range aptPkg.FindAllStringSubmatch(v, -1) {
				e.all = append(e.all, m[1])
				if !strings.Contains(m[2], "automatic") {
					e.explicit = append(e.explicit, m[1])
				}
			}
		}
	}
	return out
}

// osInfo : distribution détectée (ou déduite de l'instance).
type osInfo struct {
	id, version, codename, pretty, family string
}

func detectOS(lines []string, distro string) osInfo {
	r := osRelease(strings.Join(lines, "\n"))
	o := osInfo{id: r["ID"], version: r["VERSION_ID"], codename: r["VERSION_CODENAME"], pretty: r["PRETTY_NAME"]}
	if o.id == "" {
		o.id = distro
	}
	like := " " + o.id + " " + r["ID_LIKE"] + " "
	in := func(s string) bool { return strings.Contains(like, " "+s+" ") }
	switch {
	case in("debian") || in("ubuntu"):
		o.family = "debian"
	case in("fedora") || in("rhel") || in("centos"):
		o.family = "rhel"
	case in("suse") || strings.HasPrefix(o.id, "opensuse"):
		o.family = "suse"
	case in("arch"):
		o.family = "arch"
	}
	return o
}

// fromImage : image amont pour la ligne FROM ; ok faux si devinée.
func fromImage(o osInfo, live bool, distro string) (string, bool) {
	if !live {
		img, ok := UpstreamImages[distro]
		return img, ok
	}
	switch o.id {
	case "debian":
		if o.codename != "" {
			return "debian:" + o.codename + "-slim", true
		}
	case "ubuntu":
		if o.version != "" {
			return "ubuntu:" + o.version, true
		}
	}
	if o.id != "" && o.version != "" {
		return o.id + ":" + o.version, false
	}
	img, ok := UpstreamImages[distro]
	return img, ok
}

// installCmd : installation de paquets selon la famille.
func installCmd(family string, pkgs []string) string {
	list := " \\\n      " + strings.Join(pkgs, " ")
	switch family {
	case "debian":
		return "RUN apt-get update \\\n && apt-get install -y --no-install-recommends" + list + " \\\n && rm -rf /var/lib/apt/lists/*"
	case "rhel":
		return "RUN dnf install -y" + list + " \\\n && dnf clean all"
	case "suse":
		return "RUN zypper --non-interactive install" + list + " \\\n && zypper clean -a"
	case "arch":
		return "RUN pacman -Sy --noconfirm" + list + " \\\n && pacman -Scc --noconfirm"
	}
	return "# RUN <gestionnaire de paquets> install" + strings.ReplaceAll(list, "\n", "\n#")
}

// wrap coupe une liste de mots en lignes de commentaire.
func wrap(prefix string, words []string, width int) []string {
	var out []string
	cur := prefix
	for _, w := range words {
		if len(cur)+len(w)+1 > width && cur != prefix {
			out = append(out, cur)
			cur = prefix
		}
		if cur == prefix {
			cur += w
		} else {
			cur += " " + w
		}
	}
	if cur != prefix {
		out = append(out, cur)
	}
	return out
}

func renderDockerfile(in dfInput) DockerfileResult {
	i := in.Inst
	sec := sections(in.Probe)
	o := detectOS(sec["os"], i.Distro)
	if !in.Live && (i.Distro == "debian" || i.Distro == "ubuntu") {
		o.family = "debian"
	}
	res := DockerfileResult{Live: in.Live}
	note := func(format string, a ...any) { res.Notes = append(res.Notes, fmt.Sprintf(format, a...)) }
	var b strings.Builder
	w := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }

	tools := sec["tools"]
	hasSystemctl := in.Labels[SystemctlLabel] != "" || slices.Contains(tools, "systemctl")
	base := strings.Fields(in.Labels[PackagesLabel])
	baseSet := map[string]bool{}
	for _, p := range base {
		baseSet[p] = true
	}

	// Paquets installés (dpkg) : priorité et version.
	installed := map[string][2]string{}
	for _, l := range sec["dpkg"] {
		f := strings.Split(l, "|")
		if len(f) == 4 && strings.HasPrefix(f[0], "ii") {
			installed[f[1]] = [2]string{f[2], f[3]}
		}
	}
	// Paquets ajoutés : installés à la main, hors image laBoxPilot ; avec
	// l'historique apt, seulement ceux qui y ont été demandés explicitement.
	hist := parseHistory(sec["history"])
	hasHist := len(sec["history"]) > 0 && sec["history"][0] == "@present"
	explicit := map[string]bool{}
	userPkgs := map[string]bool{} // installés par les commandes apt de l'instance, dépendances comprises
	var cmds []string
	for _, e := range hist {
		user := false
		for _, p := range e.explicit {
			explicit[p] = true
			if !baseSet[p] {
				user = true
			}
		}
		if !user {
			continue
		}
		for _, p := range e.all {
			userPkgs[p] = true
		}
		if e.cmd != "" {
			cmds = append(cmds, e.cmd)
		}
	}
	var added []string
	for _, p := range sec["manual"] {
		p = strings.TrimSpace(p)
		if p == "" || baseSet[p] || (hasSystemctl && p == "python3") {
			continue
		}
		if hasHist {
			if !explicit[p] {
				continue
			}
		} else if pr := installed[p][0]; pr == "required" || pr == "important" || strings.HasPrefix(p, "lib") {
			continue
		}
		added = append(added, p)
	}
	sort.Strings(added)
	var removed []string
	if len(installed) > 0 {
		for _, p := range base {
			if _, ok := installed[p]; !ok {
				removed = append(removed, p)
			}
		}
	}

	// En-tête.
	w("# syntax=docker/dockerfile:1")
	w("# laBoxPilot : Dockerfile équivalent de l'instance %s (généré le %s, brouillon à relire)", i.Name, in.Now.Format("2006-01-02 15:04"))
	if in.Live {
		src := "conteneur démarré inspecté"
		if o.pretty != "" {
			src += " (" + o.pretty + ")"
		}
		w("# Source : %s : paquets ajoutés, comptes, services activés, fichiers modifiés.", src)
	} else {
		w("# Source : configuration laBoxPilot seule (instance arrêtée) : démarrer l'instance pour")
		w("# relever les paquets ajoutés, les comptes, les services activés et les fichiers modifiés.")
		note("Instance arrêtée : configuration seule. Démarrer l'instance pour relever les paquets ajoutés, les services activés et les fichiers modifiés.")
	}
	w("# Autonome (aucun contexte) : docker build -t %s - < Dockerfile", "lbp-"+i.Name)
	w("# Ressources, capacités, réseaux, volumes et ports publiés : voir le Compose de l'instance.")
	if strings.HasPrefix(i.Image, "laboxpilot-snap/") {
		w("# Instance créée depuis le snapshot %s.", i.Image)
	}
	from, sure := fromImage(o, in.Live, i.Distro)
	if from == "" {
		from = "<image de base>"
	}
	w("FROM %s", from)
	if !sure {
		w("# Image amont devinée (%s) : à vérifier.", o.id)
		note("Image amont devinée (%s) : à vérifier.", from)
	}
	w("")
	if o.family == "debian" {
		w("ENV DEBIAN_FRONTEND=noninteractive LANG=C.UTF-8")
	} else {
		w("ENV LANG=C.UTF-8")
	}
	w("")

	// Paquets de l'image laBoxPilot.
	pkgs := slices.Clone(base)
	if hasSystemctl && !slices.Contains(pkgs, "python3") {
		pkgs = append(pkgs, "python3") // requis par systemctl
	}
	if len(pkgs) > 0 {
		w("# Paquets de l'image laBoxPilot (label %s)%s.", PackagesLabel, map[bool]string{true: " et python3 (systemctl)", false: ""}[len(pkgs) > len(base)])
		w("%s", installCmd(o.family, pkgs))
		if len(removed) > 0 {
			w("# Retirés depuis dans l'instance : %s", strings.Join(removed, " "))
		}
		w("")
	}

	// systemctl de remplacement et lbp-boot.
	if hasSystemctl {
		w("# systemctl de remplacement (docker-systemctl-replacement, Guido U. Draheim, EUPL-1.2),")
		w("# version figée et vérifiée, et lbp-boot (démarre les services activés quand l'instance tourne en root).")
		switch o.family {
		case "debian":
			w("RUN dpkg-divert --local --rename --divert /usr/bin/systemctl.systemd --add %s \\", SystemctlPath)
		default:
			w("RUN if [ -e %s ]; then mv %s /usr/bin/systemctl.systemd; fi \\", SystemctlPath, SystemctlPath)
		}
		w(" && mkdir -p /etc/systemd/system/multi-user.target.wants /usr/local/sbin")
		w("ADD --chmod=755 --checksum=sha256:%s \\", SystemctlSHA256)
		w("    %s \\", SystemctlURL)
		w("    %s", SystemctlPath)
		w(`COPY --chmod=755 <<"LBP_BOOT" %s`, BootPath)
		b.WriteString(strings.TrimRight(string(lbpBoot), "\n") + "\n")
		w("LBP_BOOT")
		w("")
	}

	// Utilisateur agent et /work.
	w("# Utilisateur non-root « agent » (uid %d) et dossier de travail %s.", UID, WorkPath)
	if o.id == "ubuntu" {
		w("RUN (userdel -r ubuntu 2>/dev/null || true) \\")
		w(" && useradd --create-home --uid %d --shell /bin/bash %s \\", UID, User)
	} else {
		w("RUN useradd --create-home --uid %d --shell /bin/bash %s \\", UID, User)
	}
	w(" && mkdir -p %s && chown %s:%s %s", WorkPath, User, User, WorkPath)
	w("")

	if in.Live {
		// Paquets ajoutés dans l'instance.
		switch {
		case o.family != "debian":
			w("# Paquets ajoutés : relevé disponible pour Debian et Ubuntu seulement.")
			note("Paquets ajoutés : relevé disponible pour Debian et Ubuntu seulement.")
			w("")
		case len(added) > 0:
			w("# Paquets ajoutés dans l'instance (apt-mark showmanual%s).", map[bool]string{true: ", historique apt", false: ""}[hasHist])
			for _, c := range cmds {
				w("#   historique : %s", c)
			}
			var vers []string
			for _, p := range added {
				if v := installed[p][1]; v != "" {
					vers = append(vers, p+"="+v)
				}
			}
			for _, l := range wrap("#   versions observées : ", vers, 100) {
				w("%s", l)
			}
			w("%s", installCmd(o.family, added))
			w("")
		default:
			w("# Aucun paquet ajouté dans l'instance.")
			w("")
		}
		if !hasHist && o.family == "debian" && len(added) > 0 {
			note("Historique apt absent : paquets ajoutés déduits de apt-mark showmanual, à vérifier.")
		}

		// Comptes créés dans l'instance (uid 1000 à 59999, hors agent).
		var users []string
		for _, l := range sec["passwd"] {
			f := strings.Split(l, ":")
			if len(f) < 7 || f[0] == User {
				continue
			}
			uid, err := strconv.Atoi(f[2])
			if err != nil || uid < 1000 || uid >= 60000 {
				continue
			}
			users = append(users, fmt.Sprintf("useradd --create-home --uid %d --shell %s %s", uid, f[6], f[0]))
		}
		if len(users) > 0 {
			w("# Comptes créés dans l'instance.")
			w("RUN %s", strings.Join(users, " \\\n && "))
			w("")
		}

		// Services activés dans l'instance : unités hors paquet (écrites à la
		// main) ou venant des paquets ajoutés ; celles de l'image d'origine
		// (apt-daily.timer...) sont écartées.
		addedSet := map[string]bool{}
		for _, p := range added {
			addedSet[p] = true
		}
		var units, manual []string
		for _, l := range sec["wants"] {
			f, pkg, _ := strings.Cut(l, "|")
			if pkg != "" && !addedSet[pkg] {
				if hasHist && !userPkgs[pkg] {
					continue
				}
				if pr := installed[pkg][0]; !hasHist && (pr == "required" || pr == "important" || pr == "") {
					continue
				}
			}
			u := path.Base(f)
			if !strings.HasSuffix(u, ".service") && !strings.HasSuffix(u, ".socket") && !strings.HasSuffix(u, ".timer") {
				continue
			}
			if pkg == "" {
				// Unit file hors paquet : son COPY est en commentaire plus bas.
				if !slices.Contains(manual, u) {
					manual = append(manual, u)
				}
			} else if !slices.Contains(units, u) {
				units = append(units, u)
			}
		}
		sort.Strings(units)
		sort.Strings(manual)
		if len(units)+len(manual) > 0 {
			if !hasSystemctl {
				w("# Services activés, sans systemctl de remplacement dans l'image : %s", strings.Join(append(units, manual...), " "))
			} else {
				w("# Services activés dans l'instance.")
				if len(units) > 0 {
					w("# (souvent déjà fait par l'installation du paquet)")
					w("RUN systemctl enable %s", strings.Join(units, " "))
				}
				if len(manual) > 0 {
					w("# Unit files écrits à la main : à activer après leur COPY (ci-dessous).")
					w("# RUN systemctl enable %s", strings.Join(manual, " "))
				}
			}
			w("")
		}

		// Fichiers modifiés (en commentaires, v1).
		writeFiles(w, in, note)
	}

	// Labels, utilisateur et commande.
	labels := map[string]string{}
	all := slices.Clone(pkgs)
	if hasSystemctl {
		all = slices.DeleteFunc(all, func(p string) bool { return p == "python3" && !baseSet[p] })
	}
	all = append(all, added...)
	if len(all) > 0 {
		labels[PackagesLabel] = strings.Join(all, " ")
	}
	if hasSystemctl {
		labels[SystemctlLabel] = SystemctlName
	}
	if len(labels) > 0 {
		var parts []string
		for _, k := range slices.Sorted(maps.Keys(labels)) {
			parts = append(parts, fmt.Sprintf("%s=%q", k, labels[k]))
		}
		w("LABEL %s", strings.Join(parts, " \\\n      "))
		w("")
	}
	if len(i.Ports) > 0 {
		var ex []string
		for _, p := range i.Ports {
			e := strconv.Itoa(p.Container)
			if p.Proto != "" && p.Proto != "tcp" {
				e += "/" + p.Proto
			}
			if !slices.Contains(ex, e) {
				ex = append(ex, e)
			}
		}
		w("# Ports publiés de l'instance (la publication vers l'hôte reste dans le Compose).")
		w("EXPOSE %s", strings.Join(ex, " "))
	}
	if i.Services() {
		w("# Services au démarrage : lbp-boot en root (lancer avec --init, comme le Compose).")
		w("USER %s", RootUser)
		w("WORKDIR %s", WorkPath)
		w(`CMD ["%s"]`, BootPath)
	} else {
		w("USER %s", User)
		w("WORKDIR %s", WorkPath)
		w(`CMD ["sleep", "infinity"]`)
	}
	res.Dockerfile = b.String()
	return res
}

// writeFiles écrit les fichiers modifiés relevés par docker diff, en
// commentaires : un dossier qui en compte beaucoup est résumé en une ligne.
func writeFiles(w func(string, ...any), in dfInput, note func(string, ...any)) {
	if in.DiffError != "" {
		w("# Fichiers modifiés : relevé impossible (%s).", in.DiffError)
		w("")
		note("Fichiers modifiés : relevé impossible (%s).", in.DiffError)
		return
	}
	type entry struct{ kind, path, extra string }
	var files []entry
	for _, l := range strings.Split(in.Files, "\n") {
		k, rest, ok := strings.Cut(strings.TrimSpace(l), " ")
		if !ok {
			continue
		}
		e := entry{kind: k, path: rest}
		if k == "L" {
			e.path, e.extra, _ = strings.Cut(rest, " -> ")
		}
		files = append(files, e)
	}
	if len(files) == 0 && len(in.Deleted) == 0 {
		w("# Aucun fichier modifié hors paquets sous %s.", strings.Join(DiffRoots, " "))
		w("")
		return
	}
	w("# Fichiers modifiés hors paquets (docker diff sous %s), à copier", strings.Join(DiffRoots, " "))
	w("# dans un contexte de build pour activer les COPY (docker cp %s:<chemin> .) :", ContainerName(in.Inst.Name))
	// Regroupement par dossier (parent, 4 niveaux au plus) au-delà de 10 fichiers.
	group := func(p string) string {
		parts := strings.Split(strings.TrimPrefix(path.Dir(p), "/"), "/")
		if len(parts) < 2 {
			return "" // fichiers directement sous /etc, /opt... : jamais regroupés
		}
		return "/" + strings.Join(parts[:min(len(parts), 4)], "/")
	}
	count := map[string]int{}
	for _, f := range files {
		if g := group(f.path); g != "" && f.kind != "L" {
			count[g]++
		}
	}
	done := map[string]bool{}
	for _, f := range files {
		rel := strings.TrimPrefix(f.path, "/")
		switch {
		case f.kind == "L":
			w("# RUN ln -sfn %s %s", f.extra, f.path)
		case count[group(f.path)] > 10:
			g := group(f.path)
			if !done[g] {
				done[g] = true
				w("# COPY %s/ %s/    (%d fichiers)", strings.TrimPrefix(g, "/"), g, count[g])
			}
		case f.kind == "M":
			w("# COPY %s %s    (configuration de paquet modifiée)", rel, f.path)
		case f.kind == "U":
			w("# COPY %s %s    (illisible en agent)", rel, f.path)
		default:
			w("# COPY %s %s", rel, f.path)
		}
	}
	if len(in.Deleted) > 0 {
		for _, l := range wrap("# RUN rm -rf ", in.Deleted, 100) {
			w("%s", l)
		}
	}
	w("")
}
