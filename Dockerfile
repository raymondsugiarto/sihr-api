# syntax=docker/dockerfile:1.7
# ----------------------------------------------------------------------------
# sihr-api container image
#   build    -> static Go binary (migrations are embedded, see db/embed.go)
#   runtime  -> minimal alpine, non-root user (uid 1001), binary + example config
# Published to ghcr.io/<owner>/sihr-api by .github/workflows/publish.yml and
# deployed as a Portainer stack from docker-compose.yml.
# ----------------------------------------------------------------------------
ARG ALPINE_VERSION=3.23
ARG GO_VERSION=1.26

# ---- build ----
FROM golang:${GO_VERSION}-alpine${ALPINE_VERSION} AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/server ./cmd/server

# ---- runtime ----
FROM alpine:${ALPINE_VERSION}
RUN apk add --no-cache ca-certificates tzdata \
 && addgroup -S -g 1001 app \
 && adduser  -S -u 1001 -G app -h /app app \
 && mkdir -p /app/storage \
 && chown -R app:app /app
WORKDIR /app
COPY --from=build --chown=app:app /out/server /app/server
# Built with -trimpath, so the loader cannot find config/ from its source path: point at it.
# Base YAML is baked in; every key is overridden per environment by env vars (see docker-compose.yml).
COPY --from=build --chown=app:app /src/config/example /app/config/resources
ENV CONFIG_PATH=/app/config/resources \
    SERVER_REST_PORT=8080 \
    STORAGE_LOCALROOT=/app/storage \
    TZ=UTC
USER app
EXPOSE 8080
ENTRYPOINT ["/app/server"]
CMD ["serve"]

LABEL org.opencontainers.image.title="sihr-api" \
      org.opencontainers.image.description="siHR - multi-tenant HR SaaS REST API (Go/Fiber)" \
      org.opencontainers.image.source="https://github.com/raymondsugiarto/sihr-api" \
      org.opencontainers.image.licenses="Proprietary"
