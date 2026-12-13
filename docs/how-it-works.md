# 🔧 How ListSync Works - Complete Technical Guide

## Overview

ListSync is an automation tool that bridges your watchlists from various platforms (IMDb, Trakt, AniList, TMDB, Steven Lu) with your media server infrastructure (Seerr). This document provides comprehensive technical details about the tool's architecture, data flow, and implementation. It ships as one Go process that serves the API, the embedded frontend and the sync engine.

## 🏗️ Architecture Overview

### Core Components

All of these live in `backend/`:

1. **Service entrypoint (`cmd/listsync`)**: wires configuration, the store, the HTTP server and the sync engine
2. **Provider registry (`internal/provider`)**: HTTP/JSON clients for each supported list source
3. **REST API (`internal/api`)**: every `/api/**` route the dashboard uses, plus auth
4. **Store (`internal/store`)**: SQLite schema, migrations and queries
5. **Configuration (`internal/config`, `internal/settings`)**: environment plus database-backed settings, encrypted secrets
6. **Sync engine (`internal/sync`)**: scheduler, sessions, Seerr requests and reporting
7. **Web UI (`internal/webui`)**: the statically exported Nuxt app embedded in the binary

### Technology Stack

- **Go 1.27**: API, sync engine and embedded frontend in one static binary
- **Nuxt 3 static export**: the browser app, generated at build time and embedded
- **SQLite**: local database, schema owned by the Go service
- **net/http**: API transport and outbound HTTP for providers and Seerr
- **Fernet-compatible encryption**: protects stored credentials
- **Docker**: single-container deployment with supervisor running one program

## 🔄 Data Flow and Processing Pipeline

### 1. Initialization Phase

```mermaid
flowchart LR
    A[Startup] --> B[Ensure Data Directory]
    B --> C[Open SQLite and Apply Schema]
    D[Import *_LISTS settings on an empty lists table]
    C --> D
    D --> E[Start HTTP Server and Sync Engine]

    style A fill:#4CAF50
    style E fill:#2196F3
```

**Process Steps:**
- Creates necessary directories (`data/`)
- Opens SQLite and applies the schema idempotently:
  - `lists`: Stores configured list information
  - `synced_items`: Tracks processed media items and their status
  - `sync_interval`: Stores automation settings
- On an empty `lists` table, imports the `*_LISTS` settings once
- Starts the HTTP server and, unless disabled, the sync engine

### 2. Configuration and Authentication

```mermaid
flowchart TD
    A[Get Credentials] --> B{Environment Variables?}
    B -->|Yes| C[Load from ENV]
    B -->|No| D{Encrypted Config?}
    D -->|Yes| E[Load from File]
    D -->|No| F[Prompt User Input]
    C --> G[Validate API Connection]
    E --> G
    F --> G
    G --> H{Connection OK?}
    H -->|Yes| I[Set Requester User]
    H -->|No| J[Error: Invalid Config]
    I --> K[Ready to Sync]

    style C fill:#4CAF50
    style E fill:#FF9800
    style F fill:#2196F3
    style K fill:#4CAF50
    style J fill:#f44336
```

**Configuration Hierarchy:**
- **Environment Variables**: Docker/environment configuration for the process itself
- **Database Settings**: Seerr, list and notification settings saved from the dashboard, with secrets encrypted
- **API Validation**: Tests the Seerr connection before the engine starts

### 3. List Processing Pipeline

```mermaid
flowchart LR
    A[Fetch Media from Lists] --> B[IMDb Provider]
    A --> C[Trakt Provider]
    A --> D[AniList Provider]
    A --> E[TMDB Provider]
    A --> F[Steven Lu Provider]

    B --> G[Collect All Media]
    C --> G
    D --> G
    E --> G
    F --> G

    G --> H[Deduplicate by IMDb ID]
    H --> I[Return Unique Media]

    style A fill:#4CAF50
    style G fill:#FF9800
    style I fill:#2196F3
```

#### Provider Registry

