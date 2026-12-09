# Image d'instance Ubuntu 24.04 : utilisateur non-root « agent » (uid 1000), /work persistant.
# Construire : docker build -t laboxpilot/ubuntu:24.04 images/ubuntu
#   avec des paquets en plus : --build-arg EXTRA_PACKAGES="build-essential nodejs npm"
FROM ubuntu:24.04

ARG EXTRA_PACKAGES=""
ENV DEBIAN_FRONTEND=noninteractive LANG=C.UTF-8

RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      bash ca-certificates coreutils findutils procps iproute2 less nano \
      curl wget git jq unzip xz-utils openssh-client python3 ${EXTRA_PACKAGES} \
 && rm -rf /var/lib/apt/lists/*

# L'image de base fournit déjà un utilisateur « ubuntu » en uid 1000.
RUN userdel -r ubuntu 2>/dev/null || true \
 && useradd --create-home --uid 1000 --shell /bin/bash agent \
 && mkdir -p /work && chown agent:agent /work

USER agent
WORKDIR /work
CMD ["sleep", "infinity"]
