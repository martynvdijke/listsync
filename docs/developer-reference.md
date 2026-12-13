# 🔌 API Reference and Integration Guide

This document provides comprehensive technical reference for ListSync's APIs, data structures, and integration interfaces.

## 📚 Table of Contents

1. [Provider API Interface](#provider-api-interface)
2. [Seerr API Integration](#overseerr-api-integration)
3. [Database Schema](#database-schema)
4. [Configuration API](#configuration-api)
5. [Data Structures](#data-structures)
6. [Error Handling](#error-handling)
7. [Extension Points](#extension-points)

## 🔗 Provider API Interface

### Provider Registration

Providers implement a Go interface and are registered by name in
`backend/internal/provider`:

```go
package provider

import (
    "context"

    "github.com/martynvdijke/listsync/backend/internal/sync"
)

// Provider fetches the media items in one list.
type Provider interface {
    Fetch(ctx context.Context, listID string) ([]sync.Item, error)
}
```

### Required Return Data Structure

Each provider returns `[]sync.Item`. The fields the rest of the pipeline uses:

```go
type Item struct {
    Title     string // Required: media title
    MediaType string // Required: "movie" or "tv"
    Year      int    // Optional: release year
    IMDbID    string // Optional but recommended: tt1234567
    Source    string // Provider name, set by the caller
}
```

### Provider Implementation Examples

#### Basic HTTP Provider

```go
package provider

import (
    "context"
    "encoding/json"
    "fmt"
    "net/http"

    "github.com/martynvdijke/listsync/backend/internal/sync"
)

type JSONAPI struct{ client *http.Client }

func (p JSONAPI) Fetch(ctx context.Context, listID string) ([]sync.Item, error) {
    req, err := http.NewRequestWithContext(ctx, http.MethodGet,
        "https://api.example.com/lists/"+listID, nil)
    if err != nil {
        return nil, err
    }
    resp, err := p.client.Do(req)
    if err != nil {
        return nil, err
    }
    defer resp.Body.Close()
    if resp.StatusCode != http.StatusOK {
        return nil, fmt.Errorf("jsonapi: status %d", resp.StatusCode)
    }

    var data struct {
        Items []struct {
            Name    string `json:"name"`
            Type    string `json:"type"`
            Year    int    `json:"release_year"`
            IMDbID  string `json:"imdb"`
        } `json:"items"`
    }
    if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
        return nil, err
    }

    items := make([]sync.Item, 0, len(data.Items))
    for _, it := range data.Items {
        items = append(items, sync.Item{
            Title:     it.Name,
            MediaType: normalizeMediaType(it.Type),
            Year:      it.Year,
            IMDbID:    it.IMDbID,
        })
    }
    return items, nil
}
```

#### Browser-Based Provider

There is no browser-based provider path. Providers must use an HTTP/JSON API;
browser automation (Selenium/Chrome) was removed and Letterboxd, MDBList and
TVDB lists are no longer supported.

### Provider Error Handling

Providers return errors and let the engine skip the list:

```go
func (p Robust) Fetch(ctx context.Context, listID string) ([]sync.Item, error) {
    if listID == "" {
        return nil, fmt.Errorf("robust: empty list id")
    }

    resp, err := p.client.Get(p.baseURL + "/lists/" + listID)
    if err != nil {
        return nil, fmt.Errorf("robust: fetch %s: %w", listID, err)
    }
    defer resp.Body.Close()

    switch resp.StatusCode {
    case http.StatusOK:
        // decode below
    case http.StatusNotFound:
        return nil, fmt.Errorf("robust: list %s not found", listID)
    case http.StatusForbidden:
        return nil, fmt.Errorf("robust: access denied to list %s", listID)
    default:
        return nil, fmt.Errorf("robust: status %d", resp.StatusCode)
    }

    // decode the body into []sync.Item
    return decodeItems(resp.Body)
}
```

## 🎬 Seerr API Integration

### Seerr Client

The Go client lives in `backend/internal/seerr`:

```go
type Client struct { /* base URL, API key, HTTP client */ }

func (c *Client) Ping(ctx context.Context) error
func (c *Client) Search(ctx context.Context, title, mediaType string, year int) (Result, error)
func (c *Client) Status(ctx context.Context, mediaID int, mediaType string) (Status, error)
func (c *Client) Request(ctx context.Context, mediaID int, mediaType string, is4K bool) (string, error)
```

### API Endpoints Used

| Endpoint | Method | Purpose |
|----------|--------|---------|
| `/api/v1/status` | GET | Health check and version info |
| `/api/v1/user` | GET | User management and requester setup |
| `/api/v1/search` | GET | Media search functionality |
| `/api/v1/movie/{id}` | GET | Movie details and status |
| `/api/v1/tv/{id}` | GET | TV series details and status |
| `/api/v1/request` | POST | Create new media requests |

### Request Headers

```http
X-Api-Key: your-api-key
X-Api-User: requester-user-id
Content-Type: application/json
```

### Search Algorithm

The search implementation uses weighted title similarity:

```text
score = base_similarity * year_multiplier
where year_multiplier is 2.0 for an exact year, 1.5 within ±1 year,
and 1.0 otherwise
```

### Request Payloads

#### Movie Request

```json
{
    "mediaType": "movie",
    "mediaId": 12345,
    "is4k": false,
    "serverId": 1,
    "profileId": 1
}
```

#### TV Series Request

```json
{
    "mediaType": "tv",
    "mediaId": 67890,
    "is4k": false,
    "serverId": 1,
    "profileId": 1,
    "seasons": [1, 2, 3]
}
```

## 🗄️ Database Schema

### Tables Overview

```sql
-- Lists configuration
CREATE TABLE lists (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    list_type TEXT NOT NULL,        -- Provider type (imdb, trakt, etc.)
    list_id TEXT NOT NULL,          -- Provider-specific list ID/URL
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(list_type, list_id)
);

-- Processed media tracking
CREATE TABLE synced_items (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    title TEXT NOT NULL,
    media_type TEXT NOT NULL,       -- "movie" or "tv"
    imdb_id TEXT,                   -- External reference
    overseerr_id INTEGER,           -- Internal Seerr ID
    status TEXT NOT NULL,           -- "requested", "available", "error"
    last_synced TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    error_message TEXT,             -- Error details if status = "error"
    year INTEGER,                   -- Release year
    provider_source TEXT            -- Which provider added this item
);

-- Automation settings
CREATE TABLE sync_interval (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    interval_hours REAL NOT NULL,  -- Supports decimal values
    updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
);

-- Sync history and statistics
CREATE TABLE sync_history (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    sync_started TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    sync_completed TIMESTAMP,
    items_processed INTEGER DEFAULT 0,
    items_requested INTEGER DEFAULT 0,
    items_skipped INTEGER DEFAULT 0,
    items_errored INTEGER DEFAULT 0,
    sync_mode TEXT DEFAULT 'manual'  -- 'manual', 'automated', 'dry_run'
);
```

### Database Operations

#### Core Methods

```go
// internal/store
func Open(path string) (*Store, error)              // opens and applies the schema
func (s *Store) Lists(ctx context.Context) ([]List, error)
func (s *Store) AddList(ctx context.Context, listType, listID, description string) (List, error)
func (s *Store) DeleteList(ctx context.Context, listType, listID string) error
func (s *Store) SaveSyncResult(ctx context.Context, result SyncResult) error
func (s *Store) SyncStats(ctx context.Context) (Stats, error)
func (s *Store) CleanupOldSyncResults(ctx context.Context, days int) (int, error)
```

#### Query Examples

```sql
-- Get items synced in last 24 hours
SELECT title, status, COUNT(*)
FROM synced_items
WHERE last_synced > datetime('now', '-24 hours')
GROUP BY status;

-- Find items needing re-sync
SELECT * FROM synced_items
WHERE status = 'error'
  AND last_synced < datetime('now', '-7 days');

-- Get provider statistics
SELECT provider_source, COUNT(*),
       SUM(CASE WHEN status = 'requested' THEN 1 ELSE 0 END) AS successful
FROM synced_items
GROUP BY provider_source;
```

## ⚙️ Configuration API

### Environment Variable Loading

```go
// internal/config
func Load() (Config, error)
```

`Config` carries the process settings: `Host`, `Port`, `DatabasePath`,
`EnvFile`, `APIToken`, `AllowedOrigins`, `DataDir`, `EngineEnabled`, `AuthMode`,
`TrustedProxies` and `OIDC`.

### Configuration Hierarchy

1. **Environment Variables** for process settings
2. **Database-backed settings** saved from the dashboard (secrets encrypted)
3. **Defaults**

### Encrypted Configuration

Settings secrets are encrypted with a Fernet-compatible cipher:

```go
// internal/secret
func NewCipher(key []byte) (*Cipher, error)
func (c *Cipher) Encrypt(plaintext []byte) (string, error)
func (c *Cipher) Decrypt(token string) ([]byte, error)
```

The key lives at `LISTS_SYNC_ENCRYPTION_KEY_FILE` (created on first run).

### List Configuration

On an empty `lists` table, startup imports the configured `*_LISTS` settings
once (`internal/listsimport`):

```text
IMDB_LISTS, TRAKT_LISTS, TRAKT_SPECIAL_LISTS, ANILIST_LISTS,
TMDB_LISTS, STEVENLU_LISTS, SIMKL_LISTS
```

## 📋 Data Structures

### Media Item Structure

```go
// internal/sync
type Item struct {
    Title     string // Required
    MediaType string // Required: "movie" or "tv"
    Year      int    // Optional: release year
    IMDbID    string // Optional: IMDb ID (tt1234567)
    Source    string // Provider name
}
```

### Search Result Structure

```go
// internal/seerr
type Result struct {
    ID          int
    MediaType   string // "movie" or "tv"
    Title       string // movies
    Name        string // TV shows
    ReleaseDate string
    FirstAirDate string
    Overview    string
    PosterPath  string
}
```

### Sync Result Structure

```go
// internal/sync
type Session struct {
    TotalItems       int
    RequestedItems   []Item
    AlreadyAvailable []Item
    AlreadyRequested []Item
    Errors           []ItemError
    SkippedItems     []Item
    SyncedLists      []string
}
```

### Configuration Structure

```go
// internal/settings
type Values struct {
    SeerrURL       string
    SeerrAPIKey    string
    SeerrUserID    string
    SyncInterval   float64
    AutomatedMode  bool
    Is4K           bool
    TraktSpecialLimit int
    GotifyURL      string
    GotifyToken    string

    Lists map[string][]string // imdb, trakt, trakt_special, anilist, tmdb, stevenlu, simkl
}
```

## ⚠️ Error Handling

### Error Values

Go code returns errors rather than throwing. Wrapped errors carry context:

```go
var ErrListNotFound = errors.New("list not found")

// in a provider
return nil, fmt.Errorf("imdb: fetch %q: %w", listID, err)
```

The API renders errors as JSON with a status code:

```json
{
  "detail": "list not found"
}
```

### Retry Logic

Provider and Seerr calls use bounded retries with backoff for transient
failures (timeouts, 429, 5xx). Permanent failures (400, 403, 404) are returned
immediately and recorded in sync history.

## 🔧 Extension Points

### Custom Provider Development

1. **Implement the provider interface:**
   ```go
   type MyService struct{ client *http.Client }

   func (p MyService) Fetch(ctx context.Context, listID string) ([]sync.Item, error) {
       // HTTP fetch and decode
   }
   ```

2. **Handle different input formats:**
   ```go
   func (p MyService) Fetch(ctx context.Context, listID string) ([]sync.Item, error) {
       if strings.HasPrefix(listID, "http") {
           return p.fetchFromURL(ctx, listID)
       }
       return p.fetchFromID(ctx, listID)
   }
   ```

3. **Register it and add its setting:**
   ```go
   // internal/provider/registry.go
   registry.Register("myservice", MyService{client: http.DefaultClient})

   // internal/listsimport parses MYSERVICE_LISTS into the lists table
   ```

### Custom Media Server Support

1. **Implement the client surface:**
   ```go
   type MediaServer interface {
       Search(ctx context.Context, title, mediaType string, year int) (Result, error)
       Status(ctx context.Context, mediaID int, mediaType string) (Status, error)
       Request(ctx context.Context, mediaID int, mediaType string, is4K bool) (string, error)
   }
   ```

2. **Wire it into the engine** in place of `*seerr.Client`.

### Notification Extensions

```go
type Notifier interface {
    SyncSummary(ctx context.Context, session sync.Session) error
    ErrorAlert(ctx context.Context, err error) error
    ItemRequested(ctx context.Context, item sync.Item) error
}
```

Gotify and web push are the built-in notifiers.

### Database Extensions

Add idempotent DDL to `internal/store/schema.go`; it is applied when the store
opens, so an existing database picks up new tables, columns and indexes.

## 📊 Monitoring and Metrics

### Signals

- **Sync duration**: recorded per session in sync history
- **Provider success rate**: derived from sync history `provider_source` + status
- **API response time**: visible in access logs

### Health Checks

```go
// GET /api/system/health
type Health struct {
    Database   bool   `json:"database"`
    LastSync   string `json:"last_sync,omitempty"`
    NextSync   string `json:"next_sync,omitempty"`
    Process    bool   `json:"process"`
    SyncStatus string `json:"sync_status"`
}
```
