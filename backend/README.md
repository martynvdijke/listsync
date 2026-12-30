# ListSync Go backend

ListSync ships one process. The Go service replaces the retired Python API on
port 4222, serves the statically exported Nuxt frontend from the same process,
owns the SQLite schema and runs the sync engine in-process. There is no Python
runtime, no Node runtime and no browser automation in the image.

The Go process creates and reads its own SQLite database and serves the whole
API surface the Nuxt app calls. Every list provider is implemented in Go under
`internal/provider`.

## What works now

| Endpoint | Status |
|---|---|
| `GET /healthz` | Go liveness |
| `GET /` and other non-API paths | Embedded static Nuxt export, with SPA fallback |
| `GET /firebase-messaging-sw.js` | Generated FCM service worker |
| `GET /auth/oidc/login` | Starts native OIDC login (state, nonce, PKCE S256) |
| `GET /auth/oidc/callback` | Completes OIDC login and writes the sealed session cookie |
| `POST /auth/logout` | Clears the OIDC session cookie and reports `forward_auth` |
| `GET /api/system/health` | Database + latest-sync health, including computed `next_sync` |
| `GET /api/system/database/test` | SQLite connectivity |
| `GET /api/setup/status` | Setup state from `setup_status` / `app_settings` |
| `GET /api/lists` | Lists with display names and Seerr user names |
| `GET /api/lists/debug` | Raw list debug view |
| `GET /api/lists/{type}/{id}/items` | Items for one list, including poster URLs |
| `GET /api/items` | All synced items with filters and pagination |
| `POST /api/mcp` | MCP server (read and safe write tools, JSON-RPC 2.0 over Streamable HTTP, bearer token) |
| `GET /api/items/enriched` | Items with provider metadata and poster URLs |
| `GET /api/processed` | Items already processed in the current cycle |
| `GET /api/successful` | Items requested successfully |
| `GET /api/requested` | Items queued as requests |
| `GET /api/failures` | Items that failed to request |
| `GET /api/activity/recent` | Recent sync activity feed |
| `GET /api/sync-history` | Sync sessions with items, errors, and result buckets |
| `GET /api/sync-history/stats` | Aggregate sync-history statistics |
| `GET /api/sync-history/{session_id}` | One sync session, 404 when unknown |
| `GET /api/sync-history/{session_id}/raw-logs` | Raw log lines for one session |
| `GET /api/logs/live` | Live log tail |
| `GET /api/logs/backend` | Backend process log stream |
| `GET /api/logs/entries` | Structured log entries with filters |
| `GET /api/stats/sync` | Status breakdown and success rate |
| `GET /api/stats/data-quality` | Duplicate and unique-item quality metrics |
| `GET /api/stats/status-breakdown` | Successful / failed / other status groups |
| `POST /api/lists` | Add a list, with Seerr user assignment |
| `PATCH /api/lists/{type}/{id}/user` | Reassign which Seerr user a list requests as |
| `DELETE /api/lists/{type}/{id}` | Delete a list |
| `GET /api/settings/config` | Settings with secrets masked |
| `POST /api/settings/config` | Save settings, encrypting secrets per key |
| `GET /api/sync-interval` | Sync interval and where it came from |
| `PUT /api/sync-interval` | Update the sync interval |
| `POST /api/sync-interval/sync-from-env` | Seed the interval from `SYNC_INTERVAL` |
| `POST /api/setup/migrate-from-env` | Copy `.env` settings into the database |
| `POST /api/setup/test/overseerr` | Probe Seerr and cache its users |
| `POST /api/setup/test/trakt` | Validate a Trakt client ID |
| `POST /api/setup/step1/essential` | Setup step 1: Seerr connection |
| `POST /api/setup/step2/configuration` | Setup step 2: sync and notification settings |
| `POST /api/setup/step3/content-sources` | Setup step 3: content sources |
| `POST /api/setup/complete` | Mark setup complete |
| `GET /api/overseerr/users` | Cached Seerr users |
| `POST /api/overseerr/users/sync` | Refresh cached Seerr users |
| `GET /api/overseerr/status` | Seerr connection and version status |
| `GET /api/overseerr/config` | Seerr URL and default user |
| `POST /api/media/request` | Request a single title through Seerr |
| `GET /api/notifications/push/status` | Web push configuration and token counts |
| `POST /api/notifications/push/register` | Register a browser push token |
| `POST /api/notifications/push/unregister` | Drop a browser push token |
| `POST /api/notifications/test` | Send a Gotify test notification |
| `POST /api/notifications/push/test` | Send a test web push to a token |
| `GET /api/collections` | Collections catalogue with filters |
| `GET /api/collections/popular` | Popular collections |
| `GET /api/collections/random` | Random collection picks |
| `GET /api/collections/synced` | Collections already synced |
| `GET /api/collections/{franchise}` | One collection and its movies |
| `GET /api/collections/{franchise}/movies` | Movies in one collection |
| `GET /api/collections/{franchise}/poster` | Collection poster image |
| `POST /api/collections/posters/batch` | Poster URLs for several collections |
| `GET /api/images/cache/stats` | Poster cache size and breakdown |
| `POST /api/images/cache/cleanup` | Remove cached images older than N hours |
| `DELETE /api/images/cache/cleanup` | Remove cached images older than 24 hours |
| `GET /api/images/cache/list` | List cached images |
| `GET /api/images/proxy` | Poster and avatar image cache and proxy |
| `GET /api/timezone/supported` | Timezones the frontend can offer |
| `GET /api/timezone/current` | The server's current timezone |
| `POST /api/sync/trigger` | Ask the in-process engine to sync now |
| `POST /api/sync/single` | Same, for a single list |
| `GET /api/sync/status` | In-process sync engine state |
| `GET /api/sync/status/live` | Current sync session and its duration |
| `POST /api/sync/{job_id}/cancel` | Cancel the running in-process sync |
| everything else under `/api/**` | JSON 404 (`{"detail":"not found"}`) |

