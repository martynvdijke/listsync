# Multi-stage Dockerfile for Complete ListSync Web Application
# Includes: ListSync Core Service + Go Backend (with the statically exported
# Nuxt 4 frontend embedded in the binary; no Node runtime in the final image)

# Use specific Python version
ARG PYTHON_VERSION=3.12
# Nuxt 4.6 requires Node ^22.22.3 || ^24.15.0 || >=26.0.0, so node 20 can no
# longer build the frontend.
ARG NODE_VERSION=24

# Stage 1: Python Builder (ListSync + API)
FROM python:${PYTHON_VERSION}-slim AS python-builder

WORKDIR /usr/src/app

# Install build dependencies for Python packages that need compilation
RUN apt-get update && apt-get install -y --no-install-recommends \
    gcc \
    python3-dev \
    build-essential \
    && rm -rf /var/lib/apt/lists/*

# Install Poetry
RUN pip install poetry==1.8.3

# Copy Poetry configuration
COPY pyproject.toml poetry.lock ./

# Poetry settings
ENV POETRY_NO_INTERACTION=1 \
    POETRY_VIRTUALENVS_IN_PROJECT=1 \
    POETRY_VIRTUALENVS_CREATE=true \
    POETRY_CACHE_DIR=/tmp/poetry_cache

# Build virtual environment with dependencies. The `api` group (FastAPI, uvicorn,
# pydantic, psutil) is installed here and only here: pyproject.toml is the single
# dependency manifest, so there is no api_requirements.txt to keep in sync.
RUN --mount=type=cache,target=/tmp/poetry_cache poetry install --only main,api --no-root

# Stage 2: Node.js Builder (Frontend)
FROM node:${NODE_VERSION}-slim AS node-builder

WORKDIR /app/frontend

# The browser only talks to the Nuxt origin; server/routes/api proxies to the
# backend. NUXT_PUBLIC_API_URL is deliberately not set to a backend address.
ARG NUXT_PUBLIC_API_URL=""
ENV NUXT_PUBLIC_API_URL=""

# Copy package files
COPY listsync-nuxt/package*.json ./

# Install all dependencies (including dev dependencies for build) - clean install for Linux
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

# Stage 3: Go Backend Builder (replaces the FastAPI process at runtime)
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

# Stage 4: Final Runtime Image
FROM python:${PYTHON_VERSION}-slim AS runtime

# Install system dependencies for Chrome, Node.js, and process management
RUN apt-get update && apt-get install -y --no-install-recommends \
    # Chrome dependencies
    wget \
    unzip \
    libnss3 \
    libxss1 \
    libasound2 \
    fonts-liberation \
    libappindicator3-1 \
    libgbm-dev \
    libgtk-3-0 \
    libx11-xcb1 \
    libxtst6 \
    xdg-utils \
    libglib2.0-0 \
    libdrm2 \
    libxrandr2 \
    ca-certificates \
    xvfb \
    dbus-x11 \
    xauth \
    # curl for health checks and the Chrome download
    curl \
    # Process management
    supervisor \
    # Log rotation
    logrotate \
    # Timezone support
    tzdata \
    # JSON parsing for Chrome version detection
    jq \
    && rm -rf /var/lib/apt/lists/*

# Set timezone - use environment variable if provided, otherwise try to detect from host
ENV TZ=${TZ:-UTC}

# Enhanced timezone setup with abbreviation support
RUN if [ "$TZ" = "UTC" ]; then \
        # Try to detect timezone from host if mounted
        if [ -f /etc/timezone ]; then \
            TZ=$(cat /etc/timezone); \
        elif [ -L /etc/localtime ]; then \
            TZ=$(readlink /etc/localtime | sed 's|/usr/share/zoneinfo/||'); \
        fi; \
    fi && \
    # Create a simple timezone validation script
    echo '#!/bin/bash' > /tmp/validate_tz.sh && \
    echo 'python3 -c "' >> /tmp/validate_tz.sh && \
    echo 'import sys, os' >> /tmp/validate_tz.sh && \
    echo 'sys.path.insert(0, \"/usr/src/app\")' >> /tmp/validate_tz.sh && \
    echo 'try:' >> /tmp/validate_tz.sh && \
    echo '    from list_sync.utils.timezone_utils import normalize_timezone_input' >> /tmp/validate_tz.sh && \
    echo '    tz = normalize_timezone_input(os.environ.get(\"TZ\", \"UTC\"))' >> /tmp/validate_tz.sh && \
    echo '    print(tz)' >> /tmp/validate_tz.sh && \
    echo 'except:' >> /tmp/validate_tz.sh && \
    echo '    print(\"UTC\")' >> /tmp/validate_tz.sh && \
    echo '"' >> /tmp/validate_tz.sh && \
    chmod +x /tmp/validate_tz.sh && \
    # Set the timezone (will be validated later when Python modules are available)
    ln -snf /usr/share/zoneinfo/$TZ /etc/localtime && echo $TZ > /etc/timezone

# Install browser and driver based on architecture
ARG TARGETARCH

RUN echo "Building for architecture: $TARGETARCH" && \
    if [ "$TARGETARCH" = "amd64" ]; then \
        # AMD64: Use Chrome for Testing (latest stable)
        PLATFORM="linux64" && \
        echo "Fetching latest Chrome for Testing version..." && \
        CHROME_VERSION=$(curl -s "https://googlechromelabs.github.io/chrome-for-testing/last-known-good-versions-with-downloads.json" | \
            jq -r '.channels.Stable.version') && \
        CHROME_URL=$(curl -s "https://googlechromelabs.github.io/chrome-for-testing/last-known-good-versions-with-downloads.json" | \
            jq -r ".channels.Stable.downloads.chrome[] | select(.platform == \"$PLATFORM\") | .url") && \
        DRIVER_URL=$(curl -s "https://googlechromelabs.github.io/chrome-for-testing/last-known-good-versions-with-downloads.json" | \
            jq -r ".channels.Stable.downloads.chromedriver[] | select(.platform == \"$PLATFORM\") | .url") && \
        echo "Downloading Chrome ${CHROME_VERSION} for ${PLATFORM}" && \
        echo "Chrome URL: $CHROME_URL" && \
        echo "ChromeDriver URL: $DRIVER_URL" && \
        wget -O /tmp/chrome.zip "$CHROME_URL" && \
        unzip /tmp/chrome.zip -d /opt/ && \
        mv /opt/chrome-$PLATFORM /opt/chrome && \
        ln -sf /opt/chrome/chrome /usr/bin/google-chrome && \
        chmod +x /usr/bin/google-chrome && \
        rm /tmp/chrome.zip && \
        wget -O /tmp/chromedriver.zip "$DRIVER_URL" && \
        unzip /tmp/chromedriver.zip -d /opt/ && \
        mv /opt/chromedriver-$PLATFORM/chromedriver /usr/local/bin/ && \
        chmod +x /usr/local/bin/chromedriver && \
        rm /tmp/chromedriver.zip && \
        echo "Chrome and ChromeDriver installation completed for AMD64"; \
    elif [ "$TARGETARCH" = "arm64" ]; then \
        # ARM64: Use Chromium from Debian repos (more reliable for ARM)
        echo "Installing Chromium for ARM64 from Debian repositories..." && \
        apt-get update && \
        apt-get install -y --no-install-recommends chromium chromium-driver && \
        ln -sf /usr/bin/chromium /usr/bin/google-chrome && \
        ln -sf /usr/bin/chromedriver /usr/local/bin/chromedriver && \
        rm -rf /var/lib/apt/lists/* && \
        echo "Chromium installation completed for ARM64"; \
    else \
        echo "ERROR: Unsupported architecture: $TARGETARCH" && \
        exit 1; \
    fi && \
    # Verify installation
    google-chrome --version && \
    chromedriver --version

# Set environment variables for the final image
ENV TZ=GMT \
    SELENIUM_HOST=localhost \
    SELENIUM_PORT=4444 \
    RUNNING_IN_DOCKER=true \
    DISPLAY=:99 \
    SELENIUM_DRIVER_PATH=/usr/local/bin/chromedriver \
    PYTHONPATH=/usr/src/app \
    NO_SANDBOX=1

# Set working directory
WORKDIR /usr/src/app

# Copy Python virtual environment from builder
COPY --from=python-builder /usr/src/app/.venv .venv

# Copy the Go backend binary (serves the whole app, including the embedded
# static frontend, on 4222 — there is no Node runtime in this image)
COPY --from=go-builder /out/listsync /usr/local/bin/listsync

# Copy application source code
COPY . .

# "activate" Python venv
ENV PATH="/usr/src/app/.venv/bin:$PATH"

# Create necessary directories
RUN mkdir -p /usr/src/app/data /tmp/.X11-unix /var/log/supervisor && \
    chmod 1777 /tmp/.X11-unix

# Create wrapper script for listsync-core to output to both file and stdout
RUN echo '#!/bin/bash' > /usr/src/app/run-listsync-core.sh && \
    echo 'exec /usr/src/app/.venv/bin/python -m list_sync 2>&1 | while IFS= read -r line; do echo "$(date "+%Y-%m-%d %H:%M:%S") $line"; done | tee -a /var/log/supervisor/listsync-core.log' >> /usr/src/app/run-listsync-core.sh && \
    chmod +x /usr/src/app/run-listsync-core.sh

# Create timezone setup script that runs at startup
RUN echo '#!/bin/bash' > /usr/src/app/setup-timezone.sh && \
    echo '# Validate and set timezone using our timezone utilities' >> /usr/src/app/setup-timezone.sh && \
    echo 'cd /usr/src/app' >> /usr/src/app/setup-timezone.sh && \
    echo 'export PYTHONPATH=/usr/src/app' >> /usr/src/app/setup-timezone.sh && \
    echo 'VALIDATED_TZ=$(/usr/src/app/.venv/bin/python3 -c "' >> /usr/src/app/setup-timezone.sh && \
    echo 'import os, sys' >> /usr/src/app/setup-timezone.sh && \
    echo 'sys.path.insert(0, \"/usr/src/app\")' >> /usr/src/app/setup-timezone.sh && \
    echo 'try:' >> /usr/src/app/setup-timezone.sh && \
    echo '    from list_sync.utils.timezone_utils import normalize_timezone_input, set_system_timezone' >> /usr/src/app/setup-timezone.sh && \
    echo '    tz_input = os.environ.get(\"TZ\", \"UTC\")' >> /usr/src/app/setup-timezone.sh && \
    echo '    validated_tz = normalize_timezone_input(tz_input)' >> /usr/src/app/setup-timezone.sh && \
    echo '    set_system_timezone(validated_tz)' >> /usr/src/app/setup-timezone.sh && \
    echo '    print(f\"Timezone set to: {validated_tz} (from input: {tz_input})\", file=sys.stderr)' >> /usr/src/app/setup-timezone.sh && \
    echo '    print(validated_tz)' >> /usr/src/app/setup-timezone.sh && \
    echo 'except Exception as e:' >> /usr/src/app/setup-timezone.sh && \
    echo '    print(f\"Timezone setup failed: {e}, using UTC\", file=sys.stderr)' >> /usr/src/app/setup-timezone.sh && \
    echo '    print(\"UTC\")' >> /usr/src/app/setup-timezone.sh && \
    echo '"' >> /usr/src/app/setup-timezone.sh && \
    echo ')' >> /usr/src/app/setup-timezone.sh && \
    echo 'if [ "$VALIDATED_TZ" != "" ]; then' >> /usr/src/app/setup-timezone.sh && \
    echo '    export TZ="$VALIDATED_TZ"' >> /usr/src/app/setup-timezone.sh && \
    echo '    echo "Final timezone: $TZ"' >> /usr/src/app/setup-timezone.sh && \
    echo 'fi' >> /usr/src/app/setup-timezone.sh && \
    chmod +x /usr/src/app/setup-timezone.sh

# Create logrotate configuration for listsync-core.log
RUN echo '/var/log/supervisor/listsync-core.log {' > /etc/logrotate.d/listsync-core && \
    echo '    daily' >> /etc/logrotate.d/listsync-core && \
    echo '    rotate 30' >> /etc/logrotate.d/listsync-core && \
    echo '    compress' >> /etc/logrotate.d/listsync-core && \
    echo '    delaycompress' >> /etc/logrotate.d/listsync-core && \
    echo '    missingok' >> /etc/logrotate.d/listsync-core && \
    echo '    notifempty' >> /etc/logrotate.d/listsync-core && \
    echo '    create 644 root root' >> /etc/logrotate.d/listsync-core && \
    echo '    size 50M' >> /etc/logrotate.d/listsync-core && \
    echo '}' >> /etc/logrotate.d/listsync-core

# Create supervisor configuration
RUN echo "[supervisord]" > /etc/supervisor/conf.d/listsync.conf && \
    echo "nodaemon=true" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "user=root" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "logfile=/var/log/supervisor/supervisord.log" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "pidfile=/var/run/supervisord.pid" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "silent=true" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "loglevel=warn" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "[program:timezone-setup]" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "command=/usr/src/app/setup-timezone.sh" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "directory=/usr/src/app" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "autostart=true" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "autorestart=false" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "startsecs=0" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "startretries=1" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "exitcodes=0" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "stdout_logfile=/var/log/supervisor/timezone-setup.log" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "stderr_logfile=/var/log/supervisor/timezone-setup.log" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "stdout_logfile_maxbytes=1MB" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "stderr_logfile_maxbytes=1MB" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "redirect_stderr=true" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "priority=100" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "[program:xvfb]" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "command=/usr/bin/Xvfb :99 -screen 0 1024x768x24" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "autostart=true" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "autorestart=true" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "stdout_logfile=/var/log/supervisor/xvfb.log" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "stderr_logfile=/var/log/supervisor/xvfb.log" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "stdout_logfile_maxbytes=1MB" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "stderr_logfile_maxbytes=1MB" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "redirect_stderr=true" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "priority=200" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "[program:listsync]" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "command=/usr/local/bin/listsync" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "directory=/usr/src/app" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "environment=LISTS_SYNC_HOST=\"0.0.0.0\",LISTS_SYNC_PORT=\"4222\",LISTS_SYNC_DB=\"/usr/src/app/data/list_sync.db\",LISTS_SYNC_DATA_DIR=\"/usr/src/app/data\",LISTS_SYNC_ENV_FILE=\"/usr/src/app/.env\",LISTS_SYNC_ENCRYPTION_KEY_FILE=\"/usr/src/app/data/.encryption_key\",LISTS_SYNC_ENGINE_ENABLED=\"false\"" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "autostart=true" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "autorestart=true" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "stdout_logfile=/var/log/supervisor/listsync.log" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "stderr_logfile=/var/log/supervisor/listsync.log" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "stdout_logfile_maxbytes=10MB" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "stderr_logfile_maxbytes=10MB" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "redirect_stderr=true" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "priority=300" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "[program:listsync-core]" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "command=/usr/src/app/run-listsync-core.sh" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "directory=/usr/src/app" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "autostart=true" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "autorestart=true" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "stdout_logfile=/dev/stdout" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "stderr_logfile=/dev/stderr" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "stdout_logfile_maxbytes=0" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "stderr_logfile_maxbytes=0" >> /etc/supervisor/conf.d/listsync.conf && \
    echo "priority=500" >> /etc/supervisor/conf.d/listsync.conf

# Expose ports
EXPOSE 4222

# Health check: the Go service is the only HTTP origin and serves the health
# route publicly (and the embedded frontend) on 4222.
HEALTHCHECK --interval=30s --timeout=10s --start-period=60s --retries=3 \
    CMD curl -f http://localhost:4222/api/system/health

# Start all services with supervisor
CMD ["/usr/bin/supervisord", "-c", "/etc/supervisor/conf.d/listsync.conf"]
