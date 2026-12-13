# 🚀 Advanced Usage Guide

This comprehensive guide covers advanced deployment patterns, automation scenarios, integration examples, and power user features for ListSync.

## 📋 Table of Contents

1. [Multi-Instance Deployments](#multi-instance-deployments)
2. [Advanced Automation Patterns](#advanced-automation-patterns)
3. [Integration Examples](#integration-examples)
4. [Monitoring and Alerting](#monitoring-and-alerting)
5. [Performance Optimization](#performance-optimization)
6. [Custom Provider Development](#custom-provider-development)
7. [Database Management](#database-management)
8. [Security Hardening](#security-hardening)
9. [CI/CD Integration](#cicd-integration)
10. [Enterprise Deployment](#enterprise-deployment)

## 🔄 Multi-Instance Deployments

### Scenario 1: Multiple Seerr Instances

Deploy ListSync for multiple Seerr servers:

```yaml
# docker-compose-multi.yml
version: "3.8"

services:
  listsync-main:
    image: ghcr.io/kahooli/list-sync:main
    container_name: listsync-main
    environment:
      - OVERSEERR_URL=https://overseerr.example.com
      - OVERSEERR_API_KEY=${MAIN_API_KEY}
      - AUTOMATED_MODE=true
      - SYNC_INTERVAL=24
      - IMDB_LISTS=ls123456789,top
    volumes:
      - ./data-main:/usr/src/app/data
    restart: unless-stopped

  listsync-4k:
    image: ghcr.io/kahooli/list-sync:main
    container_name: listsync-4k
    environment:
      - OVERSEERR_URL=https://overseerr-4k.example.com
      - OVERSEERR_API_KEY=${4K_API_KEY}
      - AUTOMATED_MODE=true
      - SYNC_INTERVAL=12
      - OVERSEERR_4K=true
      - IMDB_LISTS=top,boxoffice
      - TRAKT_SPECIAL_LISTS=trending:movies
    volumes:
      - ./data-4k:/usr/src/app/data
    restart: unless-stopped

  listsync-tv:
    image: ghcr.io/kahooli/list-sync:main
    container_name: listsync-tv
    environment:
      - OVERSEERR_URL=https://overseerr-tv.example.com
      - OVERSEERR_API_KEY=${TV_API_KEY}
      - AUTOMATED_MODE=true
      - SYNC_INTERVAL=8
      - TRAKT_SPECIAL_LISTS=trending:shows,popular:shows
      - ANILIST_LISTS=${TV_ANILIST_LISTS}
    volumes:
      - ./data-tv:/usr/src/app/data
    restart: unless-stopped
```

### Scenario 2: Geographic Distribution

Deploy across multiple regions with different content preferences:

```yaml
# docker-compose-regions.yml
version: "3.8"

services:
  listsync-us:
    image: ghcr.io/kahooli/list-sync:main
    environment:
      - OVERSEERR_URL=https://us-overseerr.example.com
      - OVERSEERR_API_KEY=${US_API_KEY}
      - IMDB_LISTS=boxoffice,moviemeter  # US-focused content
      - TRAKT_SPECIAL_LISTS=trending:movies,boxoffice:movies
      - SYNC_INTERVAL=6
    volumes:
      - ./data-us:/usr/src/app/data

  listsync-eu:
    image: ghcr.io/kahooli/list-sync:main
    environment:
      - OVERSEERR_URL=https://eu-overseerr.example.com
      - OVERSEERR_API_KEY=${EU_API_KEY}
      - IMDB_LISTS=${EU_IMDB_LISTS}  # EU art-house content
      - ANILIST_LISTS=${EU_ANILIST_LISTS}
      - SYNC_INTERVAL=12
    volumes:
      - ./data-eu:/usr/src/app/data
```

### Load Balancing

Distribute load across multiple providers:

```yaml
services:
  listsync-imdb:
    image: ghcr.io/kahooli/list-sync:main
    environment:
      - OVERSEERR_URL=${OVERSEERR_URL}
      - OVERSEERR_API_KEY=${API_KEY}
      - IMDB_LISTS=${ALL_IMDB_LISTS}
      - SYNC_INTERVAL=24
    volumes:
      - ./data-shared:/usr/src/app/data:ro  # Read-only shared config
      - ./data-imdb:/usr/src/app/data/logs

  listsync-trakt:
    image: ghcr.io/kahooli/list-sync:main
    environment:
      - OVERSEERR_URL=${OVERSEERR_URL}
      - OVERSEERR_API_KEY=${API_KEY}
      - TRAKT_LISTS=${ALL_TRAKT_LISTS}
      - TRAKT_SPECIAL_LISTS=${ALL_TRAKT_SPECIAL}
      - SYNC_INTERVAL=12
    volumes:
      - ./data-shared:/usr/src/app/data:ro
      - ./data-trakt:/usr/src/app/data/logs
```

## 🤖 Advanced Automation Patterns

### Time-Based Sync Strategies

#### Peak Hour Optimization
```bash
#!/bin/bash
# sync-scheduler.sh - Run different sync patterns based on time

HOUR=$(date +%H)

if [ $HOUR -ge 2 ] && [ $HOUR -le 6 ]; then
    # Off-peak hours: Full sync with all lists
    export IMDB_LISTS="ls123456789,ur987654321,top,boxoffice,moviemeter"
    export TRAKT_SPECIAL_ITEMS_LIMIT=50
    export SYNC_INTERVAL=0.5  # 30 minutes
else
    # Peak hours: Light sync with essential lists only
    export IMDB_LISTS="top,boxoffice"
    export TRAKT_SPECIAL_ITEMS_LIMIT=20
    export SYNC_INTERVAL=2    # 2 hours
fi

docker-compose up -d listsync
```

#### Weekday vs Weekend Patterns
```yaml
# Use different configs based on schedule
# Managed by cron or systemd timers

# docker-compose.weekday.yml
services:
  listsync:
    environment:
      - SYNC_INTERVAL=12
      - TRAKT_SPECIAL_LISTS=trending:movies,popular:shows

# docker-compose.weekend.yml  
services:
  listsync:
    environment:
      - SYNC_INTERVAL=4
      - TRAKT_SPECIAL_LISTS=trending:movies,trending:shows,popular:movies,popular:shows,anticipated:movies
```

### Event-Driven Sync

#### Webhook-Triggered Sync
```python
# webhook-trigger.py — external webhook receiver that asks ListSync to sync
from flask import Flask, request
import hmac
import hashlib
import requests

app = Flask(__name__)
WEBHOOK_SECRET = "your-secret-key"
LISTS_SYNC_URL = "http://listsync:4222/api/sync/trigger"
LISTS_SYNC_TOKEN = "your-listsync-api-token"

@app.route('/sync-trigger', methods=['POST'])
def trigger_sync():
    # Verify webhook signature
    signature = request.headers.get('X-Hub-Signature-256')
    if not verify_signature(request.data, signature):
        return 'Unauthorized', 401

    # Trigger a sync through the API
    requests.post(
        LISTS_SYNC_URL,
        headers={'Authorization': f'Bearer {LISTS_SYNC_TOKEN}'},
        timeout=10,
    )
    return 'Sync triggered', 200

def verify_signature(payload, signature):
    expected = 'sha256=' + hmac.new(
        WEBHOOK_SECRET.encode(),
        payload,
        hashlib.sha256
    ).hexdigest()
    return hmac.compare_digest(expected, signature)

if __name__ == '__main__':
    app.run(host='0.0.0.0', port=5000)
```

#### File System Monitoring
```bash
#!/bin/bash
# watch-lists.sh - Trigger a sync when the configuration changes

inotifywait -m -e modify,create,delete /path/to/list/configs/ |
while read path action file; do
    echo "List config changed: $file"

    curl -fsS -X POST \
        -H "Authorization: Bearer $LISTS_SYNC_API_TOKEN" \
        http://localhost:4222/api/sync/trigger
done
```

## 🔌 Integration Examples

### Home Assistant Integration

```yaml
# configuration.yaml
shell_command:
  trigger_listsync: "curl -fsS -X POST -H 'Authorization: Bearer YOUR_TOKEN' http://listsync:4222/api/sync/trigger"

sensor:
  - platform: command_line
    name: "ListSync Status"
    command: 'curl -fsS http://listsync:4222/api/system/health'
    value_template: "{{ value_json.sync_status }}"
    scan_interval: 300

automation:
  - alias: "Trigger ListSync on new movie/show interest"
    trigger:
      - platform: state
        entity_id: input_select.movie_interest
    action:
      - service: shell_command.trigger_listsync
      - service: notify.gotify
        data:
          message: "Triggered ListSync due to new movie interest"
```

### Plex Integration

```python
# plex-trigger.py
import requests

def trigger_listsync():
    """Ask ListSync to sync after a Plex watchlist change."""
    requests.post(
        'http://listsync:4222/api/sync/trigger',
        headers={'Authorization': 'Bearer YOUR_TOKEN'},
        timeout=10,
    )
```

### Jellyfin Integration

```python
# jellyfin-sync.py
import jellyfin_apiclient_python
from jellyfin_apiclient_python import JellyfinClient

def get_jellyfin_watchlist():
    """Extract watchlist from Jellyfin"""

    client = JellyfinClient()
    client.config.app('ListSync', '1.0.0', 'listsync', 'listsync-1.0.0')
    client.config.data['auth.ssl'] = False

    client.auth.connect(JELLYFIN_URL)
    client.auth.login(JELLYFIN_USERNAME, JELLYFIN_PASSWORD)

    # Get user's favorites/watchlist
    user_id = client.auth.user_id
    items = client.jellyfin.user_items(user_id, {
        'IsFavorite': True,
        'Recursive': True,
        'IncludeItemTypes': 'Movie,Series'
    })

    return [item for item in items['Items']]
```

### Sonarr/Radarr Integration

```python
# arr-integration.py
def sync_with_arr_wanted():
    """Sync Sonarr/Radarr wanted lists with ListSync"""

    # Get Sonarr wanted episodes
    sonarr_wanted = requests.get(
        f"{SONARR_URL}/api/v3/wanted/missing",
        headers={"X-Api-Key": SONARR_API_KEY},
        params={"pageSize": 100}
    ).json()

    # Get Radarr wanted movies
    radarr_wanted = requests.get(
        f"{RADARR_URL}/api/v3/wanted/missing",
        headers={"X-Api-Key": RADARR_API_KEY},
        params={"pageSize": 100}
    ).json()

    # Create custom lists for ListSync
    wanted_shows = [
        {
            "title": record["series"]["title"],
            "year": record["series"]["year"],
            "media_type": "tv",
            "imdb_id": record["series"]["imdbId"]
        }
        for record in sonarr_wanted["records"]
    ]

    wanted_movies = [
        {
            "title": movie["title"],
            "year": movie["year"],
            "media_type": "movie",
            "imdb_id": movie["imdbId"]
        }
        for movie in radarr_wanted["records"]
    ]

    # Export for ListSync custom provider
    return wanted_shows + wanted_movies
```

## 📊 Monitoring and Alerting

### Prometheus Metrics

```python
# metrics-exporter.py
from prometheus_client import start_http_server, Gauge, Counter, Histogram
import sqlite3
import time

# Define metrics
sync_duration = Histogram('listsync_sync_duration_seconds', 'Time spent syncing')
items_processed = Counter('listsync_items_processed_total', 'Items processed', ['status'])
active_lists = Gauge('listsync_active_lists', 'Number of active lists', ['provider'])
last_sync_timestamp = Gauge('listsync_last_sync_timestamp', 'Last sync timestamp')

def collect_metrics():
    """Collect metrics from ListSync database"""
    conn = sqlite3.connect('/data/list_sync.db')

    # Get sync statistics
    cursor = conn.execute("""
        SELECT status, COUNT(*)
        FROM synced_items
        WHERE last_synced > datetime('now', '-24 hours')
        GROUP BY status
    """)

    for status, count in cursor.fetchall():
        items_processed.labels(status=status).inc(count)

    # Get active lists by provider
    cursor = conn.execute("""
        SELECT list_type, COUNT(*)
        FROM lists
        GROUP BY list_type
    """)

    for provider, count in cursor.fetchall():
        active_lists.labels(provider=provider).set(count)

    conn.close()

if __name__ == '__main__':
    start_http_server(8000)

    while True:
        collect_metrics()
        time.sleep(60)
```

### Grafana Dashboard

```json
{
  "dashboard": {
    "title": "ListSync Monitoring",
    "panels": [
      {
        "title": "Sync Success Rate",
        "type": "stat",
        "targets": [
          {
            "expr": "rate(listsync_items_processed_total{status=\"requested\"}[5m]) / rate(listsync_items_processed_total[5m]) * 100"
          }
        ]
      },
      {
        "title": "Items Processed Over Time",
        "type": "graph",
        "targets": [
          {
            "expr": "rate(listsync_items_processed_total[5m])",
            "legendFormat": "{{status}}"
          }
        ]
      },
      {
        "title": "Active Lists by Provider",
        "type": "piechart",
        "targets": [
          {
            "expr": "listsync_active_lists",
            "legendFormat": "{{provider}}"
          }
        ]
      }
    ]
  }
}
```

### Health Check Endpoint

```python
# health-check.py
from flask import Flask, jsonify
import sqlite3
import requests
import os
from datetime import datetime, timedelta

app = Flask(__name__)

@app.route('/health')
def health_check():
    """Comprehensive health check"""

    health_status = {
        "status": "healthy",
        "timestamp": datetime.utcnow().isoformat(),
        "checks": {}
    }

    # Check database connectivity
    try:
        conn = sqlite3.connect('/data/list_sync.db')
        conn.execute('SELECT 1').fetchone()
        health_status["checks"]["database"] = "healthy"
        conn.close()
    except Exception as e:
        health_status["checks"]["database"] = f"unhealthy: {str(e)}"
        health_status["status"] = "unhealthy"

    # Check Seerr API
    try:
        overseerr_url = os.getenv('OVERSEERR_URL')
        api_key = os.getenv('OVERSEERR_API_KEY')

        response = requests.get(
            f"{overseerr_url}/api/v1/status",
            headers={"X-Api-Key": api_key},
            timeout=5
        )
        response.raise_for_status()
        health_status["checks"]["overseerr_api"] = "healthy"
    except Exception as e:
        health_status["checks"]["overseerr_api"] = f"unhealthy: {str(e)}"
        health_status["status"] = "unhealthy"

    # Check last sync time
    try:
        conn = sqlite3.connect('/data/list_sync.db')
        cursor = conn.execute("""
            SELECT MAX(last_synced)
            FROM synced_items
        """)
        last_sync = cursor.fetchone()[0]

        if last_sync:
            last_sync_time = datetime.fromisoformat(last_sync.replace('Z', '+00:00'))
            time_diff = datetime.utcnow() - last_sync_time

            if time_diff > timedelta(hours=48):  # No sync in 48 hours
                health_status["checks"]["last_sync"] = f"stale: {time_diff}"
                health_status["status"] = "degraded"
            else:
                health_status["checks"]["last_sync"] = "healthy"
        else:
            health_status["checks"]["last_sync"] = "no_syncs_found"

        conn.close()
    except Exception as e:
        health_status["checks"]["last_sync"] = f"error: {str(e)}"

    return jsonify(health_status), 200 if health_status["status"] == "healthy" else 503

@app.route('/metrics')
def metrics():
    """Simple metrics endpoint"""
    try:
        conn = sqlite3.connect('/data/list_sync.db')

        # Get basic stats
        stats = {}

        cursor = conn.execute("SELECT COUNT(*) FROM lists")
        stats["total_lists"] = cursor.fetchone()[0]

        cursor = conn.execute("""
            SELECT COUNT(*) FROM synced_items
            WHERE last_synced > datetime('now', '-24 hours')
        """)
        stats["items_synced_24h"] = cursor.fetchone()[0]

        cursor = conn.execute("""
            SELECT status, COUNT(*)
            FROM synced_items
            WHERE last_synced > datetime('now', '-24 hours')
            GROUP BY status
        """)
        stats["status_breakdown"] = dict(cursor.fetchall())

        conn.close()
        return jsonify(stats)

    except Exception as e:
        return jsonify({"error": str(e)}), 500

if __name__ == '__main__':
    app.run(host='0.0.0.0', port=8080)
```

## 🚀 Performance Optimization

### Database Optimization

```sql
-- Add indexes for common queries
CREATE INDEX IF NOT EXISTS idx_synced_items_last_synced ON synced_items(last_synced);
CREATE INDEX IF NOT EXISTS idx_synced_items_status ON synced_items(status);
CREATE INDEX IF NOT EXISTS idx_synced_items_overseerr_id ON synced_items(overseerr_id);
CREATE INDEX IF NOT EXISTS idx_synced_items_imdb_id ON synced_items(imdb_id);

-- Optimize database
VACUUM;
ANALYZE;

-- Configure SQLite for better performance
PRAGMA journal_mode = WAL;
PRAGMA synchronous = NORMAL;
PRAGMA cache_size = 10000;
PRAGMA temp_store = memory;
```

### Caching Layer

```python
# redis-cache.py
import redis
import json
import hashlib
from functools import wraps

redis_client = redis.Redis(host='redis', port=6379, db=0)

def cache_result(ttl=3600):
    """Cache function results in Redis"""
    def decorator(func):
        @wraps(func)
        def wrapper(*args, **kwargs):
            # Create cache key
            key_data = f"{func.__name__}:{args}:{sorted(kwargs.items())}"
            cache_key = hashlib.md5(key_data.encode()).hexdigest()

            # Try to get from cache
            cached = redis_client.get(cache_key)
            if cached:
                return json.loads(cached)

            # Call function and cache result
            result = func(*args, **kwargs)
            redis_client.setex(cache_key, ttl, json.dumps(result))

            return result
        return wrapper
    return decorator

# Apply to provider functions
@cache_result(ttl=1800)  # 30 minutes
def fetch_imdb_list_cached(list_id):
    return fetch_imdb_list(list_id)
```

### Parallel Processing Configuration

```yaml
# docker-compose.performance.yml
version: "3.8"

services:
  listsync:
    image: ghcr.io/kahooli/list-sync:main
    environment:
      - OVERSEERR_URL=${OVERSEERR_URL}
      - OVERSEERR_API_KEY=${API_KEY}
      - AUTOMATED_MODE=true
      - SYNC_INTERVAL=12
      - LISTS_SYNC_ENGINE_ENABLED=true

    deploy:
      resources:
        limits:
          memory: 2G
          cpus: '1.5'
        reservations:
          memory: 1G
          cpus: '0.5'

    volumes:
      - ./data:/usr/src/app/data
      - /tmp:/tmp  # Faster temporary storage

    # Use faster networking
    network_mode: host
```

## 🔐 Security Hardening

### Secure Configuration

```yaml
# docker-compose.secure.yml
version: "3.8"

services:
  listsync:
    image: ghcr.io/kahooli/list-sync:main

    # Run as non-root user
    user: "1000:1000"

    # Security options
    security_opt:
      - no-new-privileges:true

    # Read-only root filesystem
    read_only: true

    # Minimal capabilities
    cap_drop:
      - ALL
    cap_add:
      - NET_CONNECT_IPPROTO_TCP

    # Temporary filesystems
    tmpfs:
      - /tmp:rw,noexec,nosuid,size=100m
      - /var/tmp:rw,noexec,nosuid,size=50m

    volumes:
      - ./data:/usr/src/app/data:rw
      - ./config:/usr/src/app/config:ro

    environment:
      # Use secrets instead of environment variables
      - OVERSEERR_URL_FILE=/run/secrets/overseerr_url
      - OVERSEERR_API_KEY_FILE=/run/secrets/api_key

    secrets:
      - overseerr_url
      - api_key

    # Network isolation
    networks:
      - listsync_network

secrets:
  overseerr_url:
    file: ./secrets/overseerr_url.txt
  api_key:
    file: ./secrets/api_key.txt

networks:
  listsync_network:
    driver: bridge
    internal: true  # No external access except through defined services
```

### Secrets Management

```bash
#!/bin/bash
# setup-secrets.sh

# Create secrets directory
mkdir -p secrets
chmod 700 secrets

# Generate API key file
echo -n "your-overseerr-api-key" > secrets/api_key.txt
chmod 600 secrets/api_key.txt

# Generate URL file
echo -n "https://overseerr.example.com" > secrets/overseerr_url.txt
chmod 600 secrets/overseerr_url.txt

# Use with Docker Swarm or Kubernetes secrets
```

### Network Security

```yaml
# Network isolation with proxy
version: "3.8"

services:
  nginx-proxy:
    image: nginx:alpine
    ports:
      - "80:80"
      - "443:443"
    volumes:
      - ./nginx.conf:/etc/nginx/nginx.conf:ro
      - ./ssl:/etc/ssl:ro
    networks:
      - frontend
      - backend

  listsync:
    image: ghcr.io/kahooli/list-sync:main
    networks:
      - backend  # No direct external access
    environment:
      - OVERSEERR_URL=http://nginx-proxy/overseerr  # Through proxy

networks:
  frontend:
    driver: bridge
  backend:
    driver: bridge
    internal: true
```

## 🔧 Custom Provider Development

### Template for New Provider

```go
// internal/provider/myservice.go
package provider

import (
    "context"
    "encoding/json"
    "fmt"
    "net/http"

    "github.com/martynvdijke/listsync/backend/internal/sync"
)

type MyService struct {
    client *http.Client
}

func (p MyService) Fetch(ctx context.Context, listID string) ([]sync.Item, error) {
    if listID == "" {
        return nil, fmt.Errorf("myservice: empty list id")
    }

    req, err := http.NewRequestWithContext(ctx, http.MethodGet,
        "https://api.myservice.com/lists/"+listID, nil)
    if err != nil {
        return nil, err
    }

    resp, err := p.client.Do(req)
    if err != nil {
        return nil, err
    }
    defer resp.Body.Close()
    if resp.StatusCode != http.StatusOK {
        return nil, fmt.Errorf("myservice: status %d", resp.StatusCode)
    }

    var payload struct {
        Items []struct {
            Title string `json:"name"`
            Type  string `json:"type"`
            Year  int    `json:"year"`
            IMDb  string `json:"imdb_id"`
        } `json:"items"`
    }
    if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
        return nil, err
    }

    items := make([]sync.Item, 0, len(payload.Items))
    for _, it := range payload.Items {
        items = append(items, sync.Item{
            Title:     it.Title,
            MediaType: normalizeMediaType(it.Type),
            Year:      it.Year,
            IMDbID:    it.IMDb,
        })
    }
    return items, nil
}
```

Register it in the provider registry, add its `*_LISTS` setting, and add fixture
tests.

### Provider Testing

```go
// internal/provider/myservice_test.go
package provider

import (
    "context"
    "net/http"
    "net/http/httptest"
    "testing"
)

func TestMyServiceFetch(t *testing.T) {
    srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
        w.Header().Set("Content-Type", "application/json")
        w.Write([]byte(`{"items":[{"name":"Test Movie","type":"movie","year":2023}]}`))
    }))
    defer srv.Close()

    p := MyService{client: srv.Client(), baseURL: srv.URL}
    items, err := p.Fetch(context.Background(), "test123")
    if err != nil {
        t.Fatal(err)
    }
    if len(items) != 1 || items[0].Title != "Test Movie" {
        t.Fatalf("unexpected items: %#v", items)
    }
}
```

## 💾 Database Management

### Backup and Restore

```bash
#!/bin/bash
# backup-restore.sh

backup_database() {
    local backup_dir="./backups/$(date +%Y%m%d_%H%M%S)"
    mkdir -p "$backup_dir"

    # Stop ListSync
    docker compose stop listsync

    # Backup database and config
    cp data/list_sync.db "$backup_dir/"
    cp data/config.enc "$backup_dir/" 2>/dev/null || true

    # Backup environment
    cp .env "$backup_dir/" 2>/dev/null || true

    # Create archive
    tar -czf "${backup_dir}.tar.gz" -C ./backups "$(basename "$backup_dir")"
    rm -rf "$backup_dir"

    # Restart ListSync
    docker compose start listsync

    echo "Backup created: ${backup_dir}.tar.gz"
}

restore_database() {
    local backup_file="$1"

    if [[ ! -f "$backup_file" ]]; then
        echo "Backup file not found: $backup_file"
        exit 1
    fi

    # Stop ListSync
    docker compose stop listsync

    # Backup current data
    cp data/list_sync.db data/list_sync.db.pre-restore

    # Extract and restore
    local temp_dir=$(mktemp -d)
    tar -xzf "$backup_file" -C "$temp_dir"

    # Find the extracted directory
    local extracted_dir=$(find "$temp_dir" -type d -name "20*" | head -1)

    if [[ -d "$extracted_dir" ]]; then
        cp "$extracted_dir/list_sync.db" data/
        cp "$extracted_dir/config.enc" data/ 2>/dev/null || true
        echo "Database restored from $backup_file"
    else
        echo "Invalid backup file format"
        exit 1
    fi

    # Cleanup
    rm -rf "$temp_dir"

    # Restart ListSync
    docker compose start listsync
}

# Usage
case "$1" in
    backup)
        backup_database
        ;;
    restore)
        restore_database "$2"
        ;;
    *)
        echo "Usage: $0 {backup|restore backup_file.tar.gz}"
        exit 1
        ;;
esac
```

### Database Schema

The Go service owns the schema and applies it idempotently when the store opens.
There is no separate migration step: start the service against an existing
database and any missing tables, columns and indexes are created. Back up the
file before upgrading if you want a rollback point.

This comprehensive documentation now covers all aspects of ListSync's functionality, from basic usage to advanced enterprise deployment patterns, providing users with the detailed technical information they need to effectively use and extend the tool.
