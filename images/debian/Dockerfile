# Image d'instance Debian 13 : utilisateur non-root « agent » (uid 1000), /work persistant.
# Construire : docker build -t laboxpilot/debian:13 images/debian
#   avec des paquets en plus : --build-arg EXTRA_PACKAGES="build-essential nodejs npm"
FROM debian:trixie-slim

ARG EXTRA_PACKAGES=""
ENV DEBIAN_FRONTEND=noninteractive LANG=C.UTF-8

RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      bash ca-certificates coreutils findutils procps iproute2 less nano \
      curl wget git jq unzip xz-utils openssh-client python3 ${EXTRA_PACKAGES} \
 && rm -rf /var/lib/apt/lists/*

RUN useradd --create-home --uid 1000 --shell /bin/bash agent \
 && mkdir /work && chown agent:agent /work

USER agent
WORKDIR /work
CMD ["sleep", "infinity"]
