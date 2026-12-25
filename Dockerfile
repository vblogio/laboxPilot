# syntax=docker/dockerfile:1

# --- 1. Backend : binaire Go statique (bibliothèque standard + vBlogLib)
# vBlogLib est un dépôt Gitea privé : le module se télécharge avec le secret
# BuildKit « gitea_netrc » (fichier netrc, jeton read:repository), monté seulement
# pendant « go mod download ». Jamais de jeton dans un ARG, un ENV ou un COPY.
# Image Debian (git inclus, nécessaire à go mod download pour un dépôt privé).
FROM golang:1.24 AS backend
# VERSION vide : version du code (main.version). BUILD_DATE vide : date du build.
ARG VERSION=
ARG COMMIT=
ARG BUILD_DATE=
WORKDIR /src
ENV GOPRIVATE=gitea.vlab.bzh/*
COPY go.mod go.sum ./
RUN --mount=type=secret,id=gitea_netrc,target=/root/.netrc,required=true \
    --mount=type=cache,target=/go/pkg/mod \
    go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go test ./... && \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w ${VERSION:+-X main.version=${VERSION}} -X main.commit=${COMMIT} -X main.buildDate=${BUILD_DATE:-$(date -u +%F)}" -o /out/laboxpilot ./cmd/laboxpilot && \
    mkdir -p /out/data

# --- 2. Image finale : distroless, non-root (uid 65532)
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=backend /out/laboxpilot /laboxpilot
COPY --from=backend --chown=65532:65532 /out/data /data
ENV LISTEN_ADDR=:8080 DATA_DIR=/data
VOLUME ["/data"]
EXPOSE 8080
USER nonroot:nonroot
HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 CMD ["/laboxpilot", "healthcheck"]
ENTRYPOINT ["/laboxpilot"]
