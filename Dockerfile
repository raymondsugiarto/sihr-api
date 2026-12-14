# ---- build ----
FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/server ./cmd/server

# ---- runtime ----
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/server /server
# Built with -trimpath, so the loader can't find config/ from its source path: point at it.
# Mount or bake per-environment YAML into /config/resources; env vars still override any key.
COPY --from=build /src/config/example /config/resources
ENV CONFIG_PATH=/config/resources
USER nonroot:nonroot
EXPOSE 8080
ENTRYPOINT ["/server"]
CMD ["serve"]
