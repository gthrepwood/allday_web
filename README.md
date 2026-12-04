# allday_web

Simple frontend for the `api_collection` todo backend. Go project.

## Prerequisites

- Go toolchain (`go build`, `go vet`, `gofmt`, `go test`)
- Running `api_collection` backend (default `https://api.lugu.mywire.org`, overridable via `API_BASE_URL`)

## Run

```sh
go mod init allday_web   # one-time, if go.mod is missing
go build ./...
go run .
```

Listens on `:8081` by default.

### With local config (gitignored)

Create `local/env` (template below) and run:

```sh
./start.sh
```

## Environment variables

| Variable | Default | Description |
|----------|---------|-------------|
| `API_BASE_URL` | `https://api.lugu.mywire.org` | Primary backend URL |
| `SECONDARY_BASE_URL` | `http://192.168.100.227:8080` | Fallback backend (used on 3s timeout) |
| `DATASTORE` | `todo` | Default datastore name |
| `LISTEN_ADDR` | `:8081` | Frontend listen address |
| `SHOW_BARRIER` | `false` | Print separator line between log entries |
| `LOG_RESPONSE` | `true` | Log backend response body |
| `LOG_REQUEST` | `off` | Request logging: `on`, `off`, `detailed` |
| `LOG_WS_EVENTS` | `false` | Log WebSocket messages |

## Local config (`local/env`)

Not committed — gitignored. Example:

```sh
API_BASE_URL="http://api-collection:8080"
SECONDARY_BASE_URL="http://192.168.100.227:8080"
DATASTORE="todo"
LISTEN_ADDR=":8082"
SHOW_BARRIER="false"
LOG_RESPONSE="true"
LOG_REQUEST="off"
LOG_WS_EVENTS="false"
```

## Routes

| Method | Path | Auth | Description |
|--------|------|------|-------------|
| GET | `/` | Login | Root page, redirects to `/login` if not authenticated |
| GET | `/admin` | Login | Admin page: token, newuser, setupdatastore, access, defaults, refresh, settings |
| POST | `/admin/call` | Login | Proxy to backend admin endpoints |
| GET/POST | `/login` | No | Login form; bearer token in `allday_session` cookie |
| GET | `/list` | Login | Show all todos |
| GET/POST | `/add` | Login | Add todo via backend `POST /addkey` |
| GET/POST | `/update` | Login | Edit todo via `DELETE /delete` + `POST /addkey` |
| GET/POST | `/delete` | Login | Delete todo via backend `DELETE /delete` |
| POST | `/toggle` | Login | Toggle done via `DELETE /delete` + `POST /addkey` |
| GET | `/getdefaults` | No | Proxy backend `GET /getdefaults?topic=` |
| GET | `/refresh` | No | Proxy backend `GET /refresh` |
| GET/POST | `/settings` | Login | Get/set app settings via backend `/settings` |
| GET | `/logout` | No | Clear session cookie, redirect to `/login` |

Login required for `/admin`, `/add`, `/update`, `/delete`, `/toggle`, `/refresh`, `/settings`. Writes target datastore `todo` (configurable via `DATASTORE`).

Admin token is stored in browser `localStorage` with a 30-minute expiry.

## Data model

Each todo is one datastore record: `id` (unique), `key` (may be shared), `value` = JSON `{"text","done","notes","emoji","color"}`. List shows `key: text`; edit allows all fields.

## Verify

```sh
gofmt -l .      # (run `gofmt -w .` to fix)
go vet ./...
go test -count=1 ./...
```

Or use `./start.sh` (gofmt + vet + test, then start the app).

## Docker

- `Dockerfile` — multi-stage build, distroless runtime image
- `docker-push.sh` — bump `VERSION`, build & push to `docker.io/gthrepwood/allday_web`
- `compose.yaml` — Docker Compose example for Unraid

### Docker Compose (Unraid)

```yaml
services:
  allday-web:
    image: docker.io/gthrepwood/allday_web:latest
    container_name: allday-web
    restart: unless-stopped
    ports:
      - "${PORT:-8082}:8082"
    volumes:
      - /mnt/user/appdata/allday-web:/data
    environment:
      API_BASE_URL: "${API_BASE_URL:-http://api-collection:8080}"
      SECONDARY_BASE_URL: "${SECONDARY_BASE_URL:-http://192.168.100.227:8080}"
      DATASTORE: "${DATASTORE:-todo}"
      LISTEN_ADDR: ":8082"
      SHOW_BARRIER: "${SHOW_BARRIER:-false}"
      LOG_RESPONSE: "${LOG_RESPONSE:-true}"
      LOG_REQUEST: "${LOG_REQUEST:-off}"
      LOG_WS_EVENTS: "${LOG_WS_EVENTS:-false}"
    labels:
      net.unraid.docker.webui: "http://[IP]:[PORT:8082]"
      net.unraid.docker.icon: "https://raw.githubusercontent.com/gthrepwood/allday_web/main/icon.png"
```

### Build & push

```sh
docker login
./docker-push.sh   # bumps VERSION, pushes :<version> and :latest
```

### Update on Unraid

After pushing a new image:

```sh
docker pull docker.io/gthrepwood/allday_web:latest
docker restart allday-web
```

Or in Unraid Web UI: Docker tab → container → **Restart**.

### Build & run locally

```sh
docker build -t allday_web:latest .
docker run -p 8082:8082 -e API_BASE_URL=https://api.lugu.mywire.org allday_web:latest
```

## Usage flow

1. Start the backend (`api_collection`).
2. Create an account (`POST /newuser` with admin token).
3. Start this frontend (`go run .` or `./start.sh`).
4. Open `/login`, log in, then manage todos at `/list`.

## Security notes

- No secrets, passwords, or API keys are hardcoded.
- Internal IPs appear only as defaults and can be overridden via env vars.
- `.env` and `local/` are gitignored — never commit them.
