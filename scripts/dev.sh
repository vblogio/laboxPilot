#!/usr/bin/env bash
# Serveur de développement : lance laBoxPilot depuis les sources, sans conteneur,
# contre le Docker local (Docker Desktop). Les données vont dans ~/laboxpilot-dev.
#
#   bash scripts/dev.sh          # http://localhost:8092
#   PORT=8093 bash scripts/dev.sh
#
# Les images d'instances (laboxpilot/debian:13, laboxpilot/ubuntu:24.04) doivent
# exister : « docker compose build image-debian image-ubuntu » les crée.

cd "$(dirname "$0")/.." || exit 1
PORT="${PORT:-8092}"
export DATA_DIR="${DATA_DIR:-$HOME/laboxpilot-dev}"
export LISTEN_ADDR=":$PORT"
export PUBLIC_URL="${PUBLIC_URL:-http://localhost:$PORT}"
export AUTH_MODE="${AUTH_MODE:-local}"
if [ -z "$DOCKER_HOST" ]; then
  for s in "$HOME/.docker/run/docker.sock" /var/run/docker.sock; do
    [ -S "$s" ] && export DOCKER_HOST="unix://$s" && break
  done
fi
mkdir -p "$DATA_DIR"
echo "laBoxPilot dev : $PUBLIC_URL (données : $DATA_DIR, Docker : $DOCKER_HOST)"
docker image inspect laboxpilot/debian:13 >/dev/null 2>&1 || echo "ATTENTION : image laboxpilot/debian:13 absente (docker compose build image-debian image-ubuntu)"
exec go run ./cmd/laboxpilot serve