The list-items route accepts full list URLs encoded as one path segment, the
same way the Nuxt client sends them (`%2F`). It parses the raw escaped path so a
URL never gets split into multiple route segments.

The providers run in Go under `internal/provider`: `imdb`, `trakt`,
`trakt_special`, `anilist`, `simkl`, `stevenlu`, `tmdb` and `collections`.
IMDb uses its public HTTP/JSON pages by default. When the `imdb_browser_ws`
setting (or its `IMDB_BROWSER_WS` env seed/fallback) points at a Chrome DevTools
Protocol browser, a direct fetch blocked by IMDb's AWS WAF falls back to that
browser: it renders the page with a desktop User-Agent, the challenge clears,
and the existing embedded-JSON parser reads the result. The database/UI setting
takes precedence; the environment variable is used only when the setting is
absent. The browser is external (nothing is bundled in this image), off by
default, and one fetch is in flight at a time. Letterboxd, MDBList and TVDB lists are no longer
supported. `simkl` list fetching returns empty by design, because the Simkl API
only exposes authenticated watchlists, not custom public lists.

The collections catalogue (`popular-collections-revised.json`) is read from the
data directory or `$LISTS_SYNC_COLLECTIONS_FILE`; it is not embedded in the
binary.

## Run locally

```bash
cd backend
go run ./cmd/listsync
```

Defaults:

- bind: `127.0.0.1:4222`
- database: `data/list_sync.db`, created with the full ListSync schema when absent

Point it at a copy of the real database first:

```bash
LISTS_SYNC_DB=/config/listsync/list_sync.db \
LISTS_SYNC_PORT=4399 \
go run ./cmd/listsync
```

Startup reconciles the `*_LISTS` settings into the `lists` table on every run,
additively: configured entries missing from the database are inserted, existing
rows keep their URL, item count, last sync and user (an explicit `::<user>`
suffix updates only the user). The settings are the source of truth, so a list
deleted in the UI while it is still configured is re-added on the next start.
The same import runs after `POST /api/settings/config` changes a `*_LISTS`
setting and when setup is completed, so newly added lists appear immediately.

### Log file

The process logs every record to stdout (the human text format `docker logs`
shows) and, when the data directory is writable, also to
`<data>/list_sync.log` in the format the log viewer parses:

```
2026-01-01 12:00:00,123 - INFO - message
```

Timestamps are local wall-clock time, which is what the log viewer's parser
expects. The file rotates at 20 MB, keeping five
backups (`list_sync.log.1` … `.5`); rotation is checked on every write. If the
file cannot be opened the service logs a warning and continues with stdout
only. `/api/logs/*`, `/api/sync-history/{id}/raw-logs` and the `log_file_exists`
field on the reporting endpoints read this file.

`GET /api/items/enriched` also performs best-effort live TMDB enrichment for the
current page (poster, rating, overview, genres) when a `tmdb_key` is configured.
It is bounded to the page, five concurrent lookups, a 2 s per-lookup timeout and
a 5 s request budget; a missing key or a failed lookup leaves the database-cached
shape unchanged and a fetched poster is persisted for later requests.

The static frontend is embedded in the binary (`internal/webui`). Running the
Go service therefore serves the browser app on 4222 as well as the API — no
separate Nuxt origin, proxy or Node runtime is involved.

