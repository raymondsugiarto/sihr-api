# Deployment (siHR API + web apps)

Same flow as `receivable-api` / `receivable-ui`: **push to GitHub → Actions builds an image → pushes to ghcr.io → redeploys a Portainer stack.**

| Repo (GitHub)               | Image(s) on ghcr.io                                                  | Stack file                  | Host ports            |
| --------------------------- | -------------------------------------------------------------------- | --------------------------- | --------------------- |
| `raymondsugiarto/sihr-api`  | `sihr-api`                                                           | `backend/docker-compose.yml`  | 5031 → 8080           |
| `raymondsugiarto/sihr-ui` (the `frontend/` folder) | `sihr-merchant`, `sihr-admin`, `sihr-web` | `frontend/docker-compose.yml` | 6031 / 6032 / 6033 → 3000 |

`backend/` already has the `sihr-api` remote. `frontend/` is not a git repo yet: `git init`, add the remote `git@github.com:raymondsugiarto/sihr-ui.git` (or change the owner/repo name in its Dockerfile label and compose images).

## Triggers (`.github/workflows/publish.yml`)

- push to `main`/`master` → image tags `<branch>-<sha>` + `latest`, then **deploy**
- tag `vX.Y.Z` → `X.Y.Z`, `X.Y.Z-<sha>` (+ `latest` if highest), then deploy
- pull request → build only, nothing pushed, no deploy
- manual run (`workflow_dispatch`) → `sha-<sha>`

`ci.yml` runs on every push and PR: backend `gofmt`, `go vet`, `go test -race`, `make build`; frontend `format:check`, `lint`, `typecheck`, `test`, `build`.

## One-time setup

1. **Network** (on the Docker host): `docker network create platform` (skip if the receivable stacks already created it).
2. **Postgres**: create a database and user (`hr` / `sihr`). Migrations are embedded in the binary and applied at startup (`DATABASE_MAIN_AUTOMIGRATE=true`). Do **not** load `db/seed/seed_dev.sql` in production: it has dev-only passwords.
3. **Portainer stacks** (Stacks → Add stack → Web editor, paste the compose file, name it e.g. `sihr-api` and `sihr-ui`):
   - `sihr-api`: add the variables from `stack.env.example` (DB host/user/password and two different JWT secrets and `AUTH_PLATFORM_TOTPKEY`, three different values from `openssl rand -base64 48`).
   - `sihr-ui`: no variables needed.
   - Note each stack's id and the endpoint id (URL: `.../#!/<endpoint>/docker/stacks/<name>?id=<id>`).
4. **Storage dir** for uploads (employee documents/photos), writable by uid 1001:
   `mkdir -p /srv/sihr/storage && chown 1001:1001 /srv/sihr/storage`, then set `STORAGE_DIR=/srv/sihr/storage` in the API stack variables.
5. **GitHub secrets**, per repo (Settings → Secrets and variables → Actions): `PORTAINER_URL`, `PORTAINER_USERNAME`, `PORTAINER_PASSWORD`, `PORTAINER_STACK_ID`, `PORTAINER_ENDPOINT_ID`. The API repo points at the API stack, the UI repo at the UI stack.
6. **ghcr.io**: after the first push, make each package readable by the Docker host (public, or `docker login ghcr.io` on the host).

The deploy job reads the stack's current variables from Portainer and sends them back unchanged, so redeploys never wipe what you set in the Portainer UI.

## Domain and reverse proxy (nginx)

Everything lives on one domain, split by path:

| URL                                  | Serves                      | Container port |
| ------------------------------------ | --------------------------- | -------------- |
| `https://sihr.b8space.com/`          | website                     | `:6033`        |
| `https://sihr.b8space.com/merchant/` | Merchant Portal             | `:6031`        |
| `https://sihr.b8space.com/admin/`    | SaaS Admin Portal           | `:6032`        |
| `https://sihr.b8space.com/api/`      | API (routes are `/api/v1/*`) | `:5031`        |

The mobile app uses `https://sihr.b8space.com/api/v1`. Because the website, portals and API share one origin, browsers send no cross-origin requests and **CORS is not needed**; `SERVER_REST_CORSORIGINS` is only pinned to `https://sihr.b8space.com`. The portals call same-origin `/api/v1`, and the invite/reset links the API emails use `AUTH_MERCHANTAPPURL=https://sihr.b8space.com/merchant/`.

The portals are built with a Next.js `basePath` (`/merchant`, `/admin`; the `BASE_PATH` build-arg in `frontend/Dockerfile`, set per app in `publish.yml`). nginx must therefore **not** strip the prefix:

```nginx
server {
    server_name sihr.b8space.com;       # + listen 443 ssl, certificates
    client_max_body_size 10m;           # CSV import / document upload (API limit is 10 MiB)

    location /api/      { proxy_pass http://127.0.0.1:5031; }   # no trailing slash on proxy_pass
    location /merchant/ { proxy_pass http://127.0.0.1:6031; }
    location /admin/    { proxy_pass http://127.0.0.1:6032; }
    location /          { proxy_pass http://127.0.0.1:6033; }

    proxy_set_header Host              $host;
    proxy_set_header X-Real-IP         $remote_addr;
    proxy_set_header X-Forwarded-For   $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;
}
```

HTTPS is required: the Android release build blocks plain http.

## Verify

```bash
curl -i https://sihr.b8space.com/api/v1/auth/me     # expect 401 JSON, not a connection error
```
