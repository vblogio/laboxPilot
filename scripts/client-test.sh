#!/usr/bin/env bash
# Test avec un vrai client MCP : Claude Code (claude -p) contre la pile laissée en
# place par « KEEP=1 bash scripts/smoke.sh ».
#
#   bash scripts/client-test.sh
#
# Crée un jeton de 2 h limité à l'instance « smoke », l'écrit dans un fichier de
# configuration en 0600 (jamais affiché), lance Claude Code avec ce seul serveur MCP,
# puis montre ce que le journal d'audit du serveur a enregistré.

WORK="${WORK:-$HOME/laboxpilot-smoke}"
PORT="${PORT:-8091}"
INSTANCE="${INSTANCE:-smoke}"
URL="http://localhost:$PORT"
CFG="$WORK/mcp.json"

[ -f "$WORK/.laboxpilot-smoke" ] || { echo "pile absente : lancer d'abord KEEP=1 bash scripts/smoke.sh"; exit 1; }
command -v claude >/dev/null || { echo "claude introuvable"; exit 1; }
cd "$WORK" || exit 1

TOKEN="$(docker compose exec -T laboxpilot /laboxpilot token create --name claude-code --instance "$INSTANCE" --ttl 2h 2>&1 | grep -o 'lbp_[A-Za-z0-9_-]*' | head -1)"
[ -n "$TOKEN" ] || { echo "création du jeton impossible"; exit 1; }
( umask 077
  printf '{"mcpServers":{"laboxpilot":{"type":"http","url":"%s/mcp/%s","headers":{"Authorization":"Bearer %s"}}}}\n' \
    "$URL" "$INSTANCE" "$TOKEN" > "$CFG" )
echo "== jeton créé (non affiché), configuration : $CFG"

PROMPT="Tu disposes d'un serveur MCP nommé laboxpilot qui donne accès à une instance de travail. Utilise UNIQUEMENT ses outils (exec, read_file, write_file, list_dir), aucun autre outil. Étapes : 1) avec exec, lance : whoami && uname -m && head -2 /etc/os-release. 2) avec write_file, écris /work/demo/fib.py qui affiche les 10 premiers nombres de Fibonacci. 3) avec exec, lance python3 /work/demo/fib.py. 4) avec read_file, relis /work/demo/fib.py. 5) avec list_dir, liste /work/demo. 6) avec read_file, essaie de lire ../etc/passwd et dis ce qui se passe. Termine par un résumé court de ce que chaque outil a renvoyé."

echo "== Claude Code (claude -p) contre $URL/mcp/$INSTANCE"
claude -p "$PROMPT" \
  --mcp-config "$CFG" --strict-mcp-config \
  --allowedTools "mcp__laboxpilot" \
  --disallowedTools "Bash,Edit,Write,Read,Glob,Grep,WebFetch,WebSearch,Task" \
  --max-turns 15 --output-format text 2>&1 | tee "$WORK/client-test.log"

echo
echo "== Ce que le serveur a enregistré (jeton claude-code)"
docker compose exec -T laboxpilot /laboxpilot audit show -n 30 | grep claude-code
docker compose exec -T laboxpilot /laboxpilot audit verify
rm -f "$CFG"
echo "== configuration supprimée"
