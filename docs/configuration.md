# Configuration Guide - Complete ListSync Configuration

This comprehensive configuration guide covers all settings, options, and advanced configurations for ListSync.

## 📋 Table of Contents

1. [Quick Start Configuration](#quick-start-configuration)
2. [Core Configuration](#core-configuration)
3. [List Provider Configuration](#list-provider-configuration)
4. [Advanced Settings](#advanced-settings)
5. [Security Configuration](#security-configuration)
6. [Network Configuration](#network-configuration)
7. [Performance Tuning](#performance-tuning)
8. [Configuration Examples](#configuration-examples)
9. [Troubleshooting Configuration](#troubleshooting-configuration)

## 🚀 Quick Start Configuration

### Minimal Working Setup

```mermaid
flowchart LR
    Start[Start Configuration] --> Basic[Basic Settings]
    Basic --> Seerr[Seerr Connection]
    Seerr --> List[Add First List]
    List --> Test[Test Configuration]
    Test --> Success[✅ Ready!]

    style Start fill:#4CAF50
    style Success fill:#4CAF50
    style Seerr fill:#2196F3
```

**Essential Configuration:**
```bash
# Copy the sample environment file
cp envsample.txt .env

# Edit with your details
OVERSEERR_URL=https://your-overseerr-url.com
OVERSEERR_API_KEY=your_api_key_here

# Add at least one list
IMDB_LISTS=top
```

**Getting Your API Key:**
1. Log into your Seerr instance
2. Go to Settings → General → API Key
3. Copy the API key and add it to your `.env` file

## ⚙️ Core Configuration

### Seerr Connection (Required)

| Variable | Description | Required | Default | Example |
|----------|-------------|----------|---------|---------|
| `OVERSEERR_URL` | Your Seerr server URL | ✅ | - | `https://overseerr.example.com` |
| `OVERSEERR_API_KEY` | API key from Seerr settings | ✅ | - | `abc123...` |
| `OVERSEERR_USER_ID` | User ID for making requests | ❌ | `1` | `1` |
| `OVERSEERR_4K` | Send requests as 4K to Seerr | ❌ | `false` | `true` |

**URL Format Examples:**
```bash
# Correct formats
OVERSEERR_URL=http://192.168.1.100:5055
OVERSEERR_URL=https://overseerr.yourdomain.com
OVERSEERR_URL=http://overseerr:5055  # Docker container name

# Incorrect (missing protocol)
OVERSEERR_URL=overseerr.yourdomain.com  # ❌
```

### Sync Behavior Configuration

| Variable | Description | Required | Default | Example |
|----------|-------------|----------|---------|---------|
| `SYNC_INTERVAL` | Hours between automatic syncs | ❌ | `24` | `6` (6 hours) |
| `AUTOMATED_MODE` | Enable automatic syncing | ❌ | `true` | `false` |

**Sync Interval Examples:**
```bash
SYNC_INTERVAL=24    # Once per day
SYNC_INTERVAL=12    # Twice per day  
SYNC_INTERVAL=6     # Every 6 hours
SYNC_INTERVAL=1     # Every hour
SYNC_INTERVAL=0.5   # Every 30 minutes (minimum recommended)
SYNC_INTERVAL=0     # Manual sync only
```

**Automated Mode Settings:**
```bash
# Enable automated syncing
AUTOMATED_MODE=true

# Disable automated syncing (manual only)
AUTOMATED_MODE=false
```

## 📚 List Provider Configuration

### Configuration Workflow

```mermaid
flowchart TD
    Start[Configure List Providers] --> Choose[Choose Provider Type]

    Choose -->|IMDb| IMDB[IMDb Configuration<br/>- Charts<br/>- User Lists<br/>- Watchlists]
    Choose -->|Trakt| Trakt[Trakt Configuration<br/>- Regular Lists<br/>- Special Collections]
    Choose -->|AniList| AniList[AniList Configuration<br/>- Anime Lists]
    Choose -->|TMDB| TMDB[TMDB Configuration<br/>- Lists]
    Choose -->|Steven Lu| StevenLu[Steven Lu Configuration<br/>- Popular Movies]

    IMDB --> IMDBFormat[Format Examples<br/>IMDB_LISTS=top,ls123,ur456]
    Trakt --> TraktFormat[Format Examples<br/>TRAKT_LISTS=123,456<br/>TRAKT_SPECIAL_LISTS=trending:movies]
    AniList --> AniListFormat[Format Examples<br/>ANILIST_LISTS=username]
    TMDB --> TMDBFormat[Format Examples<br/>TMDB_LISTS=https://www.themoviedb.org/list/123]
    StevenLu --> StevenLuFormat[Format Examples<br/>STEVENLU_LISTS=stevenlu]

    IMDBFormat --> Validate[Validate Configuration]
    TraktFormat --> Validate
    AniListFormat --> Validate
    TMDBFormat --> Validate
    StevenLuFormat --> Validate

    Validate --> Valid{Valid?}
    Valid -->|No| Fix[Fix Format Issues]
    Valid -->|Yes| Test[Test List Access]

    Fix --> Validate
    Test --> Success[✅ Configuration Complete]

    style Start fill:#4CAF50
    style Success fill:#4CAF50
    style Validate fill:#FF9800
```

### IMDb Lists

#### Supported List Types

| Type | Format | Description | Example |
|------|--------|-------------|---------|
| **Charts** | `chart_name` | Built-in IMDb charts | `top`, `boxoffice` |
| **User Lists** | `ls` + ID | Public IMDb lists | `ls123456789` |
| **Watchlists** | `ur` + ID | User watchlists | `ur987654321` |
| **Full URLs** | Complete URL | Any IMDb list URL | `https://www.imdb.com/list/ls123456789` |

#### Configuration Examples
```bash
# Single chart
IMDB_LISTS=top

# Multiple charts
IMDB_LISTS=top,boxoffice,moviemeter,tvmeter

# User lists
IMDB_LISTS=ls123456789,ls987654321

# Mixed types
IMDB_LISTS=top,ls123456789,ur987654321

# Full URLs
IMDB_LISTS=https://www.imdb.com/list/ls123456789,https://www.imdb.com/chart/top
```

#### Available Charts
- `top` - IMDb Top 250 Movies
- `boxoffice` - Box Office
- `moviemeter` - Most Popular Movies
- `tvmeter` - Most Popular TV Shows

#### Advanced IMDb Options
```bash
# Item limits (optional)
IMDB_ITEM_LIMIT=100

# Custom user agent (optional)
IMDB_USER_AGENT="ListSync/1.0"

# Optional browser fallback seed/fallback (only when IMDb's AWS WAF blocks direct HTTP)
IMDB_BROWSER_WS=ws://sockpuppetbrowser:3000/
```

IMDb uses its public HTTP/JSON pages by default. Datacenter IPs are sometimes
served an AWS WAF challenge (HTTP 202) instead. Configuring a Chrome DevTools
Protocol browser (for example `sockpuppetbrowser`) lets the provider retry a
blocked fetch in that browser, which solves the challenge with a desktop
User-Agent. Set it from the dashboard as `imdb_browser_ws` (the API stores it
in the database); that setting takes precedence. `IMDB_BROWSER_WS` seeds the
setting when migrating `.env` values and acts as the fallback when no database
setting exists. It is off by default, the browser runs outside this image, and
only one browser fetch runs at a time.

### Trakt Lists

#### Regular Lists
```bash
# Numeric IDs from Trakt URLs
TRAKT_LISTS=123456,789012,345678

# Full URLs also supported
TRAKT_LISTS=https://trakt.tv/lists/123456,https://trakt.tv/users/username/lists/watchlist
```

#### Special Collections
```bash
# Trending and popular content
TRAKT_SPECIAL_LISTS=trending:movies,popular:shows,anticipated:movies

# Set item limit for special lists
TRAKT_SPECIAL_ITEMS_LIMIT=50
```

#### Special List Categories

| Category | Movies | TV Shows |
|----------|--------|----------|
| **Trending** | `trending:movies` | `trending:shows` |
| **Popular** | `popular:movies` | `popular:shows` |
| **Anticipated** | `anticipated:movies` | `anticipated:shows` |
| **Watched** | `watched:movies` | `watched:shows` |
| **Favorited** | `favorited:movies` | `favorited:shows` |

#### Advanced Trakt Options
```bash
# API key for authenticated requests (optional)
TRAKT_API_KEY=your_trakt_api_key

# Client ID for Trakt API (optional)
TRAKT_CLIENT_ID=your_client_id

# Rate limiting (requests per minute)
TRAKT_RATE_LIMIT=60
```

### Letterboxd Lists

Letterboxd lists are **no longer supported**. They require browser automation,
which ListSync no longer ships. Use IMDb or Trakt instead.

### MDBList Collections

MDBList collections are **no longer supported**. They require browser
automation, which ListSync no longer ships. Use Trakt or TMDB instead.

### AniList Lists

AniList lists are fetched over the public GraphQL API.

```bash
# All anime lists for a user
ANILIST_LISTS=username

# Specific status
ANILIST_LISTS=username/animelist/Planning
```

### TMDB Lists

TMDB lists are fetched over the public API; a `TMDB_KEY` (a v3 API key or a v4
API Read Access Token) is recommended for ID resolution.

```bash
TMDB_LISTS=https://www.themoviedb.org/list/12345
```

### SIMKL Lists

The SIMKL provider is configured but **list fetching returns empty by design**:
the Simkl API only exposes authenticated watchlists, not custom public lists.

### Collections

The curated collections catalogue ships with the app and can be browsed from
the dashboard. Point `LISTS_SYNC_COLLECTIONS_FILE` at a custom JSON catalogue
to override it.

### Steven Lu Lists

#### Configuration
```bash
# Only one list available
STEVENLU_LISTS=stevenlu
```

**Note:** Steven Lu provides a curated list of popular movies via JSON API. No additional configuration options are available.

## 🔧 Advanced Settings

### Notification Configuration

#### Gotify Notifications

Sync completion summaries are POSTed to `{GOTIFY_URL}/message?token=...`. Gotify is optional. It can also be configured in the dashboard under Settings -> Integrations (Notification Settings).

```bash
GOTIFY_URL=https://gotify.example.com  # Base URL of your self-hosted Gotify server
GOTIFY_TOKEN=your_gotify_app_token      # Application token from Gotify's Apps page; both vars required to enable
```

**Setting up Gotify notifications:**
1. Install and run your self-hosted Gotify server
2. Open Gotify and create an Application in the Apps tab
3. Copy its application token
4. Set `GOTIFY_URL` and `GOTIFY_TOKEN` (both required to enable)

#### Email Notifications (Advanced)
```bash
# Enable email notifications
EMAIL_NOTIFICATIONS=true

# SMTP configuration
SMTP_SERVER=smtp.gmail.com
SMTP_PORT=587
SMTP_USERNAME=your-email@gmail.com
SMTP_PASSWORD=your-app-password
SMTP_FROM=your-email@gmail.com
SMTP_TO=admin@example.com

# Email settings
EMAIL_SUBJECT_PREFIX=[ListSync]
EMAIL_HTML=true
```

#### Pushover Notifications
```bash
# Pushover configuration
PUSHOVER_ENABLED=true
PUSHOVER_TOKEN=your_app_token
PUSHOVER_USER=your_user_key
PUSHOVER_PRIORITY=0
```

### Timezone Configuration
```bash
# Set timezone for scheduling and logs
TZ=GMT
TZ=UTC
TZ=America/New_York
TZ=Europe/London
TZ=Asia/Tokyo
```

**Timezone Examples:**
- `GMT` - Greenwich Mean Time
- `UTC` - Coordinated Universal Time
- `America/New_York` - Eastern Time
- `Europe/London` - British Time
- `Asia/Tokyo` - Japan Time

### Performance Tuning

#### Sync Settings
```bash
# Hours between automated syncs
SYNC_INTERVAL=24

# Run syncs in-process (default: true). Set false for a read-only API.
LISTS_SYNC_ENGINE_ENABLED=true

# Only sync automatically; false leaves syncing to the dashboard
AUTOMATED_MODE=true
```

#### Network Settings
```bash
# Outbound request timeouts and retries are built into the provider clients.
# Provider HTTP calls use bounded timeouts and respect each API's rate limits.
```

#### Database Settings
```bash
# Where the SQLite database lives; the directory also holds sync control files
LISTS_SYNC_DB=data/list_sync.db
LISTS_SYNC_DATA_DIR=data
```

### Docker-Specific Settings
```bash
# Set by the shipped image
RUNNING_IN_DOCKER=true
```

The image ships no browser. `imdb_browser_ws` (UI/API setting) and its
`IMDB_BROWSER_WS` environment seed/fallback only name an external Chrome
DevTools Protocol browser for IMDb's WAF fallback; without a configured
endpoint, IMDb stays on the direct HTTP path.

## 🔐 Security Configuration

### API Security

#### CORS Configuration
```bash
# CORS settings for web interface
CORS_ALLOWED_ORIGINS=http://localhost:4222,https://yourdomain.com
CORS_ALLOWED_METHODS=GET,POST,PUT,DELETE,OPTIONS
CORS_ALLOWED_HEADERS=Content-Type,Authorization,X-Requested-With
CORS_ALLOW_CREDENTIALS=true
```

The allowlist is empty by default. The dashboard is served by the same Go
process as the API, so no origins are needed unless you call the API directly
from another origin.

#### API Binding and Shared Token
```bash
# Bind the Go service to loopback only (default)
LISTS_SYNC_HOST=127.0.0.1
LISTS_SYNC_PORT=4222

# Optional shared secret. When set, every /api/** request except
# /api/system/health must send "Authorization: Bearer <token>".
LISTS_SYNC_API_TOKEN=
```

The Go service serves the API and the frontend from one origin, so the browser
never needs a token. `LISTS_SYNC_API_TOKEN` exists for scripts and non-browser
callers. Set `LISTS_SYNC_HOST=0.0.0.0` only when the app must be reachable from
outside the container/host, and pair that with a token or an auth mode.

#### Rate Limiting
Provider calls use each API's advertised limits. Seerr requests are serialised
through the sync engine, so there is no separate rate-limit configuration.

### Credential Storage

#### Environment Variables (Recommended)
```bash
# Store sensitive data in environment variables
export OVERSEERR_URL="https://overseerr.example.com"
export OVERSEERR_API_KEY="your-secret-api-key"
export GOTIFY_TOKEN="your-gotify-app-token"
```

#### Encrypted File Storage
```bash
# Secrets saved from the dashboard are encrypted with a key stored beside the DB
LISTS_SYNC_ENCRYPTION_KEY_FILE=data/.encryption_key
```

#### Docker Secrets (Advanced)
```yaml
# docker-compose.yml
services:
  listsync-full:
    secrets:
      - overseerr_url
      - overseerr_api_key
      - gotify_token

secrets:
  overseerr_url:
    file: ./secrets/overseerr_url.txt
  overseerr_api_key:
    file: ./secrets/overseerr_api_key.txt
  gotify_token:
    file: ./secrets/gotify_token.txt
```

### Network Security

#### Firewall Configuration
```bash
# One port: 4222 serves the dashboard, the API and the health check
iptables -A INPUT -p tcp --dport 4222 -s 192.168.1.0/24 -j ACCEPT
iptables -A INPUT -p tcp --dport 4222 -j DROP
```

#### SSL/TLS Configuration
ListSync does not terminate TLS itself. Put it behind a reverse proxy that
does, and forward the original scheme with `X-Forwarded-Proto: https` so OIDC
cookies are marked `Secure`.

## 🌐 Network Configuration

### Docker Networking

#### Default Network Configuration
```yaml
# docker-compose.yml
services:
  listsync-full:
    ports:
      - "4222:4222"  # Dashboard and API (single origin)
    networks:
      - listsync_network

networks:
  listsync_network:
    driver: bridge
```

#### Custom Network Configuration
```yaml
# Custom network with specific settings
networks:
  listsync_network:
    driver: bridge
    ipam:
      config:
        - subnet: 172.20.0.0/16
    driver_opts:
      com.docker.network.bridge.name: listsync-br
```

### Port Configuration

#### Change Default Port
```yaml
# docker-compose.yml
services:
  listsync-full:
    environment:
      - LISTS_SYNC_PORT=4222
    ports:
      - "8080:4222"  # Expose the single origin on host port 8080
```

#### Environment Variable Override
```bash
# Override the listen port inside the container
LISTS_SYNC_PORT=4222
LISTS_SYNC_HOST=0.0.0.0
```

### Proxy Configuration

#### Reverse Proxy Setup
```bash
# Nginx upstream configuration
upstream listsync {
    server localhost:4222;
}

# Nginx server block
server {
    listen 80;
    server_name listsync.example.com;

    location / {
        proxy_pass http://listsync;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-Proto $scheme;
    }
}
```

## ⚡ Performance Tuning

### Sync Performance Optimization

#### Sync Scheduling
```bash
# Hours between automated syncs
SYNC_INTERVAL=24

# Turn automated syncing off to sync only from the dashboard
AUTOMATED_MODE=false
```

The engine processes list items through Seerr sequentially and honours each
provider's rate limits. There are no worker-count or parallel-processing knobs.

#### Caching
Poster and avatar images are cached under `LISTS_SYNC_DATA_DIR`; manage the cache
from the dashboard or the `/api/images/cache/*` endpoints. Provider responses
are cached in memory per sync run only.

#### Database
The Go service owns the SQLite database and applies its schema on open. Tune the
location, not the journal mode:
```bash
LISTS_SYNC_DB=data/list_sync.db
```

### Resource Monitoring

Runtime health is exposed at `GET /api/system/health` and in the container
healthcheck. Process logs are the Go service's structured log stream
(`docker compose logs -f`).

## 📝 Configuration Examples

### Basic Home Server Setup
```bash
# Basic configuration for home use
OVERSEERR_URL=http://192.168.1.100:5055
OVERSEERR_API_KEY=your_api_key_here
OVERSEERR_USER_ID=1

# Sync twice daily
SYNC_INTERVAL=12
AUTOMATED_MODE=true

# Popular content lists
IMDB_LISTS=top,boxoffice
TRAKT_SPECIAL_LISTS=trending:movies,popular:shows
TRAKT_SPECIAL_ITEMS_LIMIT=25

# Personal lists
IMDB_LISTS=ur987654321
ANILIST_LISTS=yourusername

# Timezone
TZ=America/New_York
```

### Power User Setup
```bash
# Advanced configuration
OVERSEERR_URL=https://overseerr.yourdomain.com
OVERSEERR_API_KEY=your_api_key_here
OVERSEERR_USER_ID=1
OVERSEERR_4K=true

# Frequent syncing
SYNC_INTERVAL=2
AUTOMATED_MODE=true

# Multiple list sources
IMDB_LISTS=top,boxoffice,moviemeter,ls123456789,ur987654321
TRAKT_LISTS=123456,789012
TRAKT_SPECIAL_LISTS=trending:movies,popular:movies,trending:shows,popular:shows,anticipated:movies
TRAKT_SPECIAL_ITEMS_LIMIT=100
ANILIST_LISTS=username
TMDB_LISTS=https://www.themoviedb.org/list/12345
STEVENLU_LISTS=stevenlu

# Notifications
GOTIFY_URL=https://gotify.example.com
GOTIFY_TOKEN=your_gotify_app_token
TZ=Europe/London

# Engine and auth
LISTS_SYNC_ENGINE_ENABLED=true
LISTS_SYNC_AUTH_MODE=off
CORS_ALLOWED_ORIGINS=https://listsync.yourdomain.com
```

### Enterprise Setup
```bash
# Enterprise configuration
OVERSEERR_URL=https://overseerr.company.com
OVERSEERR_API_KEY=enterprise_api_key
OVERSEERR_USER_ID=1
OVERSEERR_4K=true

# High-frequency syncing
SYNC_INTERVAL=0.5
AUTOMATED_MODE=true

# Comprehensive list coverage
IMDB_LISTS=top,boxoffice,moviemeter,tvmeter,ls123456789,ls987654321,ur111222333
TRAKT_LISTS=123456,789012,345678,901234
TRAKT_SPECIAL_LISTS=trending:movies,trending:shows,popular:movies,popular:shows,anticipated:movies,anticipated:shows
TRAKT_SPECIAL_ITEMS_LIMIT=200
ANILIST_LISTS=username1,username2
TMDB_LISTS=https://www.themoviedb.org/list/12345
STEVENLU_LISTS=stevenlu

# Advanced notifications
GOTIFY_URL=https://gotify.example.com
GOTIFY_TOKEN=your_gotify_app_token

# Security
LISTS_SYNC_AUTH_MODE=forward
LISTS_SYNC_TRUSTED_PROXIES=172.16.0.0/12
CORS_ALLOWED_ORIGINS=https://listsync.company.com

# Engine
LISTS_SYNC_ENGINE_ENABLED=true
```

### Testing/Development Setup
```bash
# Development configuration
OVERSEERR_URL=http://localhost:5055
OVERSEERR_API_KEY=your_dev_api_key

# Minimal sync for testing
SYNC_INTERVAL=0.5
AUTOMATED_MODE=false

# Small test lists
IMDB_LISTS=top
TRAKT_SPECIAL_LISTS=trending:movies
TRAKT_SPECIAL_ITEMS_LIMIT=10

# Run the service beside a Nuxt dev server
LISTS_SYNC_ENGINE_ENABLED=false
LISTS_SYNC_PORT=4222
```

## 🔧 Troubleshooting Configuration

### Configuration Validation

#### Validation Workflow
```mermaid
flowchart TD
    Start[Validate Configuration] --> CheckFormat[Check Format]
    CheckFormat --> CheckRequired[Check Required Fields]
    CheckRequired --> CheckValues[Check Values]
    CheckValues --> CheckConnections[Test Connections]
    CheckConnections --> Valid{All Valid?}

    Valid -->|Yes| Success[✅ Configuration Valid]
    Valid -->|No| FixIssues[Fix Issues]
    FixIssues --> CheckFormat

    style Start fill:#4CAF50
    style Success fill:#4CAF50
    style FixIssues fill:#FF9800
```

#### Common Validation Errors
```bash
# Missing required variables
Error: OVERSEERR_URL is required
Error: OVERSEERR_API_KEY is required

# Invalid values
Error: SYNC_INTERVAL must be a positive number
Error: Invalid IMDb list format: invalid_list_id
Error: OVERSEERR_URL must include protocol (http:// or https://)

# Connection errors
Error: Cannot connect to Seerr at http://invalid-url
Error: Invalid API key for Seerr
Error: List not accessible: https://imdb.com/list/invalid
```

### Testing Configuration

#### Pre-Deployment Testing
```bash
# Test API connection
curl -H "X-Api-Key: your_api_key" http://your-overseerr-url/api/v1/status

# Validate list URLs
curl -I https://www.imdb.com/chart/top
curl -I https://www.imdb.com/list/ls123456789

# Test Docker networking
docker exec listsync-full curl http://overseerr:5055/api/v1/status
```

#### Configuration Testing
```bash
# Verify the service is up and the database opens
curl -s http://localhost:4222/api/system/health

# Inspect the effective setup state
curl -s http://localhost:4222/api/setup/status

# Test Docker networking to Seerr
docker exec listsync-full curl http://overseerr:5055/api/v1/status

# Follow the Go service log
docker compose logs -f
```

### Environment File Management

#### File Location Priority
ListSync looks for environment files in this order:
1. `.env` (recommended)
2. Environment variables set by Docker/system
3. Interactive setup (manual installation only)

#### Environment File Examples
```bash
# .env file structure
# Core configuration
OVERSEERR_URL=https://overseerr.example.com
OVERSEERR_API_KEY=your_api_key_here
OVERSEERR_USER_ID=1
OVERSEERR_4K=false

# Sync configuration
SYNC_INTERVAL=24
AUTOMATED_MODE=true

# List providers
IMDB_LISTS=top,ls123456789
TRAKT_LISTS=123456,789012
TRAKT_SPECIAL_LISTS=trending:movies,popular:shows
ANILIST_LISTS=username
STEVENLU_LISTS=stevenlu

# Notifications
GOTIFY_URL=https://gotify.example.com
GOTIFY_TOKEN=your_gotify_app_token

# Advanced settings
LISTS_SYNC_ENGINE_ENABLED=true
TZ=UTC
```

### Common Configuration Issues

#### List Access Problems
- Ensure lists are public, not private
- Verify list URLs are correct and accessible
- Check for typos in list IDs
- Test list URLs in browser

#### Network Issues
- Verify Seerr URL is accessible from ListSync container
- Check firewall settings for Docker networking
- Ensure CORS settings include your domain
- Test network connectivity

#### Sync Issues
- Start with longer sync intervals (6+ hours) for testing
- Use smaller lists initially to test functionality
- Enable debug logging for detailed error information
- Check resource usage and limits

### Configuration Best Practices

#### 1. Start Simple
- Begin with one or two lists to test functionality
- Use basic configuration initially
- Add complexity gradually

#### 2. Use Appropriate Intervals
- Don't sync more frequently than necessary
- Consider your system resources
- Monitor performance impact

#### 3. Monitor Performance
- Watch for rate limiting or resource issues
- Adjust settings based on system performance
- Use monitoring tools to track metrics

#### 4. Backup Configuration
- Keep a backup of your `.env` file
- Document any custom configurations
- Version control your configuration files

#### 5. Test Changes
- Test configuration changes in development first
- Use dry-run mode to test without making changes
- Validate configuration before deploying

#### 6. Security
- Keep API keys secure and don't share them publicly
- Use environment variables for sensitive data
- Regularly rotate API keys
- Monitor access logs

## Browser push notifications (Firebase Cloud Messaging)

ListSync can send a web-push notification when a sync finishes. Registration
is per browser and tied to the signed-in OIDC/forward-auth account; the
settings page has an **Enable on this device** button under
**Settings → Integrations**.

Server-side sending needs a mounted Firebase service-account JSON:

```dotenv
FCM_ENABLED=true
FCM_PROJECT_ID=apps-c1341
FCM_SERVICE_ACCOUNT_FILE=/run/secrets/firebase-service-account.json
FCM_VAPID_PUBLIC_KEY=<project VAPID public key>
FCM_WEB_LINK=https://listsync.example.com   # optional click target
```

The Nuxt frontend also needs the Firebase **web** config. These are public
values, not secrets:

```dotenv
NUXT_PUBLIC_FCM_ENABLED=true
NUXT_PUBLIC_FCM_API_KEY=
NUXT_PUBLIC_FCM_APP_ID=
NUXT_PUBLIC_FCM_PROJECT_ID=apps-c1341
NUXT_PUBLIC_FCM_STORAGE_BUCKET=apps-c1341.firebasestorage.app
NUXT_PUBLIC_FCM_AUTH_DOMAIN=apps-c1341.firebaseapp.com
NUXT_PUBLIC_FCM_MESSAGING_SENDER_ID=1042903989286
NUXT_PUBLIC_FCM_MEASUREMENT_ID=
NUXT_PUBLIC_FCM_VAPID_KEY=
```

The service worker is generated by the Nuxt server at
`/firebase-messaging-sw.js`, so changing the web config only needs a container
restart (no frontend rebuild). Tokens live in the `fcm_tokens` table of
`list_sync.db`; disable notifications on a device to remove its row. FCM
notifications are sent for both full and single-list syncs. If Gotify is also
configured, both Gotify and FCM receive the completion notification.

---

This comprehensive configuration guide covers all aspects of ListSync configuration. For additional help, see our [Troubleshooting Guide](troubleshooting.md) or [User Guide](user-guide.md).