## Environment

| Variable | Default | Purpose |
|---|---|---|
| `LISTS_SYNC_HOST` | `127.0.0.1` | Bind address |
| `LISTS_SYNC_PORT` | `4222` | Bind port |
| `LISTS_SYNC_DB` | `data/list_sync.db` | SQLite database (created when absent) |
| `LISTS_SYNC_ENV_FILE` | `.env` | Used by `/api/setup/status` |
| `LISTS_SYNC_API_TOKEN` | unset | Optional bearer token for non-browser API callers (also accepted by `/api/mcp`) |
| `LISTS_SYNC_MCP_TOKEN` | unset | Dedicated bearer token for `POST /api/mcp`; works alongside or instead of `LISTS_SYNC_API_TOKEN` |
| `CORS_ALLOWED_ORIGINS` | unset | Comma-separated opt-in browser origins |
| `LISTS_SYNC_DATA_DIR` | unset | Sync request and cancel files; defaults to the database's directory |
| `LISTS_SYNC_ENGINE_ENABLED` | `true` | Run syncs in the Go process; set `false` for a read-only API |
| `LISTS_SYNC_AUTH_MODE` | `off` | `off` (open) or `forward` (trust reverse-proxy identity headers); see below |
| `LISTS_SYNC_TRUSTED_PROXIES` | unset | Comma-separated CIDRs allowed to assert `remote-*` identity in forward mode |
| `OIDC_ENABLED` | unset | `1`/`true`/`yes`/`on` enables native OIDC login and gating |
| `OIDC_ISSUER` / `OIDC_ISSUER_URL` | unset | Issuer URL discovered at startup (`/.well-known/openid-configuration`) |
| `OIDC_CLIENT_ID` | unset | OIDC client ID |
| `OIDC_CLIENT_SECRET` / `OIDC_CLIENT_SECRET_FILE` | unset | Client secret, inline or read (and trimmed) from a file |
| `OIDC_REDIRECT_URI` | unset | Absolute callback URL, e.g. `https://listsync.example/auth/oidc/callback` |
| `OIDC_SCOPES` | `openid profile email` | Space/comma-separated scopes |
| `OIDC_ALLOWED_EMAILS` / `OIDC_ALLOWED_EMAIL` | unset | Allowlist of emails; empty allows any |
| `OIDC_SESSION_HOURS` | `8` | Session lifetime in hours |
| `LISTS_SYNC_SESSION_KEY` / `NUXT_SESSION_PASSWORD` | unset | Cookie sealing key; required (≥32 chars) when OIDC is enabled |
| `LISTS_SYNC_ENCRYPTION_KEY_FILE` | unset | Fernet key file; defaults to `.encryption_key` beside the database |
| `LISTS_SYNC_COLLECTIONS_FILE` | unset | Collections catalogue; defaults to `popular-collections-revised.json` in the data directory |
| `IMDB_BROWSER_WS` | unset | Env seed/fallback for the `imdb_browser_ws` UI/API setting: optional CDP WebSocket browser (e.g. `ws://sockpuppetbrowser:3000/`) used only when IMDb's AWS WAF blocks the direct path; the DB/UI setting takes precedence; external to the image and off by default |

### Authentication and the single origin

The Go service is now the only browser-facing origin: it serves the API and the
embedded frontend on 4222.

- `LISTS_SYNC_AUTH_MODE=off` (default) trusts every caller that can reach the
  port. **With `off`, anything that can reach 4222 has full read/write access**
  to the app and its data. Bind it to loopback or put it behind a proxy you
  trust.
- `LISTS_SYNC_AUTH_MODE=forward` trusts the `remote-email`, `remote-name` and
  `remote-groups` headers a reverse proxy injects, but only when the direct peer
  address is inside `LISTS_SYNC_TRUSTED_PROXIES`. The process exits non-zero at
  startup if forward mode has no trusted proxies. `OIDC_ALLOWED_EMAILS` /
  `OIDC_ALLOWED_EMAIL` narrow who is allowed.
- `OIDC_ENABLED=true` (or `1`/`yes`/`on`) turns on native OIDC. Every required
  value above must be present and valid or the process exits non-zero at
  startup with an actionable message; discovery has a bounded timeout and also
  fails startup if the issuer is unreachable. `GET /auth/oidc/login` redirects
  to the provider (state, nonce and PKCE S256 are stored in a 10-minute sealed
  cookie), and `GET /auth/oidc/callback` verifies the ID token and writes the
  `listsync-session` cookie. Sessions honour `OIDC_ALLOWED_EMAILS` /
  `OIDC_ALLOWED_EMAIL`; an empty list allows any email.
