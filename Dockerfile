# syntax=docker/dockerfile:1

# --- 1. Backend : binaire Go statique (bibliothèque standard uniquement)
FROM golang:1.24-alpine AS backend
# VERSION vide : version du code (main.version). BUILD_DATE vide : date du build.
ARG VERSION=
ARG COMMIT=
ARG BUILD_DATE=
WORKDIR /src
COPY go.mod ./
COPY cmd ./cmd
COPY internal ./internal
RUN --mount=type=cache,target=/root/.cache/go-build \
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
