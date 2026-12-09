#!/usr/bin/env bash
# Test de bout en bout de laBoxPilot avec un vrai Docker.
#
#   bash scripts/smoke.sh            # lance tout, nettoie à la fin
#   KEEP=1 bash scripts/smoke.sh     # laisse la pile et les instances en place
#
# Travaille sur une copie dans $WORK (Docker Desktop refuse parfois les bind mounts
# sous ~/Documents) et n'utilise que ses propres noms : instances « smoke » et
# « ubu », projet compose « laboxpilot », port $PORT. Le jeton créé n'est jamais affiché.

SRC="$(cd "$(dirname "$0")/.." && pwd)"
WORK="${WORK:-$HOME/laboxpilot-smoke}"
PORT="${PORT:-8091}"
URL="http://localhost:$PORT"
PASS=0
FAIL=0

say() { printf '\n== %s\n' "$*"; }
ok() { PASS=$((PASS + 1)); printf '  ok   %s\n' "$1"; }
ko() { FAIL=$((FAIL + 1)); printf '  FAIL %s\n       attendu : %s\n       obtenu  : %s\n' "$1" "$2" "$3"; }

# expect <description> <sous-chaîne attendue> <valeur obtenue>
expect() {
  case "$3" in
    *"$2"*) ok "$1" ;;
    *) ko "$1" "$2" "$(printf '%s' "$3" | head -c 300)" ;;
  esac
}

lbp() { (cd "$WORK" && docker compose exec -T laboxpilot /laboxpilot "$@"); }

rpc() { # méthode, params JSON, instance
  curl -s -m 90 -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
    -d "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"$1\",\"params\":$2}" "$URL/mcp/${3:-smoke}"
}
tool() { rpc tools/call "{\"name\":\"$1\",\"arguments\":$2}" "${3:-smoke}"; }

# pick <chemin.pointé> : extrait un champ du résultat JSON-RPC lu sur l'entrée standard
pick() {
  python3 -c '
import json, sys
d = json.load(sys.stdin)
r = d.get("result", d)
for k in sys.argv[1].split("."):
    if isinstance(r, list):
        r = r[int(k)]
    elif isinstance(r, dict):
        r = r.get(k)
    else:
        r = None
print(r)
' "$1" 2>&1
}

# purge supprime tout ce que ce script a créé : instances, pile, réseaux, volumes, copie.
purge() {
  if [ -f "$WORK/.laboxpilot-smoke" ]; then
    (cd "$WORK" && docker compose exec -T laboxpilot /laboxpilot instance rm smoke --purge >/dev/null 2>&1
     docker compose exec -T laboxpilot /laboxpilot instance rm ubu --purge >/dev/null 2>&1
     docker compose --profile images down -v >/dev/null 2>&1)
  fi
  docker rm -f laboxpilot-smoke laboxpilot-ubu >/dev/null 2>&1
  docker network rm laboxpilot-smoke laboxpilot-ubu >/dev/null 2>&1
  docker volume rm laboxpilot-smoke-work laboxpilot-ubu-work >/dev/null 2>&1
  if [ -f "$WORK/.laboxpilot-smoke" ]; then rm -rf "$WORK"; fi
}

cleanup() {
  if [ "${KEEP:-0}" = 1 ]; then
    say "KEEP=1 : pile laissée en place ($WORK, $URL) ; « bash scripts/smoke.sh clean » pour tout supprimer"
    return
  fi
  say "Nettoyage"
  purge
  echo "  fait (les images construites sont conservées)"
}

if [ "${1:-}" = clean ]; then
  if [ -d "$WORK" ] && [ ! -f "$WORK/.laboxpilot-smoke" ]; then echo "$WORK n'est pas à nous : arrêt"; exit 1; fi
  purge; echo "pile de test supprimée (les images construites sont conservées)"; exit 0
fi
trap cleanup EXIT

say "Prérequis"
docker info >/dev/null 2>&1 && ok "Docker répond" || { ko "Docker répond" "docker info" "échec"; exit 1; }
docker compose version >/dev/null 2>&1 && ok "docker compose présent" || { ko "docker compose" "présent" "absent"; exit 1; }
if [ -d "$WORK" ] && [ ! -f "$WORK/.laboxpilot-smoke" ]; then
  echo "  $WORK existe et n'est pas à nous : arrêt"; trap - EXIT; exit 1
fi
purge # reste d'un essai précédent (KEEP=1)