- OIDC runs independently of `LISTS_SYNC_AUTH_MODE`. With `off` plus OIDC,
  `off` no longer means open: the session cookie gates everything. With
  `forward` plus OIDC both credentials work, and a valid session cookie takes
  precedence over forwarded headers. Invalid, tampered or expired cookies are
  treated as anonymous, never as a server error.
- Auth cookies (`listsync-session`, and the short-lived `listsync-oidc-tx` for
  the login transaction) are AES-GCM sealed JSON with `HttpOnly`,
  `SameSite=Lax`; `Secure` is set when the request arrives over TLS or from a
  trusted proxy asserting `X-Forwarded-Proto: https`. The session cookie lives
  on `/` and the transaction cookie on `/auth/oidc`.

For the transition release the compose files also publish host port **3222** to
the same container port, so existing bookmarks and browser state (localStorage,
service worker) on `host:3222` keep working. Remove that mapping once clients
have moved to 4222.

There is no server-side session store: OIDC sessions live entirely in the
sealed cookie, so `POST /auth/logout` expires that cookie (when OIDC is
enabled), always answers 200 and reports whether forward auth is in use.

Settings secrets are encrypted with Fernet using that key, and the key file is
created on first run if it is missing.

`/api/system/health` stays public so container health checks keep working when
a token is configured.

## MCP Server

ListSync exposes a [Model Context Protocol](https://modelcontextprotocol.io/)
server with read and safe write tools over Streamable HTTP at `POST /api/mcp`
(JSON-RPC 2.0, no SSE). Only `POST` is accepted; other methods answer `405`
with `Allow: POST`.

Authentication is a static shared bearer token, compared in constant time:

```
Authorization: Bearer <LISTS_SYNC_MCP_TOKEN or LISTS_SYNC_API_TOKEN>
```

Set `LISTS_SYNC_MCP_TOKEN` for MCP clients; `LISTS_SYNC_API_TOKEN` is accepted
as well. A missing or invalid token returns `401` JSON with
`WWW-Authenticate: Bearer`. `POST /api/mcp` is token-only even when OIDC or
forward auth gates the rest of the app: browser cookies, OIDC sessions,
forward-auth identity headers, CSRF and login redirects never authenticate or
block this route. If neither token is configured, every request is rejected.

Supported methods: `initialize` (negotiates protocol version across
`2024-11-05`, `2025-03-26`, `2025-06-18` and `2025-11-25`, reports
`serverInfo.name = "listsync"`, `serverInfo.version = "1.0.0"` and
`capabilities.tools.listChanged = false`), `notifications/initialized`
(`202` with no body), `ping`, `tools/list` and `tools/call`. Responses set
`MCP-Protocol-Version` and `Cache-Control: no-store`; JSON-RPC batch arrays are
rejected, and bodies over 4 MiB return `413`. Unknown tools and malformed
arguments return JSON-RPC `-32602`; tool-level failures are returned as MCP
results with `isError: true`.

Available read tools (every result carries both `structuredContent` and text
JSON content; `limit` defaults to 50 and is clamped to 200):

| Tool | Description |
|---|---|
| `list_lists` | Configured lists with type, URL, display name, item count and last sync; optional `type` filter |
| `list_items` | Synced items filtered by `list_type`, `list_id`, `media_type`, `status`, `search`, `limit`, `offset` |
| `sync_status` | Latest sync summary and the current in-progress sync session |
| `list_sync_sessions` | Recent sync sessions with status, duration, result buckets and lists; filters `type`, `start_date`, `end_date` |
| `list_attention_items` | Items queued as requests (`requested`), failed items (`failed`) or both (`all`) |
| `get_stats` | Aggregate sync stats, data quality, status breakdown and sync history summary |

Available write tools (same validation, side effects and errors as the REST
handlers; bearer token maps to the operator, never a browser/forward-auth user):

| Tool | Description |
|---|---|
| `add_list` | Add a list from `list_type`, `list_id` and optional `user_id` |
| `update_list_user` | Change the Seerr user for a configured list |
| `delete_list` | Delete a configured list by `list_type` and `list_id` |
| `request_media` | Request a movie/TV show in Seerr by `tmdb_id`, optional `media_type` and `is_4k` |
| `sync_seerr_users` | Re-sync Seerr users into ListSync |
| `trigger_sync` | Trigger a full sync or, with `list_type` + `list_id`, a single-list sync |
| `cancel_sync` | Cancel the running sync (optional `job_id`, default `current`) |
| `set_sync_interval` | Set the sync interval in hours (0 < hours <= 8760) |
| `populate_sync_interval_from_env` | Populate the sync interval from `SYNC_INTERVAL` |
| `register_push` | Register a browser push token (optional `user_agent`) |
| `unregister_push` | Unregister a browser push token |
| `cleanup_image_cache` | Remove cached images older than `hours` (default 720, min 24) |

No tool exposes passwords, API tokens, cookies, raw settings, setup/migrate
routes, push test sends or other secrets.

Example OpenCode remote MCP configuration (with the token exported as
`LISTS_SYNC_MCP_TOKEN` in the environment running OpenCode):

```json
{
 "mcp": {
   "servers": {
     "listsync": {
       "type": "remote",
       "url": "https://listsync.vandijke.xyz/api/mcp",
       "headers": {
         "Authorization": "Bearer {env:LISTS_SYNC_MCP_TOKEN}"
       },
       "oauth": false,
       "disabled": false,
       "codemode": false
     }
   }
 }
}
```

## Test

```bash
cd backend
go test ./...
```

The store tests create a temporary SQLite database through `store.Open`, so they
exercise the same schema the Go service now owns. The API tests use a fake store,
so they do not need the real database. The integration test in
`internal/api/integration_test.go` opens a temporary SQLite schema through
`store.Open` and calls the real HTTP handler, covering health, lists, encoded
list URLs, setup status, bearer auth, CORS, and the JSON 404 for unknown API
routes.

## Build the image

```bash
docker build -t listsync:dev .
```

The root `Dockerfile` builds the Nuxt static export, embeds it in the Go binary
and runs that binary directly as the container's single foreground process. The
image is one HTTP origin on 4222 and contains only CA certificates, tzdata and
curl (for the healthcheck); there is no Python, Node, browser or supervisor.

`backend/Dockerfile` builds the same binary alone on distroless for testing the
Go process without the frontend.

## Architecture

The Go service is the only runtime:

1. **Store** creates and migrates the schema on open (`internal/store/schema.go`).
2. **API** serves every `/api/**` route the Nuxt app calls (`internal/api`).
3. **Frontend** embeds the static Nuxt export and serves it with SPA fallback
   (`internal/webui`).
4. **Auth**: bearer tokens, optional forward-auth headers and native OIDC.
5. **Sync**: `internal/sync` runs the scheduler and the provider registry. The
   engine is on by default; `LISTS_SYNC_ENGINE_ENABLED=false` makes the API
   read-only.
6. **Lists import**: every start reconciles the `*_LISTS` settings into the
   `lists` table additively (`internal/listsimport`); settings changes and setup
   completion trigger the same import immediately.

## Upgrading from a Python-era install

- **Database**: the file is upgraded in place the first time the Go service
  opens it. Missing tables, indexes and columns are added (`ALTER TABLE ... ADD
  COLUMN` with the same types/defaults as the current schema); existing rows are
  never rewritten. Python's data-rewriting migrations (`remove_simkl_column`,
  the source-list backfill and the BLOB image migration) are deliberately not
  run, and no NULL backfill is invented.