Providers implement a common Go interface and are registered by name in
`internal/provider`:

```go
type Provider interface {
    Fetch(ctx context.Context, listID string) ([]sync.Item, error)
}
```

#### Provider-Specific Processing

**IMDb Provider (`internal/provider/imdb.go`)**:
- Handles multiple input formats: list IDs (ls/ur), chart names, full URLs
- Uses IMDb's public HTTP/JSON endpoints only — no browser
- Supports pagination for large lists
- Extracts: title, year, IMDb ID, media type

**Trakt Provider (`internal/provider/trakt.go`)**:
- Regular lists and watchlists over the Trakt API
- Special lists: `trending:movies`, `popular:shows`, `anticipated:movies`
- Configurable item limits for special lists

**AniList Provider (`internal/provider/anilist.go`)**:
- Resolves usernames and list URLs over the AniList GraphQL API

**TMDB Provider (`internal/provider/tmdb.go`)**:
- Fetches TMDB lists over the public API

**SIMKL Provider (`internal/provider/simkl.go`)**:
- Configured, but list fetching returns empty by design: the Simkl API exposes
  authenticated watchlists, not custom public lists

**StevenLu Provider (`internal/provider/stevenlu.go`)**:
- Fetches from the Steven Lu JSON endpoint

**Collections (`internal/provider/collections.go`)**:
- Reads the bundled catalogue (`data/popular-collections-revised.json`)

Letterboxd, MDBList and TVDB lists are no longer supported because they require
browser automation.

### 4. Media Search and Resolution

```mermaid
sequenceDiagram
    participant P as Process Media
    participant O as Seerr API
    participant M as Match Engine

    P->>O: Search by Title & Year
    O-->>P: Return Results (Page 1)

    loop For Each Result
        P->>M: Calculate Similarity
        M->>M: Levenshtein Distance
        M->>M: Apply Year Multiplier
        M-->>P: Similarity Score
    end

    P->>P: Check if More Pages
    alt Has More Pages
        P->>O: Fetch Next Page
        O-->>P: Return Results (Page N)
    end

    P->>P: Select Best Match
    alt Score > Threshold
        P-->>P: Return Match (ID + Score)
    else Score Too Low
        P-->>P: No Match Found
    end
```

#### Search Algorithm

The Seerr client implements sophisticated matching:

1. **Query Processing**: Strips years from titles, handles special characters
2. **Pagination**: Searches through multiple result pages
3. **Similarity Scoring**: Uses Levenshtein distance for title matching
4. **Year Weighting**:
   - Exact year match: 2x score multiplier
   - ±1 year: 1.5x score multiplier
   - No year data: Base similarity only
5. **Threshold Filtering**: Different thresholds for exact year matches vs. fuzzy matches

#### Scoring System

```
score = base_similarity * year_multiplier
min_similarity = 0.5 if exact_year_match else 0.7
```

### 5. Request Processing and Status Management

```mermaid
flowchart TD
    A[Sync Media to Seerr] --> B[Check Media Status]
    B --> C{Already Available?}
    C -->|Yes| D[Mark as Available]
    C -->|No| E{Already Requested?}
    E -->|Yes| F[Mark as Requested]
    E -->|No| G{Media Type?}

    G -->|Movie| H[Request Movie]
    G -->|TV| I[Get Season Count]
    I --> J[Request All Seasons]

    H --> K[Track Result]
    J --> K
    D --> K
    F --> K

    K --> L[Save to Database]
    L --> M{More Items?}
    M -->|Yes| B
    M -->|No| N[Sync Complete]

    style D fill:#4CAF50
    style F fill:#FF9800
    style H fill:#2196F3
    style J fill:#2196F3
    style N fill:#4CAF50
```

#### Status Checking

For each media item, the system:
1. Checks if already available in the media server
2. Verifies if already requested
3. Determines if request should be made
4. Handles different request types (movie vs. TV series)

#### TV Series Handling

- Automatically requests all available seasons
- Extracts season count from Seerr metadata
- Handles multi-season series appropriately