say "Copie du projet et configuration"
mkdir -p "$WORK/data" && touch "$WORK/.laboxpilot-smoke"
rsync -a --exclude data --exclude .git --exclude .laboxpilot-smoke "$SRC/" "$WORK/" || { ko "copie" "rsync" "échec"; exit 1; }
chmod 777 "$WORK/data"
ADMIN_PW="pw-$(openssl rand -hex 12)" # compte de test de l'interface, jamais affiché
cat > "$WORK/.env" <<EOF
PUBLIC_URL=$URL
LABOXPILOT_PORT=$PORT
COMPOSE_FILE=docker-compose.yml:docker-compose.local.yml
ADMIN_USER=smokeadmin
ADMIN_PASSWORD=$ADMIN_PW
EOF
chmod 600 "$WORK/.env"
ok "projet copié dans $WORK"

say "Construction des images (instances debian et ubuntu)"
(cd "$WORK" && docker compose --profile images build image-debian image-ubuntu) >"$WORK/build-images.log" 2>&1 \
  && ok "images d'instances construites" || { ko "images d'instances" "build réussi" "$(tail -5 "$WORK/build-images.log")"; exit 1; }

say "Démarrage de la pile"
(cd "$WORK" && docker compose up -d --build) >"$WORK/up.log" 2>&1 \
  && ok "docker compose up" || { ko "docker compose up" "démarré" "$(tail -8 "$WORK/up.log")"; exit 1; }
for i in $(seq 1 40); do
  [ "$(curl -s -m 2 "$URL/healthz")" = "ok" ] && break
  sleep 1
done
expect "healthz répond" "ok" "$(curl -s -m 3 "$URL/healthz")"
sleep 6
expect "le conteneur est « healthy »" "healthy" "$(docker inspect --format '{{.State.Health.Status}}' "$(cd "$WORK" && docker compose ps -q laboxpilot)" 2>&1)"
expect "le serveur joint Docker via le proxy" "Docker" "$(cd "$WORK" && docker compose logs laboxpilot 2>&1 | grep -c 'injoignable' | sed 's/^0$/Docker joignable/')"

say "Instances"
expect "création de l'instance smoke (debian)" "créée et démarrée" "$(lbp instance create smoke --distro debian 2>&1)"
expect "création de l'instance ubu (ubuntu, 512 Mo)" "créée et démarrée" "$(lbp instance create ubu --distro ubuntu --memory 512 --cpus 1 2>&1)"
LIST="$(lbp instance list 2>&1)"
expect "instance list : smoke en cours" "smoke  running" "$LIST"
expect "instance list : ubu en cours" "ubu    running" "$LIST"
expect "doublon refusé" "porte déjà ce nom" "$(lbp instance create smoke 2>&1)"
expect "distribution inconnue refusée" "inconnue" "$(lbp instance create x --distro arch 2>&1)"

say "Durcissement du conteneur smoke"
INSPECT="$(docker inspect laboxpilot-smoke 2>&1)"
insp() { printf '%s' "$INSPECT" | python3 -c "
import json, sys
d = json.load(sys.stdin)[0]
h = d['HostConfig']
print({'caps': h['CapDrop'], 'sec': h['SecurityOpt'], 'priv': h['Privileged'], 'mem': h['Memory'], 'pids': h['PidsLimit'], 'cpu': h['NanoCpus'], 'restart': h['RestartPolicy']['Name'], 'init': h['Init'], 'user': d['Config']['User'], 'net': h['NetworkMode'], 'hostpid': h['PidMode'] or 'ok', 'binds': h['Binds']})
" 2>&1; }
H="$(insp)"
expect "toutes les capacités retirées" "'caps': ['ALL']" "$H"
expect "no-new-privileges" "no-new-privileges:true" "$H"
expect "pas privilégié" "'priv': False" "$H"
expect "mémoire limitée à 2 Go" "'mem': 2147483648" "$H"
expect "processus limités à 512" "'pids': 512" "$H"
expect "redémarrage avec l'hôte" "'restart': 'unless-stopped'" "$H"
expect "init activé" "'init': True" "$H"
expect "utilisateur agent" "'user': 'agent'" "$H"
expect "réseau dédié" "'net': 'laboxpilot-smoke'" "$H"
expect "seul volume : /work" "laboxpilot-smoke-work:/work" "$H"

say "Jeton"
OUT="$(lbp token create --name smoke --instance smoke,ubu --ttl 1h 2>&1)"
TOKEN="$(printf '%s' "$OUT" | grep -o 'lbp_[A-Za-z0-9_-]*' | head -1)"
[ -n "$TOKEN" ] && ok "jeton créé (non affiché)" || ko "jeton créé" "lbp_..." "$OUT"
OTHER="$(lbp token create --name autre --instance autre --ttl 1h 2>&1 | grep -o 'lbp_[A-Za-z0-9_-]*' | head -1)"
expect "token list sans secret" "smoke" "$(lbp token list 2>&1)"

say "Accès MCP : authentification"
expect "sans jeton : 401" "401" "$(curl -s -m 10 -o /dev/null -w '%{http_code}' -d '{}' "$URL/mcp/smoke")"
expect "faux jeton : 401" "401" "$(curl -s -m 10 -o /dev/null -w '%{http_code}' -H 'Authorization: Bearer lbp_faux' -d '{}' "$URL/mcp/smoke")"
expect "jeton hors portée : 403" "403" "$(curl -s -m 10 -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $OTHER" -d '{}' "$URL/mcp/smoke")"
expect "instance inconnue, jeton limité : 403 (n'en révèle pas l'existence)" "403" "$(curl -s -m 10 -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $TOKEN" -d '{}' "$URL/mcp/nexistepas")"
ALL="$(lbp token create --name tous --instance '*' --ttl 1h 2>&1 | grep -o 'lbp_[A-Za-z0-9_-]*' | head -1)"
expect "instance inconnue, jeton « * » : 404" "404" "$(curl -s -m 10 -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $ALL" -d '{}' "$URL/mcp/nexistepas")"

