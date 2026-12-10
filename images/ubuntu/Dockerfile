# syntax=docker/dockerfile:1
# Image d'instance Ubuntu 24.04 : utilisateur non-root « agent » (uid 1000), /work persistant,
# systemctl de remplacement (docker-systemctl-replacement) pour les services des paquets.
# Construire (depuis la racine du dépôt) :
#   docker build -t laboxpilot/ubuntu:24.04 -f images/ubuntu/Dockerfile images
#   avec des paquets en plus : --build-arg EXTRA_PACKAGES="build-essential nodejs npm"
FROM ubuntu:24.04

# Paquets installés de base (python3 est requis par systemctl). La liste est
# reprise dans le label laboxpilot.packages, affiché dans la config de l'instance.
ARG BASE_PACKAGES="bash ca-certificates coreutils findutils procps iproute2 less nano curl wget git jq unzip xz-utils openssh-client python3"
ARG EXTRA_PACKAGES=""
# docker-systemctl-replacement (Guido U. Draheim, EUPL-1.2), version figée et vérifiée.
ARG SYSTEMCTL_VERSION=1.7.1097
ARG SYSTEMCTL_SHA256=5f5a47f321c7a8881dfd01f774106dc4012d664bee238eada86a7112674fea93
ENV DEBIAN_FRONTEND=noninteractive LANG=C.UTF-8

RUN apt-get update \
 && apt-get install -y --no-install-recommends ${BASE_PACKAGES} ${EXTRA_PACKAGES} \
 && rm -rf /var/lib/apt/lists/* \
 && dpkg-divert --local --divert /usr/bin/systemctl.systemd --add /usr/bin/systemctl \
 && mkdir -p /etc/systemd/system/multi-user.target.wants

# systemctl : lit les unit files des paquets (systemctl start/stop/enable…).
# Le dpkg-divert ci-dessus le protège si un paquet installe le vrai systemd plus tard.
ADD --chmod=755 --checksum=sha256:${SYSTEMCTL_SHA256} \
    https://raw.githubusercontent.com/gdraheim/docker-systemctl-replacement/v${SYSTEMCTL_VERSION}/files/docker/systemctl3.py \
    /usr/bin/systemctl
COPY --chmod=755 common/lbp-boot /usr/local/sbin/lbp-boot
# L'image de base fournit déjà un utilisateur « ubuntu » en uid 1000.
RUN (userdel -r ubuntu 2>/dev/null || true) \
 && useradd --create-home --uid 1000 --shell /bin/bash agent \
 && mkdir -p /work && chown agent:agent /work

LABEL laboxpilot.packages="${BASE_PACKAGES} ${EXTRA_PACKAGES}" \
      laboxpilot.systemctl="docker-systemctl-replacement ${SYSTEMCTL_VERSION}"

USER agent
WORKDIR /work
CMD ["sleep", "infinity"]