### 6. Database Persistence and Tracking

#### Schema Design

```sql
-- Lists table: Stores configured watchlists
CREATE TABLE lists (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    list_type TEXT NOT NULL,        -- imdb, trakt, anilist, etc.
    list_id TEXT NOT NULL,          -- List identifier or URL
    UNIQUE(list_type, list_id)
);

-- Synced items: Tracks processed media
CREATE TABLE synced_items (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    title TEXT NOT NULL,
    media_type TEXT NOT NULL,       -- movie or tv
    imdb_id TEXT,                   -- External identifier
    overseerr_id INTEGER,           -- Internal Seerr ID
    status TEXT,                    -- requested, available, etc.
    last_synced TIMESTAMP DEFAULT CURRENT_TIMESTAMP
);

-- Sync interval: Automation settings
CREATE TABLE sync_interval (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    interval_hours REAL NOT NULL   -- Supports decimal hours
);
```

#### Data Consistency

- **Deduplication**: Uses IMDb ID as primary deduplication key
- **State Tracking**: Prevents repeated requests for same content
- **Cleanup**: Automatic removal of old sync records (30+ days)
- **Conflict Resolution**: UPSERT operations for data consistency

## 🔁 Automation and Scheduling

### Automated Mode

When `AUTOMATED_MODE=true`:

```
startup → load settings → automated sync → wait for interval → repeat
```

#### Concurrency Model

- **HTTP server**: serves the dashboard and API
- **Sync engine**: one session at a time, triggered by the scheduler or the API
- **Scheduled syncs** serialise behind a running session rather than overlapping

#### Signal Handling

Graceful shutdown handling for:
- SIGINT (Ctrl+C)
- SIGTERM (Docker stop)
- Cleanup of resources and database connections

### Sync Intervals

- **Configurable**: Supports decimal hours (e.g., 0.5 = 30 minutes)
- **Persistent**: Stored in database between runs
- **Default**: 24 hours if not specified
- **Environment Override**: `SYNC_INTERVAL` environment variable

## 🛡️ Error Handling and Resilience

### Provider-Level Error Handling

- **Network Timeouts**: Bounded timeouts with retry logic
- **Rate Limiting**: Automatic backoff for 429 responses
- **Partial Failures**: Continue processing other lists if one fails

### API Error Handling

- **Connection Failures**: Retry with exponential backoff
- **Invalid Responses**: Graceful degradation and logging
- **Authentication Issues**: Clear error messages and re-authentication prompts

### Data Validation

- **Input Sanitization**: URL validation and format checking
- **Type Validation**: Ensures data consistency throughout pipeline
- **Schema Enforcement**: Database constraints prevent invalid data

## 🔐 Security and Privacy

### Credential Management

- **Encryption**: Fernet-compatible authenticated encryption for stored credentials
- **Environment Variables**: Support for secure environment-based configuration
- **No Hardcoding**: No credentials stored in code or logs
- **Key File**: `LISTS_SYNC_ENCRYPTION_KEY_FILE` (created on first run)

### Data Security

- **Local Storage**: All data kept locally in SQLite database
- **No External Transmission**: Credentials never sent to third parties
- **Secure Communication**: HTTPS for all external API calls
- **Minimal Data Collection**: Only necessary metadata stored

## 🎛️ Configuration System

### Configuration Hierarchy

1. **Environment Variables**: Process-level settings for containers and native runs
2. **Database Settings**: Saved from the dashboard; secrets encrypted at rest
3. **Defaults**: Applied when neither is set

### Environment Variables