say "Accès MCP : protocole"
expect "initialize" "laBoxPilot" "$(rpc initialize '{"protocolVersion":"2025-06-18"}' | pick serverInfo.title)"
expect "tools/list : 4 outils" "4" "$(rpc tools/list '{}' | python3 -c 'import json,sys; print(len(json.load(sys.stdin)["result"]["tools"]))')"

say "Outils : exec"
expect "whoami = agent" "agent" "$(tool exec '{"command":"whoami"}' | pick structuredContent.stdout)"
expect "répertoire de travail /work" "/work" "$(tool exec '{"command":"pwd"}' | pick structuredContent.stdout)"
expect "debian 13" "VERSION_ID=\"13\"" "$(tool exec '{"command":"cat /etc/os-release"}' | pick structuredContent.stdout)"
expect "uid 1000" "1000" "$(tool exec '{"command":"id -u"}' | pick structuredContent.stdout)"
expect "aucune capacité effective" "0000000000000000" "$(tool exec '{"command":"grep CapEff /proc/self/status"}' | pick structuredContent.stdout)"
expect "code de sortie propagé" "7" "$(tool exec '{"command":"exit 7"}' | pick structuredContent.exit_code)"
expect "stderr capturé" "oups" "$(tool exec '{"command":"echo oups >&2"}' | pick structuredContent.stderr)"
expect "sudo absent" "sudo-absent" "$(tool exec '{"command":"command -v sudo >/dev/null && echo sudo-present || echo sudo-absent"}' | pick structuredContent.stdout)"
expect "accès Internet sortant" "200" "$(tool exec '{"command":"curl -s -m 15 -o /dev/null -w %{http_code} https://example.com"}' | pick structuredContent.stdout)"
expect "variable d'environnement et shell de login" "C.UTF-8" "$(tool exec '{"command":"echo $LANG"}' | pick structuredContent.stdout)"
START=$(date +%s)
expect "délai dépassé détecté" "True" "$(tool exec '{"command":"sleep 20","timeout_seconds":2}' | pick structuredContent.timed_out)"
ELAPSED=$(( $(date +%s) - START ))
[ "$ELAPSED" -lt 15 ] && ok "le délai coupe la commande (${ELAPSED}s)" || ko "le délai coupe la commande" "< 15 s" "${ELAPSED}s"
expect "sortie bornée" "True" "$(tool exec '{"command":"head -c 3000000 /dev/zero | tr \"\\0\" a"}' | pick structuredContent.truncated)"
expect "arguments invalides refusés" "True" "$(tool exec '{"command":""}' | pick isError)"

say "Outils : fichiers"
expect "write_file" "bytes" "$(tool write_file '{"path":"src/hello.sh","content":"#!/bin/sh\necho salut\n","mode":"0755"}' | pick content.0.text)"
expect "le script s'exécute" "salut" "$(tool exec '{"command":"./src/hello.sh"}' | pick structuredContent.stdout)"
expect "propriétaire agent" "agent" "$(tool exec '{"command":"stat -c %U /work/src/hello.sh"}' | pick structuredContent.stdout)"
expect "read_file" "echo salut" "$(tool read_file '{"path":"src/hello.sh"}' | pick structuredContent.content)"
expect "list_dir" "hello.sh" "$(tool list_dir '{"path":"src"}' | pick content.0.text)"
expect "write_file base64" "bytes" "$(tool write_file '{"path":"bin.dat","content":"AQID","encoding":"base64"}' | pick content.0.text)"
expect "read_file binaire en base64" "AQID" "$(tool read_file '{"path":"bin.dat"}' | pick structuredContent.content)"
expect "overwrite:false refuse" "existe déjà" "$(tool write_file '{"path":"bin.dat","content":"x","overwrite":false}' | pick content.0.text)"
expect "fichier absent" "introuvable" "$(tool read_file '{"path":"nope.txt"}' | pick content.0.text)"
expect "traversée refusée (lecture)" "hors de /work" "$(tool read_file '{"path":"../etc/passwd"}' | pick content.0.text)"
expect "traversée refusée (écriture)" "hors de /work" "$(tool write_file '{"path":"/etc/evil","content":"x"}' | pick content.0.text)"
expect "rien d'écrit hors de /work" "absent" "$(tool exec '{"command":"test -e /etc/evil && echo present || echo absent"}' | pick structuredContent.stdout)"

