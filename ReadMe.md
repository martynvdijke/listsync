<div align="center">

![ListSync Logo](https://s.2ya.me/api/shares/Ou6EHcqD/files/6db8707a-037e-46ed-bbfe-bcf35ba2b31c)
![GitHub last commit](https://img.shields.io/github/last-commit/woahai321/list-sync?style=for-the-badge&color=8b5cf6&labelColor=6b21a8&logo=github&logoColor=white)
![GitHub issues](https://img.shields.io/github/issues/woahai321/list-sync?style=for-the-badge&color=8b5cf6&labelColor=6b21a8&logo=github&logoColor=white)
![GitHub stars](https://img.shields.io/github/stars/woahai321/list-sync?style=for-the-badge&color=8b5cf6&labelColor=6b21a8&logo=github&logoColor=white)
![GitHub release](https://img.shields.io/github/v/release/woahai321/list-sync?style=for-the-badge&color=8b5cf6&labelColor=6b21a8&logo=github&logoColor=white)
![Docker](https://img.shields.io/badge/Docker-Ready-8b5cf6?style=for-the-badge&labelColor=6b21a8&logo=docker&logoColor=white)
![Go](https://img.shields.io/badge/Go-1.27-8b5cf6?style=for-the-badge&labelColor=6b21a8&logo=go&logoColor=white)
[![Website](https://img.shields.io/badge/Website-soluify.com-8b5cf6?style=for-the-badge&labelColor=6b21a8&logo=data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAABAAAAAQCAYAAAAf8/9hAAAACXBIWXMAAAsTAAALEwEAmpwYAAABKElEQVQ4jZXTMUoDQRQG4C+7YmFhYSHYWFgIHkAQPICFhYcQBEEQxGNYWHgIC0H0BsELWFhYWAQLC2GzxSzsLrOz2f0hMDDvzXvfzLz3ZkopKKMxxrjHJc7wjjd0UgpfZRYVgbM4P2AevZzEHlZwiU5KYa8QmMUNtnCMh5TCqCR0jgF6eEQfq1jHFfbRxHFKYVQQWMQIZxjGehObeEUH7ZTCJCcYx2Ub99jGEEtYwDnWsIk2LlIK/ZzALK7RwlKsPWMppfAc/m+0UwrTnKCBHt7iZnlp5/GCVkrhKyd4wg5WYv6NTkrhNSdoRd0b2Cg0z0dOcIj9uHnePG/+t/k3wR/kyUNUdQE+UAAAAABJRU5ErkJgg==)](https://soluify.com/)
[![LinkedIn](https://img.shields.io/badge/LinkedIn-Follow-8b5cf6?style=for-the-badge&labelColor=6b21a8&logo=linkedin)](https://www.linkedin.com/company/soluify)

</div>

---

## 🍿 What is ListSync?

ListSync automatically syncs your watchlists from IMDb, Trakt and many more with Overseerr/Jellyseerr. No more manual adding - just add movies, shows, and anime to your favorite watchlist, and they'll appear in your media server automatically.

<div align="center">

[![Installation Guide](https://img.shields.io/badge/🍿_Installation_Guide-8b5cf6?style=for-the-badge&labelColor=6b21a8)](#-getting-started)
[![List Setup Guide](https://img.shields.io/badge/🍿_List_Setup_Guide-8b5cf6?style=for-the-badge&labelColor=6b21a8)](#-api-keys--list-configuration)
[![Documentation](https://img.shields.io/badge/🍿_Documentation-8b5cf6?style=for-the-badge&labelColor=6b21a8)](docs/)

</div>

---

## 🍿 Modern Web Dashboard

ListSync includes a **web dashboard** built with Nuxt 3 and Vue 3, providing an interface to manage all your sync operations without touching config files.

<div align="center">
  <img src="https://s.2ya.me/api/shares/7efcbyD3/files/312d01e4-ff3d-4a96-839d-dfd4f5d40797" alt="ListSync Web Dashboard" width="100%" style="border-radius: 10px; border: 1px solid #8b5cf6;">
</div>

<details>
<summary><strong>📸 View More Screenshots</strong></summary>

### Setup Wizard
Access the dashboard at `http://localhost:4222` and complete the setup wizard to connect your media server and watchlists.

<div align="center">
  <img src="https://s.2ya.me/api/shares/7efcbyD3/files/2e49f9cb-0d3c-4c3d-90d5-0af1107a7a77" alt="Dashboard Setup Wizard" width="100%" style="border-radius: 10px; border: 1px solid #8b5cf6;">
  <p><em>Easy-to-use setup wizard for first-time configuration.</em></p>
</div>

### Collections
ListSync now supports browsing and syncing entire movie franchises.

<div align="center">
  <img src="https://s.2ya.me/api/shares/7efcbyD3/files/86e4a372-ddc2-4a13-8d22-b55f587f803c" alt="Collections Sync Feature" width="100%" style="border-radius: 10px; border: 1px solid #8b5cf6;">
  <p><em>Sync full collections with a single click.</em></p>
</div>

</details>

---

## 🍿 Quick Start

**No configuration files needed!** Just run the container and open your browser.

```bash
docker run -d --name listsync -p 4222:4222 -v listsync-data:/usr/src/app/data ghcr.io/woahai321/list-sync:main
```

> **That's it!** Now go to [http://localhost:4222](http://localhost:4222) to finish setup.
> The Go service serves both the dashboard and the API on this single origin.

---

## 🍿 Getting Started

## 🍿 Docker Deployment

<details open>
<summary>🍿 <strong>Full Stack Deployment</strong> (Recommended)</summary>

```bash
# Clone and setup
git clone https://github.com/Woahai321/list-sync.git && cd list-sync

# (Optional: Configure a .env file)
# Use pre-built image
docker-compose up -d

# Or build from source
docker-compose -f docker-compose.local.yml up -d --build
```

**Access:**
- Dashboard and API: `http://localhost:4222` (single origin; the Go service serves the embedded frontend and the JSON API)
- Health: `http://localhost:4222/api/system/health`

> A single Go service serves the API, the embedded frontend and the sync engine in one container managed by supervisor. There is no Node or Python runtime.

> Transition release: the compose files also publish `3222` to the same container port so the old `host:3222` browser origin keeps working. It can be removed after clients have moved to 4222.

</details>

<details>
<summary>🍿 <strong>Option 2: Running ListSync locally (Without Docker)</strong></summary>

### **Prerequisites**
- Go 1.27+, Node.js 18+ (only for the frontend dev server), Git

### **Setup**

```bash
git clone https://github.com/Woahai321/list-sync.git && cd list-sync
cd listsync-nuxt && npm install && cd ..
```

### **Configuration**

Create `.env` file with:
```bash
OVERSEERR_URL=http://your-overseerr:5055
OVERSEERR_API_KEY=your-api-key-here
IMDB_LISTS=top
```

### **Start**

**Go service (API, sync engine and the embedded production frontend):**
```bash
cd backend && go run ./cmd/listsync
```

**Optional Nuxt dev server (hot reload):**
```bash
cd listsync-nuxt && npm run dev
```

**Access (development):**
- Production-style UI and API: `http://localhost:4222`
- Nuxt dev server (proxies `/api` to the Go backend): `http://localhost:3222`
- Health: `http://localhost:4222/api/system/health`

The shipped image serves the dashboard and the API together on `:4222`; Node is not part of it.

</details>

---

## 🍿 API Keys & List Configuration

### 🔑 API Keys

<details>
<summary>🔑 Trakt API Configuration (Required)</summary>

### **Setting up Trakt API Access**

ListSync now uses the **official Trakt API v2** for improved reliability and performance. To use Trakt lists, you need to configure API credentials:

#### **Step 1: Create a Trakt Application**
1. Go to [https://trakt.tv/oauth/applications](https://trakt.tv/oauth/applications)
2. Click **"New Application"**
3. Fill in the required fields:
   - **Name**: `ListSync` (or any name you prefer)
   - **Redirect URI**: `urn:ietf:wg:oauth:2.0:oob` (not used but required)
   - Other fields can be left as default
4. Click **"Save App"**

#### **Step 2: Get Your Client ID**
1. After creating the app, you'll see your **Client ID** and **Client Secret**
2. Copy the **Client ID** (the Client Secret is not needed for ListSync)

#### **Step 3: Configure ListSync**
Add your Client ID to your `.env` file or via the web dashboard:
```bash
# Trakt API Configuration
TRAKT_CLIENT_ID=your_client_id_here
```

</details>

<details>
<summary>🔑 TMDB API Configuration (Optional)</summary>

### **Setting up TMDB API Access**

ListSync can use the official TMDB API for improved reliability and performance. To use TMDB lists with API access, you need to configure API credentials:

#### **Step 1: Create a TMDB Account**
1. Go to [https://www.themoviedb.org/settings/api](https://www.themoviedb.org/settings/api)
2. Click **"Request an API Key"**
3. Fill in the required fields:
   - **Application Name**: `ListSync` (or any name you prefer)
   - **Application Summary**: `Media list synchronization tool`
   - **Application URL**: `https://github.com/Woahai321/list-sync`
4. Click **"Submit"**

#### **Step 2: Get Your API Key**
1. After approval, you'll receive your **API Key (v3 auth)**
2. Copy the API key

#### **Step 3: Configure ListSync**
Add your API key to your `.env` file or via the web dashboard:
```bash
# TMDB API Configuration
TMDB_KEY=your_api_key_here
```
</details>

---

### 🍿 List Providers

ListSync's Go service supports these providers:

| Provider | Lists |
|---|---|
| `imdb` | IMDb charts and lists over HTTP/JSON |
| `trakt` | Trakt user lists and watchlists |
| `trakt_special` | Trending / popular / anticipated shortcuts |
| `anilist` | AniList anime lists |
| `simkl` | Configured, but list fetching returns empty by design |
| `stevenlu` | Steven Lu popular movies |
| `tmdb` | TMDB lists |
| `collections` | Curated collection catalogue |

> **No browser automation.** Letterboxd, MDBList, TVDB lists and IMDb's
> browser fallback are **no longer supported**: they require Selenium/Chrome,
> which ListSync no longer ships. `simkl` list fetching returns empty by design
> because the Simkl API only exposes authenticated watchlists, not custom
> public lists.

<details>
<summary>📋 IMDb</summary>

#### **Using the Raw URL**:
1. Navigate to your IMDb list in your browser.  
2. Copy the URL from the address bar. Examples:  
   - Custom lists: `https://www.imdb.com/list/ls012345678/`  
   - IMDb charts: `https://www.imdb.com/chart/top/` (Top 250), `https://www.imdb.com/chart/boxoffice/` (Box Office)  
   - Watchlists: `https://www.imdb.com/user/ur12345678/watchlist`  
3. Paste the URL directly into ListSync.

#### **Using the List ID**:
1. Look at the URL:  
   - Custom lists: `ls012345678`  
   - IMDb charts: Use the chart name (e.g., `top`, `boxoffice`)  
   - Watchlists: `ur12345678`  
2. Use the list ID in ListSync.

#### **Supported IMDb Charts**:
- `top` (Top 250 Movies)  
- `boxoffice` (Box Office)  
- `moviemeter` (MovieMeter)  
- `tvmeter` (TVMeter)  
</details>

<details>
<summary>📋 Trakt</summary>

#### **Using the Raw URL**:
1. Navigate to your Trakt list in your browser.  
2. Copy the URL from the address bar. Examples:  
   - **User Watchlist**: `https://trakt.tv/users/username/watchlist`
   - **Custom List**: `https://app.trakt.tv/users/username/lists/listname`  
3. Paste the URL directly into ListSync.

#### **Trakt Special Lists**:
ListSync supports a shortcut format of `list-type:media-type`. Examples:
- `trending:movies` - Top trending movies
- `popular:shows` - Popular TV shows
- `anticipated:movies` - Most anticipated movies

**Available Types**:
- **List types**: trending, popular, anticipated, watched, boxoffice, streaming, favorited
- **Media types**: movies, shows

Note: The boxoffice list type is only available for movies.

These special lists sync a configurable number of items (default: 20, can be set via TRAKT_SPECIAL_ITEMS_LIMIT environment variable).
</details>

<details>
<summary>📋 TMDB</summary>

#### **Using the Raw URL**:
1. Navigate to your TMDB list in your browser.
2. Copy the URL from the address bar. Examples:
   - `https://www.themoviedb.org/list/12345`
   - `https://www.themoviedb.org/list/67890-my-favorite-movies`
3. Paste the URL directly into ListSync.

**Note**: TMDB lists require the full URL format for proper access.
</details>

<details>
<summary>📋 TVDB</summary>

TVDB lists are **no longer supported** — they require browser automation, which
ListSync no longer ships.
</details>

<details>
<summary>📋 Letterboxd</summary>

Letterboxd lists are **no longer supported** — they require web scraping/browser
automation, which ListSync no longer ships.
</details>

<details>
<summary>📋 AniList</summary>

#### **Using the Raw URL**:
1. Navigate to your AniList profile in your browser.  
2. Copy the URL from the address bar. Examples:
   - **All Lists**: `https://anilist.co/user/username/animelist`  
   - **Specific Status**: `https://anilist.co/user/username/animelist/Planning`
3. Paste the URL directly into ListSync.

#### **Using Just the Username**:
1. You can also just enter the username:
   - `username`
2. This will sync all their anime lists (Watching, Planning, Completed, etc.)

#### **Supported List Statuses**:
- ✅ **Planning** - Anime planned to watch
- ✅ **Watching** - Currently watching
- ✅ **Completed** - Finished anime
- ✅ **Paused** - On hold
- ✅ **Dropped** - Dropped anime
- ✅ **Custom Lists** - User-created custom lists

**Note**: Anime titles are automatically resolved to TMDB IDs via the TMDB API for Overseerr compatibility. Resolution works with both English and Romaji titles.
</details>

<details>
<summary>📋 MDBList</summary>

MDBList lists are **no longer supported** — they require browser automation,
which ListSync no longer ships.
</details>

<details>
<summary>📋 SIMKL</summary>

**SIMKL list fetching returns empty by design.** The Simkl API only supports
authenticated user watchlists; it does not expose custom public lists. The
provider is configured but yields no items.

**Please use Trakt, IMDb, AniList or another supported provider for list syncing.**
</details>

<details>
<summary>📋 Steven Lu</summary>

This is a curated list of popular movies maintained by Steven Lu, available at:
- `https://s3.amazonaws.com/popular-movies/movies.json`

To enable this list, simply add the below variable:
- `STEVENLU_LISTS=stevenlu`

This will be recognized as the Steven Lu Popular Movies list.
</details>


## 🍿 Configuration

<details>
<summary>🍿 <strong>Basic Configuration</strong></summary>

### **Essential Settings**

All you need is a `.env` file with four settings:

```bash
OVERSEERR_URL=http://your-overseerr:5055    # Your Overseerr/Jellyseerr URL
OVERSEERR_API_KEY=your-api-key-here         # Get from Overseerr Settings → General
TRAKT_CLIENT_ID=your-api-key-here           # Trakt API Client ID
IMDB_LISTS=top                              # Start with IMDb Top 250
```

**Optional Settings:**
```bash
SYNC_INTERVAL=24          # Hours between syncs (default: 24)
AUTOMATED_MODE=true       # Enable automatic syncing (default: true)
OVERSEERR_4K=false        # Request 4K versions (default: false)
GOTIFY_URL=                                             # Self-hosted Gotify base URL, e.g. https://gotify.example.com
GOTIFY_TOKEN=                                           # Gotify application token (Apps page); set both to enable
TZ=America/New_York       # Your timezone (default: GMT)

# API Keys for Enhanced Functionality (Optional)
TMDB_KEY=...              # TMDB API Key (for better performance)

# List Configuration
IMDB_LISTS=top,boxoffice  # IMDb lists to sync
TRAKT_LISTS=...           # Trakt lists to sync
ANILIST_LISTS=...         # AniList anime lists to sync (username or full URL)
TMDB_LISTS=...            # TMDB lists to sync (full URLs)
STEVENLU_LISTS=stevenlu   # Steven Lu popular movies
```

</details>

<details>
<summary>🍿 <strong>Built-in Provider Presets</strong></summary>

### **One-Click Presets**

The **Add List** wizard includes over 50+ curated presets. Just select and sync.

#### **1. 📊 IMDb**
| Category | Presets (Click to Preview) |
| :--- | :--- |
| **Charts** | [Top 250](https://www.imdb.com/chart/top/), [Box Office](https://www.imdb.com/chart/boxoffice/), [MovieMeter](https://www.imdb.com/chart/moviemeter/), [TVMeter](https://www.imdb.com/chart/tvmeter/) |
| **Festivals** | [London Film Festival 2025](https://www.imdb.com/list/ls4155557236/), [Sundance 2025](https://www.imdb.com/list/ls595865777/) |

#### **2. 📈 Trakt**
| Category | Presets (Click to Preview) |
| :--- | :--- |
| **Streaming (Movies)** | [Netflix](https://trakt.tv/users/garycrawfordgc/lists/netflix-movies), [Amazon Prime](https://trakt.tv/users/garycrawfordgc/lists/amazon-prime-movies), [Disney+](https://trakt.tv/users/garycrawfordgc/lists/disney-movies), [Hulu](https://trakt.tv/users/garycrawfordgc/lists/hulu-movies) |
| **Streaming (Shows)** | [Netflix](https://trakt.tv/users/garycrawfordgc/lists/netflix-shows), [Amazon Prime](https://trakt.tv/users/garycrawfordgc/lists/amazon-prime-shows), [Disney+](https://trakt.tv/users/garycrawfordgc/lists/disney-shows), [Hulu](https://trakt.tv/users/garycrawfordgc/lists/hulu-shows), [HBO](https://trakt.tv/users/garycrawfordgc/lists/hbo-shows), [BBC](https://trakt.tv/users/garycrawfordgc/lists/bbc-shows) |
| **Genres (Movies)** | [Action](https://trakt.tv/users/garycrawfordgc/lists/action), [Comedy](https://trakt.tv/users/garycrawfordgc/lists/comedy), [Crime](https://trakt.tv/users/garycrawfordgc/lists/crime), [Drama](https://trakt.tv/users/garycrawfordgc/lists/drama), [Horror](https://trakt.tv/users/garycrawfordgc/lists/horror), [Sci-Fi](https://trakt.tv/users/garycrawfordgc/lists/sci-fi), [Thriller](https://trakt.tv/users/garycrawfordgc/lists/thriller), [History](https://trakt.tv/users/garycrawfordgc/lists/history), [War](https://trakt.tv/users/garycrawfordgc/lists/war), [80's Movies](https://trakt.tv/users/garycrawfordgc/lists/80-s-movies) |
| **Genres (Shows)** | [Comedy](https://trakt.tv/users/garycrawfordgc/lists/comedy-shows), [Crime](https://trakt.tv/users/garycrawfordgc/lists/crime-shows), [Drama](https://trakt.tv/users/garycrawfordgc/lists/drama-shows), [Horror](https://trakt.tv/users/garycrawfordgc/lists/horror-shows), [Sci-Fi](https://trakt.tv/users/garycrawfordgc/lists/sci-fi-shows) |
| **Popular & Latest** | [Top Movies](https://trakt.tv/users/garycrawfordgc/lists/top-movies), [Top Movies of the Week](https://trakt.tv/users/garycrawfordgc/lists/top-movies-of-the-week), [Latest Releases](https://trakt.tv/users/garycrawfordgc/lists/latest-releases), [Latest Blu-ray Releases](https://trakt.tv/users/garycrawfordgc/lists/latest-blu-ray-releases), [Latest TV Shows](https://trakt.tv/users/garycrawfordgc/lists/latest-tv-shows) |
| **Recommendations** | [Gary Recommends](https://trakt.tv/users/garycrawfordgc/lists/gary-recommends), [Recommended Movies](https://trakt.tv/users/garycrawfordgc/lists/recommended-movies), [Movies from the Last Decade](https://trakt.tv/users/garycrawfordgc/lists/movies-from-the-last-decade-couchmoney-tv), [TV Recommendations](https://trakt.tv/users/garycrawfordgc/lists/tv-recommendations-couchmoney-tv) |
| **Regional/Other** | [UK Shows](https://trakt.tv/users/garycrawfordgc/lists/uk-shows), [Video Nasties](https://trakt.tv/users/garycrawfordgc/lists/video-nasties), [Collaborations](https://trakt.tv/users/garycrawfordgc/lists/collaborations) |

#### **3. ⚡ Trakt Special**
| Category | Presets (Click to Preview) |
| :--- | :--- |
| **Movies** | [Trending](https://trakt.tv/movies/trending), [Popular](https://trakt.tv/movies/popular), [Anticipated](https://trakt.tv/movies/anticipated), [Most Watched](https://trakt.tv/movies/watched), [Box Office](https://trakt.tv/movies/boxoffice) |
| **TV Shows** | [Trending](https://trakt.tv/shows/trending), [Popular](https://trakt.tv/shows/popular), [Anticipated](https://trakt.tv/shows/anticipated), [Most Watched](https://trakt.tv/shows/watched) |

#### **4. 🍅 Steven Lu**
| Category | Presets (Click to Preview) |
| :--- | :--- |
| **Collections** | [All Movies (Unfiltered)](https://movies.stevenlu.com/all-movies.json), [Original Collection](https://movies.stevenlu.com/) |
| **Metacritic** | [Min 50](https://movies.stevenlu.com/movies-metacritic-min50.json), [Min 60](https://movies.stevenlu.com/movies-metacritic-min60.json), [Min 70](https://movies.stevenlu.com/movies-metacritic-min70.json), [Min 80](https://movies.stevenlu.com/movies-metacritic-min80.json) |
| **IMDb** | [Min 5.0](https://movies.stevenlu.com/movies-imdb-min5.json), [Min 6.0](https://movies.stevenlu.com/movies-imdb-min6.json), [Min 7.0](https://movies.stevenlu.com/movies-imdb-min7.json), [Min 8.0](https://movies.stevenlu.com/movies-imdb-min8.json) |
| **Rotten Tomatoes** | [Min 50](https://movies.stevenlu.com/movies-rottentomatoes-min50.json), [Min 60](https://movies.stevenlu.com/movies-rottentomatoes-min60.json), [Min 70](https://movies.stevenlu.com/movies-rottentomatoes-min70.json), [Min 80](https://movies.stevenlu.com/movies-rottentomatoes-min80.json) |

#### **5. 🎭 TMDB**
| Category | Presets (Click to Preview) |
| :--- | :--- |
| **Charts** | [Top 250 IMDB](https://www.themoviedb.org/list/634), [IMDB 50 Most Popular](https://www.themoviedb.org/list/6709), [Top 10 Movies](https://www.themoviedb.org/list/8285446) |
| **Box Office** | [All Time Box Office](https://www.themoviedb.org/list/9024) |

</details>

<details>
<summary>🍿 <strong>Timezone Configuration</strong></summary>

### **Configure Your Local Timezone**

ListSync automatically timestamps all sync activities and displays them in the web interface. To ensure timestamps match your local time, configure your timezone using **any of the three supported formats** below.

ListSync supports **three timezone formats** for maximum flexibility:

#### **1️⃣ IANA Timezone Names (Recommended - Handles DST Automatically)**
```yaml
# docker-compose.yml or .env file
environment:
  - TZ=Europe/Paris           # France (CET/CEST with DST)
  - TZ=America/New_York       # US Eastern (EST/EDT with DST)
  - TZ=America/Los_Angeles    # US Pacific (PST/PDT with DST)
  - TZ=America/Chicago        # US Central (CST/CDT with DST)
  - TZ=Asia/Tokyo             # Japan
  - TZ=Australia/Sydney       # Australia Eastern
  - TZ=Europe/London          # UK (GMT/BST with DST)
```

#### **2️⃣ Common Abbreviations (Simple & Familiar)**
```yaml
# docker-compose.yml or .env file
environment:
  - TZ=EST                    # US Eastern Standard Time
  - TZ=PST                    # US Pacific Standard Time
  - TZ=CET                    # Central European Time
  - TZ=GMT                    # Greenwich Mean Time
  - TZ=BST                    # British Summer Time
  - TZ=AEST                   # Australian Eastern Standard Time
```

#### **3️⃣ UTC/GMT Offsets (Universal & Simple)**
```yaml
# docker-compose.yml or .env file
environment:
  # UTC offsets
  - TZ=UTC                    # Coordinated Universal Time
  - TZ=UTC+1                  # Central European Time
  - TZ=UTC-5                  # US Eastern Time
  - TZ=UTC-8                  # US Pacific Time
  - TZ=UTC+8                  # China/Singapore Time
  - TZ=UTC+5:30               # India Standard Time

  # GMT offsets (equivalent to UTC)
  - TZ=GMT+1                  # Central European Time
  - TZ=GMT-5                  # US Eastern Time
```

#### **🔍 Finding Your Timezone**

- **🍿 IANA Names**: [Wikipedia TZ Database](https://en.wikipedia.org/wiki/List_of_tz_database_time_zones)
- **🍿 UTC Offsets**: [timeanddate.com/time/zones](https://www.timeanddate.com/time/zones/)
- **🖥️ Linux/macOS**: Run `timedatectl` or `cat /etc/timezone`
- **🪟 Windows**: Check "Time zone" in Settings → Time & Language

#### **🍿 Which Format Should I Use?**

| Format | Best For | Handles DST? | Example |
|--------|----------|--------------|---------|
| **IANA Names** | Production use | ✅ Yes | `Europe/Paris` |
| **Abbreviations** | Quick setup | ✅ Yes | `EST`, `CET` |
| **UTC/GMT Offsets** | Testing, fixed offsets | ❌ No | `UTC+1`, `GMT-5` |

> **Tip**: Use **IANA timezone names** for production deployments as they automatically handle Daylight Saving Time (DST) transitions!

</details>
</details>

---
## 🍿 Compatibility

<details open>
<summary>🍿 SeerrBridge Integration</summary>


[![SeerrBridge](https://img.shields.io/badge/SeerrBridge-Compatible-blue?style=for-the-badge&logo=github)](https://github.com/Woahai321/SeerrBridge)

SeerrBridge is our companion application that provides an alternative to traditional \*arr stack (Radarr/Sonarr) setup. It works alongside ListSync to create a complete media management solution:

- **Automated Processing**: When ListSync adds requests to Jellyseerr/Overseerr, SeerrBridge automatically processes them
- **Browser Automation**: Uses Selenium to automate media fetching through Debrid Media Manager
- **Simplified Setup**: Eliminates the need for complex \*arr stack configuration

#### How ListSync & SeerrBridge Work Together

1. ListSync adds media requests to Jellyseerr/Overseerr
2. SeerrBridge detects the requests via webhook
3. SeerrBridge automatically processes the requests through DMM
4. Media becomes available in your RD library

For detailed information about SeerrBridge, visit the [SeerrBridge Repository](https://github.com/Woahai321/SeerrBridge).
</details>

---

## 🍿 System Architecture

<details>
<summary><strong>View System Architecture Diagram</strong></summary>

```mermaid
%%{init: {'flowchart': {'diagramPadding': 20, 'nodeSpacing': 25, 'rankSpacing': 35, 'curve': 'linear'}}}%%
graph LR
    %% Condensed Flow with Reduced Text and More Padding

    %% UI
    subgraph ui["User Interaction"]
        U["🍿 User Opens Dashboard\n(localhost:4222)"] --> B["🔌 Go Service\n(Port 4222)\nAPI + embedded frontend"]
    end

    %% Core
    subgraph core["Core System"]
        B --> C["⚙️ Sync Engine (Go)\n(in-process)"] --> DB[("💾 SQLite DB\n(Lists, History)")]
    end

    %% Providers
    subgraph prov["Data Providers"]
        C --> P["🍿 Provider System\n(HTTP / JSON only)"]
        subgraph api["Direct APIs"]
            P --> Tr["🔗 Trakt API --> 🍿 Trakt\n(Lists, Trending)"]
            P --> Tm["🎭 TMDB API --> 🍿 TMDB\n(Lists, Collections)"]
            P --> A["🍿 AniList GraphQL --> 🍿 AniList\n(Anime Lists)"]
            P --> St["🍿 Steven Lu S3 --> 🍿 Steven Lu\n(Movies List)"]
        end
    end

    %% Pipeline
    subgraph pipe["Processing Pipeline"]
        P --> E["🔍 Extract Data\n(Title, Year, ID)"]
        E --> De["🔄 Deduplicate\n(IMDb ID)"]
        De --> Se["🔎 Search Overseerr\n(Fuzzy Match)"]
        Se --> Ch["✅ Check Status\n(Available?)"]
        Ch --> R["🍿 Create Requests\n(Movies, Seasons)"]
    end

    %% Output
    subgraph out["Output & Storage"]
        R --> O["🎯 Overseerr\n(Media Requests)"]
        R --> DB
    end

    %% Feedback
    DB -.->|"Feedback Loop"| C

    %% Darker Colors
    style U fill:#a78bfa,stroke:#6b21a8,stroke-width:2px
    style D fill:#8b5cf6,stroke:#7c3aed,stroke-width:2px
    style B fill:#7c3aed,stroke:#8b5cf6,stroke-width:2px
    style C fill:#9333ea,stroke:#a855f7,stroke-width:3px
    style DB fill:#581c87,stroke:#6b21a8,stroke-width:3px
    style P fill:#a855f7,stroke:#9333ea,stroke-width:2px
    style S fill:#8b5cf6,stroke:#7c3aed,stroke-width:2px
    style Tr fill:#7c3aed,stroke:#6b21a8,stroke-width:2px
    style Tm fill:#6b21a8,stroke:#581c87,stroke-width:2px
    style A fill:#9333ea,stroke:#7c2d12,stroke-width:2px
    style St fill:#9333ea,stroke:#7c2d12,stroke-width:2px
    style E fill:#9333ea,stroke:#6b21a8,stroke-width:2px
    style De fill:#7c3aed,stroke:#581c87,stroke-width:2px
    style Se fill:#7c3aed,stroke:#581c87,stroke-width:2px
    style Ch fill:#7c3aed,stroke:#581c87,stroke-width:2px
    style R fill:#7c3aed,stroke:#581c87,stroke-width:2px
    style O fill:#581c87,stroke:#4c1d95,stroke-width:3px

    %% Subgraph Style
    classDef sub fill:none,stroke:#a855f7,stroke-width:1px,stroke-dasharray: 3 3
    class ui,core,prov,scrap,api,pipe,out sub
```

For a detailed technical breakdown, see our [Architecture Documentation](/docs/architecture.md).

</details>

---

## 🍿 Troubleshooting

If you encounter any issues while using ListSync, please check our [Troubleshooting Guide](/docs/troubleshooting.md) for solutions to common problems.

**Quick Fixes:**
- **Sync not working?** Check your Overseerr API key and URL
- **Lists not loading?** Verify list URLs are public and accessible
- **Docker issues?** Ensure port 4222 is available (the single origin serving the dashboard and API)
- **Need help?** Open an issue on [GitHub](https://github.com/Woahai321/list-sync/issues) for support

---

## 🍿 Documentation

For comprehensive documentation, visit our [Documentation Hub](/docs/README.md) or explore specific guides:

- **[User Guide](/docs/user-guide.md)** - Complete usage guide with examples
- **[Installation Guide](/docs/installation.md)** - Detailed installation instructions
- **[Configuration Guide](/docs/configuration.md)** - Environment setup and configuration
- **[API Documentation](/docs/api-reference.md)** - Complete REST API reference
- **[Architecture Overview](/docs/architecture.md)** - Technical architecture and design
- **[How It Works](/docs/how-it-works.md)** - Detailed system workflow and internals
- **[Advanced Usage](/docs/advanced-usage.md)** - Advanced usage patterns and tips
- **[Developer Reference](/docs/developer-reference.md)** - Provider API, Seerr client and extension points
- **[Roadmap](/docs/roadmap.md)** - Project roadmap and planned features

---

## 🍿 Support ListSync's Development

If you find ListSync useful and would like to support its development, consider becoming a sponsor:

➡️ [Sponsor us on GitHub](https://github.com/sponsors/Woahai321)

Thank you for your support!

---

## 🍿 Contributing

We welcome contributions! For guidelines on how to contribute, please see our [Contributing Guide](/docs/contributing.md).

---

## 🍿 Notes

- **Security Best Practices:** Please read scripts you find online before running them.
- **API Credentials:** Always keep your API credentials secure.
- **Rate Limiting:** Be mindful of provider's rate limiting policies during imports.
- **Permissions:** Only import and manage media you have the rights to handle.

---

## 🍿 License

This project is licensed under the [MIT License](https://opensource.org/license/mit). Review the LICENSE file for more details.

## 🍿 Legal Information

For important legal information about using ListSync, please refer to our [Legal Disclaimer](/docs/legal-disclaimer.md).

## Star History

<a href="https://www.star-history.com/#Woahai321/list-sync&Date">
 <picture>
   <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/svg?repos=Woahai321/list-sync&type=Date&theme=dark" />
   <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/svg?repos=Woahai321/list-sync&type=Date" />
   <img alt="Star History Chart" src="https://api.star-history.com/svg?repos=Woahai321/list-sync&type=Date" />
 </picture>
</a>
