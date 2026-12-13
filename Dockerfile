# Multi-stage Dockerfile for ListSync.
#
# The final image is a single Go process: the Go service serves the API and the
# statically exported Nuxt frontend (embedded in the binary) on 4222 and runs
# the sync engine in-process. There is no Python runtime, no Node runtime and
# no browser automation in the image.

# Nuxt 4.6 requires Node ^22.22.3 || ^24.15.0 || >=26.0.0.
ARG NODE_VERSION=24

# Stage 1: Node.js Builder (static frontend export)
FROM node:${NODE_VERSION}-slim AS node-builder

WORKDIR /app/frontend

# The browser only talks to the Nuxt origin; server/routes/api proxies to the
# backend. NUXT_PUBLIC_API_URL is deliberately not set to a backend address.
ARG NUXT_PUBLIC_API_URL=""
ENV NUXT_PUBLIC_API_URL=""

# Copy package files
COPY listsync-nuxt/package*.json ./

# Install all dependencies (including dev dependencies for build)
RUN npm ci

# Copy frontend source (excluding node_modules to avoid Windows-specific files)
COPY listsync-nuxt/pages ./pages
COPY listsync-nuxt/components ./components
COPY listsync-nuxt/composables ./composables
COPY listsync-nuxt/stores ./stores
COPY listsync-nuxt/services ./services
COPY listsync-nuxt/server ./server
COPY listsync-nuxt/types ./types
COPY listsync-nuxt/utils ./utils
COPY listsync-nuxt/layouts ./layouts
COPY listsync-nuxt/assets ./assets
COPY listsync-nuxt/public ./public
COPY listsync-nuxt/nuxt.config.ts ./
COPY listsync-nuxt/tailwind.config.js ./
COPY listsync-nuxt/tsconfig.json ./
COPY listsync-nuxt/app.vue ./
COPY listsync-nuxt/error.vue ./

# Ensure proper permissions for Node.js binaries
RUN chmod +x node_modules/.bin/*

# Build the static export. `nuxt generate` (ssr:false) writes the prebuilt
# browser app to .output/public; the Go binary embeds that directory.
RUN npm run generate

# Stage 2: Go Backend Builder
FROM golang:1.27.5-alpine AS go-builder

WORKDIR /src
# Copy module files first so dependency layers cache across source edits.
COPY backend/go.mod backend/go.sum ./
RUN go mod download

COPY backend/ ./
# Embed the real static export over the tracked placeholder so this same binary
# serves the frontend. The placeholder index.html stays in git for clean builds.
COPY --from=node-builder /app/frontend/.output/public/ ./internal/webui/dist/
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/listsync ./cmd/listsync

# Stage 3: Final Runtime Image
FROM debian:bookworm-slim AS runtime

# Runtime needs: CA certificates for outbound HTTPS, tzdata for TZ, curl for the
# container healthcheck, and supervisor to run the single program.
RUN apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates \
    tzdata \
    curl \
    supervisor \
    && rm -rf /var/lib/apt/lists/*

ENV TZ=UTC \
    RUNNING_IN_DOCKER=true

WORKDIR /usr/src/app

# The Go binary serves the API and the embedded frontend on 4222.
COPY --from=go-builder /out/listsync /usr/local/bin/listsync
# Ship the collections catalogue in the default data directory; a mounted
# ./data volume can override it.
COPY data/popular-collections-revised.json ./data/popular-collections-revised.json

# Create the runtime directories supervisor writes logs into.
RUN mkdir -p /usr/src/app/data /var/log/supervisor

# Supervisor runs exactly one program: listsync.
RUN printf '%s\n' \
    '[supervisord]' \
    'nodaemon=true' \
    'user=root' \
    'logfile=/var/log/supervisor/supervisord.log' \
    'pidfile=/var/run/supervisord.pid' \
    'silent=true' \
    'loglevel=warn' \
    '' \
    '[program:listsync]' \
    'command=/usr/local/bin/listsync' \
    'directory=/usr/src/app' \
    'environment=LISTS_SYNC_HOST="0.0.0.0",LISTS_SYNC_PORT="4222",LISTS_SYNC_DB="/usr/src/app/data/list_sync.db",LISTS_SYNC_DATA_DIR="/usr/src/app/data",LISTS_SYNC_ENV_FILE="/usr/src/app/.env",LISTS_SYNC_ENCRYPTION_KEY_FILE="/usr/src/app/data/.encryption_key",LISTS_SYNC_ENGINE_ENABLED="true"' \
    'autostart=true' \
    'autorestart=true' \
    'stdout_logfile=/dev/stdout' \
    'stdout_logfile_maxbytes=0' \
    'redirect_stderr=true' \
    > /etc/supervisor/conf.d/listsync.conf

EXPOSE 4222

# The Go service is the only HTTP origin and serves the health route publicly
# (plus the embedded frontend) on 4222.
HEALTHCHECK --interval=30s --timeout=10s --start-period=60s --retries=3 \
    CMD curl -f http://localhost:4222/api/system/health

CMD ["/usr/bin/supervisord", "-c", "/etc/supervisor/conf.d/listsync.conf"]