say "Isolation entre instances et ubuntu"
expect "ubuntu 24.04" "24.04" "$(tool exec '{"command":". /etc/os-release; echo $VERSION_ID"}' ubu | pick structuredContent.stdout)"
expect "ubu : utilisateur agent" "agent" "$(tool exec '{"command":"whoami"}' ubu | pick structuredContent.stdout)"
expect "ubu ne voit pas les fichiers de smoke" "absent" "$(tool exec '{"command":"test -e /work/src/hello.sh && echo present || echo absent"}' ubu | pick structuredContent.stdout)"
expect "ubu : mémoire limitée à 512 Mo" "536870912" "$(docker inspect --format '{{.HostConfig.Memory}}' laboxpilot-ubu 2>&1)"
expect "smoke n'atteint pas ubu par le réseau" "injoignable" "$(tool exec '{"command":"getent hosts laboxpilot-ubu >/dev/null 2>&1 && echo joignable || echo injoignable"}' | pick structuredContent.stdout)"

say "Cycle de vie et persistance"
lbp instance stop smoke >/dev/null 2>&1
expect "instance arrêtée" "exited" "$(lbp instance list 2>&1)"
expect "exec sur instance arrêtée : message clair" "pas démarrée" "$(tool exec '{"command":"id"}' | pick content.0.text)"
lbp instance start smoke >/dev/null 2>&1
expect "instance redémarrée" "ok" "$(tool exec '{"command":"echo ok"}' | pick structuredContent.stdout)"
expect "rm sans --purge garde le volume" "volume /work est conservé" "$(lbp instance rm smoke 2>&1)"
expect "recréation de smoke" "créée et démarrée" "$(lbp instance create smoke 2>&1)"
expect "le contenu de /work a survécu" "echo salut" "$(tool read_file '{"path":"src/hello.sh"}' | pick structuredContent.content)"

say "Révocation et audit"
TID="$(lbp token list 2>&1 | awk '$2=="autre"{print $1}')"
expect "révocation d'un jeton" "révoqué" "$(lbp token revoke "$TID" 2>&1)"
expect "jeton révoqué : 401" "401" "$(curl -s -m 10 -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $OTHER" -d '{}' "$URL/mcp/autre")"
AUD="$(lbp audit verify 2>&1)"
expect "journal d'audit intact" "chaîne intacte" "$AUD"
printf '  %s\n' "$AUD"
LOG="$(lbp audit show -n 0 2>&1)"
expect "audit show : appels exec journalisés" "smoke  exec  ok exit=0" "$LOG"
expect "audit show : erreurs journalisées" "ERREUR" "$LOG"
expect "audit show : traversée de chemin tracée" "hors de /work" "$LOG"
case "$LOG" in *'echo salut'*) ko "contenu des fichiers absent du journal" "pas de contenu" "contenu trouvé" ;; *) ok "contenu des fichiers absent du journal" ;; esac
case "$LOG" in *"$TOKEN"*) ko "secret du jeton absent du journal" "pas de secret" "secret trouvé" ;; *) ok "secret du jeton absent du journal" ;; esac

say "Interface web et console (à travers docker-socket-proxy)"
expect "API sans session : 401" "401" "$(curl -s -m 5 -o /dev/null -w '%{http_code}' "$URL/api/instances")"
expect "page de l'interface servie" "laBoxPilot" "$(curl -s -m 5 "$URL/")"
expect "CSP sans script externe" "script-src 'self'" "$(curl -sI -m 5 "$URL/")"
(cd "$SRC" && go run ./scripts/wsprobe "$URL" smoke smokeadmin "$ADMIN_PW") > "$WORK/wsprobe.log" 2>&1
while IFS= read -r line; do
  case "$line" in
    "ok "*) ok "${line#ok }" ;;
    *) ko "console web" "ok ..." "$line" ;;
  esac
done < "$WORK/wsprobe.log"
[ "$(grep -c '^ok ' "$WORK/wsprobe.log")" -ge 8 ] || ko "console web" "8 vérifications réussies" "$(tail -2 "$WORK/wsprobe.log")"
AUD="$(lbp audit show 2>&1)"
expect "audit : console ouverte" "console.open" "$AUD"
expect "audit : console fermée" "console.close" "$AUD"

say "Résultat"
printf '  %s réussis, %s échecs\n' "$PASS" "$FAIL"
[ "$FAIL" -eq 0 ]