- **`.env`**: the shipped compose files still pass `.env` values into the
  container exactly as before, with no migration. The Go process itself does not
  parse `.env` files, so a bare `go run`/binary outside Docker needs those
  variables exported (or `docker run --env-file`).
- **Explicit migration**: `POST /api/setup/migrate-from-env` copies the current
  environment into `app_settings`, encrypting sensitive keys and marking setup
  complete. Useful before removing the variables.
- **List import**: the `*_LISTS` settings are reconciled into `lists` rows on
  every start and after settings changes. Existing rows are never overwritten
  (only an explicit `::<user>` suffix updates the user), but a row deleted in
  the UI while its entry remains in a `*_LISTS` setting is re-added on the next
  start because the settings are the source of truth. Remove the entry from the
  setting to delete it permanently.
- **Providers**: Python-only providers and their list settings are gone —
  Letterboxd, MDBList and TVDB lists are not fetched. IMDb, Trakt, AniList,
  Simkl (empty watchlist behaviour), StevenLu, TMDB and collections remain.

## Deliberate limitations

- The store owns schema creation and applies it idempotently on open. It does
  not run the retired Python data migrations; a database that Python already
  migrated is assumed to be current.
- Syncs run in this process only. Do not run a second sync against the same
  database.
- Letterboxd, MDBList and TVDB lists are not available. IMDb's browser fallback
  is opt-in and external: configure `imdb_browser_ws` in the UI/API (or set
  `IMDB_BROWSER_WS` as its env seed/fallback) to a CDP WebSocket browser; the
  image ships no browser itself. `simkl` list fetching returns empty by design.
