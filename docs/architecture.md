# Architecture Overview - ListSync System Design

This comprehensive architecture guide covers the technical design, system components, data flow, and deployment architecture of ListSync.

## 📋 Table of Contents

1. [System Overview](#system-overview)
2. [Core Components](#core-components)
3. [Data Flow Architecture](#data-flow-architecture)
4. [Deployment Architecture](#deployment-architecture)
5. [Security Architecture](#security-architecture)
6. [Performance Architecture](#performance-architecture)
7. [Monitoring & Observability](#monitoring--observability)
8. [Scalability Design](#scalability-design)
9. [Integration Points](#integration-points)
10. [Future Architecture](#future-architecture)

## 🏗️ System Overview

### High-Level Architecture

```mermaid
graph TB
    subgraph "ListSync Application"
        App[Go Service<br/>Port 4222<br/>API + embedded frontend + sync engine]
        DB[(SQLite<br/>Database)]
        Gotify[Gotify<br/>Notifications]

        App --> DB
        App --> Gotify
    end

    subgraph "External Services"
        IMDb[IMDb Lists]
        Trakt[Trakt Lists]
        AniList[AniList]
        TMDB[TMDB]
        StevenLu[Steven Lu Lists]
        Seerr[Seerr]
        GotifyServer[Gotify Server]
    end

    App --> IMDb
    App --> Trakt
    App --> AniList
    App --> TMDB
    App --> StevenLu
    App --> Seerr
    Gotify --> GotifyServer

    style App fill:#009688
    style DB fill:#003b57
```

### System Characteristics

| Aspect | Description |
|--------|-------------|
| **Architecture Pattern** | Single Go service with embedded static frontend |
| **Communication** | HTTP on one origin (4222), JSON API |
| **Data Storage** | SQLite, schema owned by the Go service |
| **Deployment** | One container running one process |
| **Scalability** | Multiple independent instances with separate data volumes |
| **Reliability** | Fault-tolerant with retry mechanisms |
| **Security** | Local data storage, encrypted credentials, optional OIDC |

## 🔧 Core Components

### Component Architecture

```mermaid
graph TB
    subgraph "Browser Layer"
        Nuxt[Nuxt 3 static application]
        Vue[Vue 3 Components]
        Tailwind[Tailwind CSS]
        Pinia[Pinia State Management]
    end

    subgraph "Go Service"
        HTTP[net/http Server<br/>API + embedded UI]
        Routes[API Routes]
        Middleware[Auth and CORS Middleware]
        Validation[Request Validation]
    end

    subgraph "Core Layer"
        SyncEngine[Sync Engine]
        Providers[Provider Registry]
        OverseerrClient[Seerr Client]
        NotificationService[Notification Service]
    end

    subgraph "Data Layer"
        SQLite[(SQLite Database)]
        Cache[Memory Cache]
        Logs[Structured Logs]
    end

    subgraph "External Layer"
        ExternalAPIs[External HTTP APIs]
    end

    Nuxt --> HTTP
    Vue --> Pinia
    HTTP --> SyncEngine
    SyncEngine --> Providers
    SyncEngine --> OverseerrClient
    SyncEngine --> SQLite
    Providers --> ExternalAPIs

    style Nuxt fill:#42b883
    style HTTP fill:#009688
    style SyncEngine fill:#3776ab
    style SQLite fill:#003b57
```

### 1. Sync Engine

**Purpose**: Central orchestration that manages the entire sync process in-process.

**Key Responsibilities**:
- List fetching and processing
- Media item resolution and matching
- Seerr API integration
- Database operations
- Error handling and retry logic

**Architecture**:
```go
type Engine struct {
    providers   *provider.Registry
    overseerr   *seerr.Client
    store       *store.Store
    notifier    *notify.Service
}

func (e *Engine) Run(ctx context.Context, list store.List) error {
    items, err := e.providers.Fetch(ctx, list.Type, list.ID)
    if err != nil {
        return err
    }
    return e.processItems(ctx, items, list)
}
```

**Key Features**:
- **Concurrent Fetching**: Bounded concurrency across lists and items
- **Error Recovery**: Automatic retry with exponential backoff
- **Progress Tracking**: Real-time sync progress monitoring
- **Resource Management**: Memory and CPU optimization

### 2. List Provider System

**Purpose**: Modular system for fetching media from different list sources.

**Provider Architecture**:
```mermaid
graph TD
    ProviderInterface[Provider Interface] --> IMDBProvider[IMDb Provider]
    ProviderInterface --> TraktProvider[Trakt Provider]
    ProviderInterface --> AniListProvider[AniList Provider]
    ProviderInterface --> TMDBProvider[TMDB Provider]
    ProviderInterface --> SIMKLProvider[SIMKL Provider]
    ProviderInterface --> StevenLuProvider[Steven Lu Provider]
    ProviderInterface --> CollectionsProvider[Collections Provider]

    IMDBProvider --> HTTPClient[HTTP Client]
    TraktProvider --> HTTPClient
    AniListProvider --> HTTPClient
    TMDBProvider --> HTTPClient
    SIMKLProvider --> HTTPClient
    StevenLuProvider --> HTTPClient
    CollectionsProvider --> Catalogue[(Bundled JSON catalogue)]

    style ProviderInterface fill:#4CAF50
    style HTTPClient fill:#2196F3
```

**Provider Interface**:
```go
type Provider interface {
    // Fetch returns the media items in one list.
    Fetch(ctx context.Context, listID string) ([]sync.Item, error)
}
```

**Provider Types**:

| Provider | Method | Technology | Notes |
|----------|--------|------------|-------|
| **IMDb** | HTTP/JSON | net/http | Charts and lists, no browser |
| **Trakt** | API | HTTP Client | Regular lists and special shortcuts |
| **AniList** | GraphQL | HTTP Client | Anime lists |
| **TMDB** | API | HTTP Client | TMDB lists |
| **SIMKL** | API | HTTP Client | List fetch returns empty by design |
| **Steven Lu** | API | HTTP Client | No limits |
| **Collections** | Local | Bundled catalogue | No network |

Letterboxd, MDBList and TVDB lists are no longer supported: they require
browser automation, which the service does not ship.

### 3. Go API Server

**Purpose**: HTTP service providing system control, data access and the embedded dashboard.

**API Architecture**:
```mermaid
graph TB
    Client[Browser or API Client] --> Router[net/http Router]

    Router --> SystemEndpoints[System Endpoints<br/>/api/system/*]
    Router --> ListEndpoints[List Endpoints<br/>/api/lists/*]
    Router --> SyncEndpoints[Sync Endpoints<br/>/api/sync/*]
    Router --> StatsEndpoints[Stats Endpoints<br/>/api/stats/*]
    Router --> ConfigEndpoints[Config Endpoints<br/>/api/config/*]
    Router --> WebUI[Embedded static frontend]

    SystemEndpoints --> Store[(Store)]
    ListEndpoints --> Store
    SyncEndpoints --> SyncEngine[Sync Engine]
    StatsEndpoints --> Store
    ConfigEndpoints --> Store

    style Router fill:#4CAF50
    style Store fill:#FF9800
    style SyncEngine fill:#2196F3
```

**API Features**:
- **RESTful Design**: Standard HTTP methods and status codes
- **Request Validation**: Typed decoding and validation
- **Error Handling**: Consistent JSON error responses
- **Public Routes**: `/api/system/health` and `/api/config/public`
- **Auth**: optional bearer token, forward-auth headers, native OIDC
- **CORS Support**: Opt-in cross-origin resource sharing

**Key Endpoints**:
```text
# System endpoints
GET /api/system/health
GET /api/system/database/test
GET /api/config/public

# List management
GET /api/lists
POST /api/lists
PATCH /api/lists/{type}/{id}/user
DELETE /api/lists/{type}/{id}

# Sync operations
POST /api/sync/trigger
GET /api/sync/status
POST /api/sync/single

# Analytics
GET /api/stats/sync
GET /api/sync-history
```

### 4. Nuxt 3 Frontend

**Purpose**: Modern web interface for system management and monitoring.

**Frontend Architecture**:
```mermaid
graph TB
    User[User] --> Browser[Browser]
    Browser --> NuxtApp[Nuxt 3 App]

    NuxtApp --> Pages[Pages]
    NuxtApp --> Components[Components]
    NuxtApp --> Composables[Composables]
    NuxtApp --> Stores[Pinia Stores]
    NuxtApp --> Services[API Services]

    Pages --> Dashboard[Dashboard]
    Pages --> Lists[Lists Management]
    Pages --> Sync[Sync Operations]
    Pages --> History[Sync History]
    Pages --> Settings[Settings]

    Components --> UI[UI Components]
    Components --> Features[Feature Components]
    Components --> Layout[Layout Components]

    Composables --> API[API Composable]
    Composables --> Realtime[Realtime Composable]
    Composables --> Theme[Theme Composable]

    Stores --> ListsStore[Lists Store]
    Stores --> SyncStore[Sync Store]
    Stores --> UIStore[UI Store]

    Services --> APIClient[API Client]
    Services --> WebSocket[WebSocket Client]

    APIClient --> GoAPI[Go API on 4222]
    WebSocket --> GoAPI

    style NuxtApp fill:#42b883
    style Pages fill:#4CAF50
    style Components fill:#2196F3
    style Stores fill:#FF9800
```

**Frontend Features**:
- **Reactive UI**: Real-time updates with Vue 3 reactivity
- **Responsive Design**: Mobile-first responsive layout
- **Theme Support**: Light/dark mode with system detection
- **State Management**: Centralized state with Pinia
- **Type Safety**: Full TypeScript support
- **Performance**: Code splitting and lazy loading

### 5. Database Layer

**Purpose**: Persistent storage for configuration, sync history, and analytics.

**Database Schema**:
```mermaid
erDiagram
    LISTS {
        int id PK
        string list_type
        string list_id
        string list_url
        string description
        int item_count
        datetime last_synced
        string status
        boolean auto_sync
        string priority
        int item_limit
        datetime created_at
        datetime updated_at
    }

    SYNCED_ITEMS {
        int id PK
        string title
        int year
        string media_type
        string imdb_id
        int overseerr_id
        string status
        string provider_source
        datetime last_synced
        string error_message
    }

    SYNC_HISTORY {
        int id PK
        datetime sync_started
        datetime sync_completed
        int items_processed
        int items_requested
        int items_skipped
        int items_errored
        string sync_mode
    }

    SYNC_INTERVAL {
        int id PK
        float interval_hours
        datetime updated_at
    }

    LISTS ||--o{ SYNCED_ITEMS : "has many"
    SYNC_HISTORY ||--o{ SYNCED_ITEMS : "tracks"
```

**Database Features**:
- **ACID Compliance**: Reliable transactions
- **Single writer**: the Go service owns all database access
- **Indexing**: Optimized queries with proper indexes
- **Migrations**: Applied idempotently when the store opens
- **Backup**: Regular backup and recovery

## 🔄 Data Flow Architecture

### Sync Operation Flow

```mermaid
sequenceDiagram
    participant User
    participant Frontend
    participant API
    participant SyncEngine
    participant Providers
    participant Seerr
    participant Database

    User->>Frontend: Trigger Sync
    Frontend->>API: POST /api/sync/trigger
    API->>SyncEngine: Start Sync Process

    SyncEngine->>Database: Get Active Lists
    Database-->>SyncEngine: Return Lists

    loop For Each List
        SyncEngine->>Providers: Fetch Items
        Providers-->>SyncEngine: Return Items

        loop For Each Item
            SyncEngine->>Seerr: Check Item Status
            Seerr-->>SyncEngine: Return Status

            alt Item Not Available
                SyncEngine->>Seerr: Request Item
                Seerr-->>SyncEngine: Confirmation
            end

            SyncEngine->>Database: Save Item Status
        end
    end

    SyncEngine->>Database: Update Sync History
    SyncEngine->>API: Sync Complete
    API->>Frontend: Status Update
    Frontend->>User: Show Results
```

### List Processing Pipeline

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

### Request Processing Flow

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

## 🐳 Deployment Architecture

### Container Architecture

```mermaid
graph TB
    subgraph Container["ListSync Docker Container"]
        Supervisor[Supervisor Process Manager]

        subgraph Services["Services"]
            App[Go Service<br/>:4222<br/>API + embedded frontend + sync engine]
        end

        subgraph Resources["Resources"]
            SQLite[(SQLite Database<br/>/data)]
        end

        Supervisor --> App
        App --> SQLite
    end

    subgraph Volumes["Volume Mounts"]
        DataVol[./data:/usr/src/app/data]
        EnvVol[./.env:/usr/src/app/.env]
    end

    SQLite -.-> DataVol

    style Container fill:#e3f2fd
    style Services fill:#bbdefb
    style Resources fill:#90caf9
    style Volumes fill:#fff3e0
```

### Multi-Instance Deployment

Each instance owns its own data volume; do not load-balance instances over a
shared database.

```mermaid
graph TB
    subgraph "Instance 1"
        Container1[ListSync Container]
        Data1[Data Volume 1]
        Overseerr1[Seerr Instance 1]
    end

    subgraph "Instance 2"
        Container2[ListSync Container]
        Data2[Data Volume 2]
        Overseerr2[Seerr Instance 2]
    end

    subgraph "Instance 3"
        Container3[ListSync Container]
        Data3[Data Volume 3]
    end

    Container1 --> Data1
    Container1 --> Overseerr1
    Container2 --> Data2
    Container2 --> Overseerr2
    Container3 --> Data3

    style Container1 fill:#2196F3
    style Container2 fill:#2196F3
    style Container3 fill:#2196F3
```

### Production Deployment Stack

```mermaid
graph TB
    subgraph "External Layer"
        Internet[Internet]
    end

    subgraph "Proxy Layer"
        Proxy[Reverse Proxy<br/>TLS termination]
    end

    subgraph "Application Layer"
        App[Go Service<br/>:4222]
    end

    subgraph "Data Layer"
        DB[(SQLite Database<br/>./data volume)]
        Storage[Image Cache<br/>./data volume]
    end

    subgraph "External Services"
        Seerr[Seerr]
        Providers[List Providers]
    end

    Internet --> Proxy
    Proxy --> App
    App --> DB
    App --> Storage
    App --> Seerr
    App --> Providers

    style Proxy fill:#4CAF50
    style App fill:#2196F3
    style DB fill:#FF9800
```

## 🔐 Security Architecture

### Security Layers

```mermaid
graph TB
    subgraph "Network Security"
        Firewall[Firewall Rules]
        VPN[VPN Access]
        DDoS[DDoS Protection]
    end

    subgraph "Application Security"
        HTTPS[HTTPS/TLS]
        CORS[CORS Policy]
        Auth[Authentication]
        Validation[Input Validation]
    end

    subgraph "Data Security"
        Encryption[Data Encryption]
        Backup[Secure Backups]
        Access[Access Control]
    end

    subgraph "Container Security"
        Images[Secure Images]
        Secrets[Secret Management]
        Scanning[Vulnerability Scanning]
    end

    Firewall --> HTTPS
    VPN --> Auth
    DDoS --> CORS
    HTTPS --> Encryption
    CORS --> Backup
    Auth --> Access
    Validation --> Images
    Encryption --> Secrets
    Backup --> Scanning

    style Firewall fill:#f44336
    style HTTPS fill:#4CAF50
    style Encryption fill:#FF9800
    style Images fill:#2196F3
```

### Security Features

| Layer | Feature | Implementation |
|-------|---------|----------------|
| **Network** | Firewall | iptables/ufw rules |
| **Network** | VPN | WireGuard/OpenVPN |
| **Network** | DDoS | CloudFlare/AWS Shield |
| **Application** | HTTPS | Let's Encrypt/SSL certificates |
| **Application** | CORS | Configurable origin policies |
| **Application** | Auth | Bearer token, forward-auth headers or OIDC |
| **Application** | Validation | Typed JSON decoding and validation |
| **Data** | Encryption | Fernet-compatible secret encryption |
| **Data** | Backup | Encrypted backups |
| **Data** | Access | File permissions |
| **Container** | Images | Security scanning |
| **Container** | Secrets | Docker secrets |
| **Container** | Scanning | Trivy/Clair |

## ⚡ Performance Architecture

### Performance Optimization Strategy

```mermaid
graph TB
    subgraph "Caching Layer"
        MemoryCache[In-memory provider cache]
        ImageCache[On-disk image cache]
    end

    subgraph "Processing Layer"
        Concurrent[Bounded concurrent fetches]
        Context[Context cancellation]
    end

    subgraph "Database Layer"
        Indexes[Database Indexes]
        Batched[Batched writes]
    end

    subgraph "Network Layer"
        KeepAlive[HTTP Keep-Alive]
        Pooling[Connection Pooling]
        Timeouts[Bounded timeouts]
    end

    Concurrent --> Indexes
    MemoryCache --> Concurrent
    ImageCache --> KeepAlive
    Batched --> Pooling
    Context --> Timeouts
    Indexes --> KeepAlive
    Pooling --> Timeouts

    style MemoryCache fill:#4CAF50
    style Concurrent fill:#2196F3
    style Indexes fill:#FF9800
    style KeepAlive fill:#9C27B0
```

### Performance Metrics

| Component | Metric | Target | Monitoring |
|-----------|--------|--------|------------|
| **API Response** | Response time | < 200ms | Service logs |
| **Database** | Query time | < 50ms | SQLite file size and history |
| **Sync Operations** | Items/minute | > 100 | Sync history |
| **Memory Usage** | RAM usage | < 1GB | Docker stats |
| **CPU Usage** | CPU usage | < 50% | System metrics |
| **Disk I/O** | I/O wait | < 5% | iostat |

### Caching Strategy

The service caches poster and avatar images on disk under `LISTS_SYNC_DATA_DIR`
(managed via `/api/images/cache/*`). Provider responses are cached in memory
for the duration of a sync run. There is no external cache tier.

## 📊 Monitoring & Observability

### Health and Logs

The service exposes:

- `GET /api/system/health`: database reachability, last/next sync and sync status
- `GET /healthz`: process liveness
- `/api/logs/*`: live log tail and structured entries for the dashboard

Logs are Go `log/slog` records written to stdout, which the container surfaces
via `docker compose logs`. The image healthcheck polls `/api/system/health`.

### Key Metrics

#### Application Signals
- **Sync Success Rate**: from sync history and `/api/stats/sync`
- **Items Processed**: per session and per provider source
- **Request Success Rate**: successful Seerr requests in each session
- **Average Processing Time**: session duration and item counts
- **Error Rate**: failed items and errors recorded in sync history
- **Database size**: the SQLite file under `LISTS_SYNC_DATA_DIR`

### Logging Strategy

The service uses Go's structured `log/slog` logger. Messages carry key/value
attributes and are emitted to stdout:

```
time=2026-01-01T12:00:00Z level=INFO msg="ListSync Go API listening" addr=0.0.0.0:4222
time=2026-01-01T12:00:01Z level=WARN msg="sync engine not started" error="..."
```

## 📈 Scalability Design

### Horizontal Scaling

ListSync is a single-writer application: each instance owns its own SQLite
database. Scale by running independent instances with separate data volumes
(for example, one per Seerr server or region); do not point two instances at
the same database.

```mermaid
graph TB
    subgraph "Instance 1"
        Instance1[ListSync Instance 1<br/>Lists: IMDb, Trakt]
        DB1[(data volume 1)]
    end

    subgraph "Instance 2"
        Instance2[ListSync Instance 2<br/>Lists: AniList, TMDB]
        DB2[(data volume 2)]
    end

    subgraph "External Services"
        Overseerr1[Seerr Instance 1]
        Overseerr2[Seerr Instance 2]
        Providers[External Providers]
    end

    Instance1 --> DB1
    Instance2 --> DB2

    Instance1 --> Overseerr1
    Instance2 --> Overseerr2

    Instance1 --> Providers
    Instance2 --> Providers

    style Instance1 fill:#2196F3
    style Instance2 fill:#2196F3
```

### Vertical Scaling

```mermaid
graph TB
    subgraph "Resource Scaling"
        CPU[CPU Scaling<br/>More Cores]
        Memory[Memory Scaling<br/>More RAM]
        Storage[Storage Scaling<br/>SSD/NVMe]
        Network[Network Scaling<br/>Higher Bandwidth]
    end

    subgraph "Performance Tuning"
        Parallel[Concurrent Fetching]
        Cache[Image Cache]
        Database[Database Tuning<br/>Query Optimization]
        Async[Non-blocking I/O]
    end

    CPU --> Parallel
    Memory --> Cache
    Storage --> Database
    Network --> Async

    Parallel --> Performance[Improved Performance]
    Cache --> Performance
    Database --> Performance
    Async --> Performance

    style CPU fill:#4CAF50
    style Memory fill:#2196F3
    style Storage fill:#FF9800
    style Network fill:#9C27B0
```

## 🔗 Integration Points

### External Service Integration

```mermaid
graph TB
    subgraph "ListSync Core"
        SyncEngine[Sync Engine]
        API[API Layer]
        Frontend[Web Frontend]
    end

    subgraph "Media Services"
        Seerr[Seerr]
        Plex[Plex Media Server]
        Jellyfin[Jellyfin Media Server]
        Emby[Emby Media Server]
    end

    subgraph "List Providers"
        IMDb[IMDb]
        Trakt[Trakt.tv]
        AniList[AniList]
        TMDB[TMDB]
        StevenLu[Steven Lu]
    end

    subgraph "Notification Services"
        Gotify[Gotify]
        Slack[Slack]
        Email[Email/SMTP]
        Pushover[Pushover]
    end

    subgraph "Monitoring Services"
        Prometheus[Prometheus]
        Grafana[Grafana]
        ELK[ELK Stack]
    end

    SyncEngine --> Seerr
    SyncEngine --> Plex
    SyncEngine --> Jellyfin
    SyncEngine --> Emby

    SyncEngine --> IMDb
    SyncEngine --> Trakt
    SyncEngine --> AniList
    SyncEngine --> TMDB
    SyncEngine --> StevenLu

    SyncEngine --> Gotify
    SyncEngine --> Slack
    SyncEngine --> Email
    SyncEngine --> Pushover

    API --> Prometheus
    API --> Grafana
    API --> ELK

    style SyncEngine fill:#4CAF50
    style Seerr fill:#2196F3
    style IMDb fill:#FF9800
    style Gotify fill:#9C27B0
    style Prometheus fill:#f44336
```

### API Integration Examples

#### Home Assistant Integration
```yaml
# configuration.yaml
shell_command:
  trigger_listsync: "curl -X POST http://listsync:4222/api/sync/trigger"

sensor:
  - platform: command_line
    name: "ListSync Status"
    command: 'curl -s http://listsync:4222/api/system/health | jq -r .sync_status'
    scan_interval: 300

automation:
  - alias: "Trigger ListSync on Plex Update"
    trigger:
      platform: state
      entity_id: sensor.plex_media_server
    action:
      service: shell_command.trigger_listsync
```

#### Plex Integration
```python
# plex-trigger.py — external client, triggers a sync after a watchlist change
import requests

def trigger_listsync():
    requests.post(
        'http://listsync:4222/api/sync/trigger',
        headers={'Authorization': 'Bearer YOUR_TOKEN'},
        timeout=10,
    )
```

## 🚀 Future Architecture

### Planned Enhancements

#### Microservices Architecture
```mermaid
graph TB
    subgraph "API Gateway"
        Gateway[Kong/Envoy Gateway]
    end

    subgraph "Core Services"
        SyncService[Sync Service]
        ListService[List Service]
        AnalyticsService[Analytics Service]
        NotificationService[Notification Service]
    end

    subgraph "Provider Services"
        IMDBService[IMDb Service]
        TraktService[Trakt Service]
        TMDBService[TMDB Service]
    end

    subgraph "Data Services"
        DatabaseService[Database Service]
        CacheService[Cache Service]
        QueueService[Queue Service]
    end

    Gateway --> SyncService
    Gateway --> ListService
    Gateway --> AnalyticsService
    Gateway --> NotificationService

    SyncService --> IMDBService
    SyncService --> TraktService
    SyncService --> TMDBService

    SyncService --> DatabaseService
    SyncService --> CacheService
    SyncService --> QueueService

    style Gateway fill:#4CAF50
    style SyncService fill:#2196F3
    style IMDBService fill:#FF9800
    style DatabaseService fill:#9C27B0
```

#### Event-Driven Architecture
```mermaid
graph TB
    subgraph "Event Sources"
        SyncEvents[Sync Events]
        UserEvents[User Events]
        SystemEvents[System Events]
    end

    subgraph "Event Bus"
        EventBus[Apache Kafka/RabbitMQ]
    end

    subgraph "Event Handlers"
        SyncHandler[Sync Event Handler]
        NotificationHandler[Notification Handler]
        AnalyticsHandler[Analytics Handler]
        AuditHandler[Audit Handler]
    end

    subgraph "Event Stores"
        EventStore[Event Store]
        AuditLog[Audit Log]
    end

    SyncEvents --> EventBus
    UserEvents --> EventBus
    SystemEvents --> EventBus

    EventBus --> SyncHandler
    EventBus --> NotificationHandler
    EventBus --> AnalyticsHandler
    EventBus --> AuditHandler

    SyncHandler --> EventStore
    NotificationHandler --> EventStore
    AnalyticsHandler --> EventStore
    AuditHandler --> AuditLog

    style EventBus fill:#4CAF50
    style SyncHandler fill:#2196F3
    style EventStore fill:#FF9800
    style AuditLog fill:#9C27B0
```

### Technology Roadmap

#### Short Term (3-6 months)
- **Enhanced Monitoring**: Prometheus + Grafana integration
- **Better Error Handling**: Structured error responses
- **Performance Optimization**: Caching and async improvements
- **Security Enhancements**: Authentication and authorization

#### Medium Term (6-12 months)
- **Microservices Migration**: Service decomposition
- **Event-Driven Architecture**: Async event processing
- **Multi-Tenant Support**: Isolated user environments
- **Advanced Analytics**: ML-powered insights

#### Long Term (12+ months)
- **Cloud-Native Deployment**: Kubernetes optimization
- **AI/ML Integration**: Smart recommendations
- **Global Distribution**: CDN and edge computing
- **Enterprise Features**: Advanced security and compliance

---

This comprehensive architecture guide provides a complete technical overview of ListSync's system design. For implementation details, see the [API Reference](api-reference.md) and [Contributing Guide](contributing.md).
