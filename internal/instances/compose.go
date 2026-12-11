package instances

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/vLab-BZH/laboxpilot/internal/docker"
)

// plainYAML : scalaires écrits sans guillemets (le reste passe en chaîne JSON,
// qui est aussi du YAML valide).
var plainYAML = regexp.MustCompile(`^[A-Za-z_/]([A-Za-z0-9_./:=-]*[A-Za-z0-9_./=-])?$`)

// yamlReserved : mots que YAML interpréterait (booléens, nul).
var yamlReserved = map[string]bool{"true": true, "false": true, "yes": true, "no": true, "on": true, "off": true, "null": true, "y": true, "n": true}

func yq(s string) string {
	if plainYAML.MatchString(s) && !yamlReserved[strings.ToLower(s)] {
		return s
	}
	// Chaîne YAML entre guillemets doubles (syntaxe compatible JSON), sans
	// l'échappement HTML de json.Marshal (& < > restent lisibles).
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return strings.TrimSuffix(b.String(), "\n")
}

func yflow(l []string) string {
	q := make([]string, len(l))
	for k, s := range l {
		q[k] = yq(s)
	}
	return "[" + strings.Join(q, ", ") + "]"
}

// Compose rend la configuration de l'instance sous la forme d'un fichier
// docker compose équivalent, déduit de la même description que le conteneur
// réellement créé (spec) : image, limites, capacités, options de sécurité,
// utilisateur, volume, réseaux et ports. Lecture seule : laBoxPilot ne
// l'utilise pas pour créer l'instance.
func (i Instance) Compose() string { return i.ComposeNet(nil) }

// ComposeNet est Compose avec l'accès Internet des réseaux (nom → autorisé) :
// un réseau sans accès est marqué internal. internet nil : non précisé.
func (i Instance) ComposeNet(internet map[string]bool) string {
	s := spec(&i)
	var b strings.Builder
	w := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	w("# laBoxPilot : instance %s (généré, lecture seule)", yq(i.Name))
	w("services:")
	w("  %s:", yq(i.Name))
	w("    image: %s", yq(s.Image))
	w("    container_name: %s", yq(ContainerName(i.Name)))
	w("    hostname: %s", yq(s.Hostname))
	if s.User == RootUser {
		w("    user: %s  # lbp-boot : services activés (systemctl) ; consoles et MCP en agent sauf root", yq(s.User))
	} else {
		w("    user: %s  # uid %d", yq(s.User), UID)
	}
	w("    working_dir: %s", yq(WorkPath))
	w("    command: %s", yflow(s.Cmd))
	w("    init: true")
	w("    restart: %s", yq(docker.RestartPolicy))
	if len(s.Env) > 0 {
		w("    environment:")
		for _, e := range s.Env {
			w("      - %s", yq(e))
		}
	}
	w("    deploy:")
	w("      resources:")
	w("        limits:  # modifiables à chaud (docker update)")
	w("          memory: %dM", s.MemoryBytes>>20)
	w("          cpus: %g", float64(s.NanoCPUs)/1e9)
	w("          pids: %d", s.PidsLimit)
	w("    memswap_limit: %dm  # swap = mémoire (docker run --memory sans --memory-swap)", 2*s.MemoryBytes>>20)
	w("    cap_drop: %s", yflow(docker.CapDrop))
	if len(s.CapAdd) > 0 {
		why := []string{}
		if i.RootCaps {
			why = append(why, "accès root (apt)")
		}
		if i.Forward {
			why = append(why, "routage IP (NET_ADMIN, NET_RAW)")
		}
		w("    cap_add: %s  # %s", yflow(s.CapAdd), strings.Join(why, " ; "))
	}
	if len(s.Sysctls) > 0 {
		w("    sysctls:  # routage IP autorisé")
		for _, k := range slices.Sorted(maps.Keys(s.Sysctls)) {
			w("      %s: %s", k, yq(s.Sysctls[k]))
		}
	}
	w("    security_opt:")
	for _, o := range docker.SecurityOpt {
		w("      - %s", yq(o))
	}
	wm := i.WorkMount()
	w("    volumes:")
	if wm.Type == "bind" {
		w("      - %s  # dossier de l'hôte", yq(wm.Source+":"+WorkPath))
	} else {
		w("      - work:%s", WorkPath)
	}
	nv := 0
	for _, mt := range i.Mounts {
		ro := ""
		if mt.ReadOnly {
			ro = ":ro"
		}
		if mt.Type == "bind" {
			w("      - %s  # dossier de l'hôte", yq(mt.String()))
		} else {
			nv++
			w("      - %s", yq(fmt.Sprintf("vol%d:%s%s", nv, mt.Target, ro)))
		}
	}
	w("    networks:")
	w("      - net")
	for k := range i.Networks {
		w("      - extra%d", k+1)
	}
	if len(i.Ports) > 0 {
		w("    ports:")
		for _, p := range i.Ports {
			w("      - %s", yq(p.String()))
		}
	}
	keys := make([]string, 0, len(s.Labels))
	for k := range s.Labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	w("    labels:")
	for _, k := range keys {
		w("      %s: %s", yq(k), yq(s.Labels[k]))
	}
	w("    logging:")
	w("      driver: %s", yq(docker.LogDriver))
	w("      options: {max-size: %s, max-file: %s}", yq(docker.LogMaxSize), yq(docker.LogMaxFile))
	if wm.Type != "bind" || nv > 0 {
		w("volumes:")
	}
	if wm.Type != "bind" {
		w("  work:")
		w("    name: %s", yq(wm.Source))
		if wm.Reused {
			w("    external: true  # volume repris")
		}
	}
	nv = 0
	for _, mt := range i.Mounts {
		if mt.Type == "volume" {
			nv++
			w("  vol%d:", nv)
			w("    name: %s  # volume supplémentaire", yq(mt.Source))
		}
	}
	w("networks:")
	w("  net:")
	w("    name: %s", yq(NetworkName(i.Name)))
	w("    driver: bridge")
	if allowed, ok := internet[NetworkName(i.Name)]; ok && !allowed {
		w("    internal: true  # accès Internet interdit")
	}
	for k, n := range i.Networks {
		w("  extra%d:", k+1)
		w("    name: %s", yq(n))
		note := ""
		if allowed, ok := internet[n]; ok {
			note = map[bool]string{true: ", accès Internet autorisé", false: ", interne (accès Internet interdit)"}[allowed]
		}
		w("    external: true  # réseau supplémentaire géré par laBoxPilot%s", note)
	}
	return b.String()
}
