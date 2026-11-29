# allday_web

Simple frontend for todo app backend services. Go project.

## Developer commands

- `go mod init allday_web` — initialize module (one-time, before adding code)
- `go build ./...` — build all packages
- `go vet ./...` — vet all packages
- `gofmt -l .` — list files that need formatting (run `gofmt -w .` to fix)
- `go test ./...` — run all tests
- `go test -run <TestName> ./...` — run a single test by name
- `go test -count=1 ./...` — run tests without cache
- `./start.sh` — run gofmt + vet + test, then start the app
- `./docker_push.sh` — bump VERSION patch, build & push docker image

## Layout

- Single Go module at repo root. `main.go` is the HTTP server entrypoint; HTML templates live in `templates/`.
- `VERSION` — version file (e.g. `1.000`), read at startup and bumped by `docker_push.sh`.
- Frontend consumes the todo backend over HTTPS (not in this repo). Backend is `api_collection` served on `https://api.lugu.mywire.org` by default.
- `.env` is local-only and gitignored; load it manually for dev, never commit it.

## Environment variables

- `API_BASE_URL` — backend URL (default `https://api.lugu.mywire.org`)
- `SECONDARY_BASE_URL` — fallback backend URL (default `http://192.168.100.227:8080`)
- `DATASTORE` — default datastore name (default `todo`)
- `LISTEN_ADDR` — frontend listen address (default `:8081`)
- `SHOW_BARRIER` — print a separator line between log entries (default `false`; set `SHOW_BARRIER=true` to enable)
- `LOG_RESPONSE` — log backend response body (default `true`; set `LOG_RESPONSE=false` to disable)
- `LOG_REQUEST` — request logging level: `on`, `off`, `detailed` (default `off`)
- `LOG_WS_EVENTS` — log WebSocket messages (default `false`)

## Backup backend

`/login` (and all backend calls) try the primary `API_BASE_URL` first with a 3-second timeout. On timeout, it logs the failure and falls back to `http://192.168.100.227:8080`.

## Frontend routes

| Method | Path | Description |
|--------|------|-------------|
| GET | `/` | root page with todo links, quick-add form, admin links, and backend function table |
| GET | `/admin` | admin page: enter admin token (remembered in browser localStorage), call backend admin endpoints (/newuser, /setupdatastore, /datastore/access) (requires login) |
| GET/POST | `/login` | login form; posts to backend `/login`, stores bearer token in an `allday_session` cookie |
| GET | `/list` | show all todos (datastore `todo`) |
| GET/POST | `/add` | add new todo via backend `POST /addkey` (requires login) |
| GET/POST | `/update` | edit todo fields via backend `DELETE /delete` (by id) + `POST /addkey` (same key) (requires login) |
| GET/POST | `/delete` | delete todo via backend `DELETE /delete` (requires login) |
| POST | `/toggle` | complete/uncomplete a todo via backend `DELETE /delete` (by id) + `POST /addkey` (same key) (requires login) |
| GET | `/getdefaults` | proxy backend GET `/getdefaults?topic=` (no auth required) |
| GET | `/refresh` | proxy backend GET `/refresh` (no auth required; forwards session bearer token if logged in) |
| GET/POST | `/settings` | get/set local app settings (requires login) |
| GET | `/logout` | clears session cookie, redirects to `/login` |

Login credentials (bearer token) are remembered server-side in the session for the life of the cookie; no re-login needed until logout.

## Data model

Each todo is one datastore record: `id` = unique todo id, `key` = todo key (may be shared across records), `value` = JSON object `{"text","done","notes","emoji","color"}`. List shows emoji + text; edit allows all fields.

## Backend endpoints used

`POST /login`, `GET /getdatastore`, `POST /addkey`, `DELETE /delete` — all from `api_collection`. Default datastore is `todo`. Sensitive data (id, key, text) is never sent in URLs. Token sent as `Authorization: Bearer <AccesToken>`.

## Conventions

- Standard Go toolchain only: `go build`/`go test`/`go vet`/`gofmt`. No framework, no codegen, no migrations unless added later.
- Keep packages small and focused. Prefer one concern per package.
- Commit only source and `go.mod`/`go.sum`; binaries, test artifacts, and coverage are gitignored.

## Verification order

`gofmt` → `go vet` → `go test`
