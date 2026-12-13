# Go backend

ListSync ships one process: the Go service in `backend/`. It serves the JSON
API, the statically exported Nuxt frontend (embedded in the binary) and runs
the sync engine in-process on port 4222. There is no Python service, no Node
runtime in the image and no browser automation.

## What it owns

- **Schema.** The store creates and migrates the SQLite schema on open
  (`internal/store/schema.go`), so a fresh `data/list_sync.db` is usable
  immediately.
- **API.** Every `/api/**` route the Nuxt app calls lives under
  `internal/api`.
- **Frontend.** `internal/webui` embeds the `nuxt generate` output and serves it
  with SPA fallback; `/firebase-messaging-sw.js` is generated at runtime.
- **Auth.** Bearer tokens, optional forward-auth headers
  (`LISTS_SYNC_AUTH_MODE=forward`) and native OIDC are implemented in Go.
- **Sync.** `internal/sync` runs the scheduler and the provider registry.
  `LISTS_SYNC_ENGINE_ENABLED` defaults to `true`; set it to `false` for a
  read-only API.
- **Lists import.** On a database whose `lists` table is empty, startup imports
  the `*_LISTS` settings once (`internal/listsimport`).

## Providers

The Go provider registry supports:

| Provider | Notes |
|---|---|
| `imdb` | HTTP/JSON charts and lists only |
| `trakt` | Trakt API v2 |
| `trakt_special` | Trending/popular/anticipated shortcuts |
| `anilist` | AniList GraphQL |
| `simkl` | List fetching returns empty by design (see below) |
| `stevenlu` | Steven Lu popular movies |
| `tmdb` | TMDB lists |
| `collections` | Curated collection catalogue |

Letterboxd, MDBList, TVDB lists and IMDb's browser fallback are **no longer
supported**: they require browser automation (Selenium/Chrome), which the Go
service does not ship. `simkl` list fetching returns empty by design because
the Simkl API only exposes authenticated watchlists, not custom public lists.

## Running

```bash
cd backend
go test ./...
go run ./cmd/listsync
```

See `backend/README.md` for the endpoint inventory, environment variables and
deployment notes.