```bash
# Required
OVERSEERR_URL=https://overseerr.example.com
OVERSEERR_API_KEY=your-api-key

# Optional
OVERSEERR_USER_ID=1                    # Default: 1
SYNC_INTERVAL=24                       # Default: 24 hours
AUTOMATED_MODE=true                    # Default: false
OVERSEERR_4K=false                     # Default: false
TRAKT_SPECIAL_ITEMS_LIMIT=20          # Default: 20

# Lists (comma-separated)
IMDB_LISTS=ls123456789,ur987654321
TRAKT_LISTS=12345,67890
TRAKT_SPECIAL_LISTS=trending:movies
ANILIST_LISTS=username
TMDB_LISTS=https://www.themoviedb.org/list/12345
STEVENLU_LISTS=stevenlu

# Process
LISTS_SYNC_ENGINE_ENABLED=true         # Default: true
LISTS_SYNC_AUTH_MODE=off               # off or forward
LISTS_SYNC_API_TOKEN=                  # Optional for scripts

# Notifications
GOTIFY_URL=https://gotify.example.com
GOTIFY_TOKEN=your_gotify_app_token
```

## 🔍 Monitoring and Notifications

### Gotify Integration

- **Webhook Support**: Real-time notifications via Gotify
- **Sync Summaries**: Detailed reports of sync operations
- **Error Notifications**: Immediate alerts for failures
- **Statistics**: Item counts and processing times

### Logging System

- **Structured Logging**: Comprehensive logging with different levels
- **File Output**: Persistent logs in `data/` directory
- **Console Output**: Colored terminal output for user feedback
- **Debug Mode**: Verbose logging for troubleshooting

## 🚀 Performance Optimizations

### Parallel Processing

- **Concurrent Requests**: The engine fetches list items with bounded concurrency
- **Batch Operations**: Database operations batched for efficiency
- **Connection Pooling**: Reused HTTP connections where possible

### Caching and Memoization

- **Search Result Caching**: Temporary caching of Seerr search results
- **Status Checking**: Skip recently checked items (48-hour window)
- **Database Indexing**: Optimized queries with proper indexes

### Resource Management

- **Provider HTTP client reuse**: one client per provider
- **Memory Management**: Explicit cleanup of large data structures
- **Network Optimization**: Request batching and connection reuse

## 🔧 Development and Extensibility

### Provider Development

To add a new list provider:

```go
// internal/provider/newservice.go
type NewService struct{ client *http.Client }

func (p NewService) Fetch(ctx context.Context, listID string) ([]sync.Item, error) {
    // Return items with title, year, media type and IMDb ID where available.
}
```

Register it in the registry, add its `*_LISTS` setting, and add fixture tests.

### API Client Extension

The Seerr client can be extended for other media servers by:
1. Implementing the same interface
2. Adapting the search and request methods
3. Maintaining the same return data structure

### Database Schema Evolution

- **Migration Support**: Built-in schema upgrade capabilities
- **Backward Compatibility**: Maintains compatibility with existing data
- **Data Export**: SQLite allows easy data migration and backup

## 🐛 Debugging and Troubleshooting

### Debug Mode

The service logs structured records at INFO. There is no runtime log-level
environment variable; inspect the sync history and the service log, or build a
local binary with a lower level for more detail.

### Common Issues and Solutions

1. **Provider timeouts**: Reduce list size or sync interval
2. **API Rate Limits**: Adjust request intervals in config
3. **Seerr errors**: Verify the URL and API key in settings
4. **Database Locks**: Ensure only one ListSync process uses the database

### Log Analysis

Key log patterns to monitor:
- `"API connection successful"`: Confirms Seerr connectivity
- `"Found X items in Y list"`: Successful list processing
- `"Rate limited"`: API throttling detection
- `"Error fetching"`: Provider-specific failures

## 📊 Performance Metrics

### Benchmarks

Typical performance characteristics:
- **IMDb Lists**: 50-100 items per minute (depending on list size)
- **Trakt Lists**: 30-80 items per minute
- **API Requests**: Limited by Seerr rate limits (typically 10-20 req/sec)
- **Database Operations**: 1000+ operations per second on modern systems

### Scalability Considerations

- **List Size**: Efficiently handles lists with 1000+ items
- **Multiple Lists**: Processes multiple lists concurrently
- **Long-Running**: Designed for 24/7 automated operation
- **Resource Usage**: Typically <100MB RAM, minimal CPU when idle
