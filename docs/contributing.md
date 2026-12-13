# Contributing Guide - ListSync Development

This comprehensive guide covers how to contribute to ListSync, including development setup, coding standards, testing procedures, and the contribution workflow.

## 📋 Table of Contents

1. [Getting Started](#getting-started)
2. [Development Setup](#development-setup)
3. [Project Structure](#project-structure)
4. [Coding Standards](#coding-standards)
5. [Testing Guidelines](#testing-guidelines)
6. [Documentation Standards](#documentation-standards)
7. [Pull Request Process](#pull-request-process)
8. [Release Process](#release-process)
9. [Community Guidelines](#community-guidelines)

## 🚀 Getting Started

### Prerequisites

Before contributing to ListSync, ensure you have:

- **Git** for version control
- **Go 1.27+** for backend development
- **Node.js 22+** for frontend development
- **Docker & Docker Compose** for containerized development
- **Code Editor** (VS Code recommended)

### Development Workflow

```mermaid
flowchart TD
    Start[Want to Contribute?] --> Fork[Fork Repository]
    Fork --> Clone[Clone Your Fork]
    Clone --> Setup[Setup Development Environment]
    Setup --> Branch[Create Feature Branch]
    Branch --> Develop[Develop Feature]
    Develop --> Test[Run Tests]
    Test --> Pass{Tests Pass?}
    Pass -->|No| Fix[Fix Issues]
    Pass -->|Yes| Commit[Commit Changes]
    Fix --> Test
    Commit --> Push[Push to Fork]
    Push --> PR[Create Pull Request]
    PR --> Review[Code Review]
    Review --> Approved{Approved?}
    Approved -->|No| Address[Address Feedback]
    Approved -->|Yes| Merge[Merge to Main]
    Address --> Review

    style Start fill:#4CAF50
    style Merge fill:#4CAF50
    style Fix fill:#FF9800
    style Address fill:#FF9800
```

## 🛠️ Development Setup

### Quick Start

```bash
# 1. Fork and clone the repository
git clone https://github.com/YOUR_USERNAME/list-sync.git
cd list-sync

# 2. Start development services
docker compose -f docker-compose.local.yml up -d --build

# 3. Verify setup
curl http://localhost:4222/api/system/health
```

### Manual Setup

#### Backend Setup
```bash
cd backend

# 1. Install dependencies
go mod download

# 2. Setup pre-commit hooks (from the repo root)
cd .. && pre-commit install && cd backend

# 3. Start the service (schema is created on open)
go run ./cmd/listsync
```

#### Frontend Setup
```bash
# 1. Navigate to frontend directory
cd listsync-nuxt

# 2. Install dependencies
npm install

# 3. Start development server
npm run dev

# 4. Build the static export for embedding
npm run generate
```

### Docker Development

#### Local Development with Docker
```bash
# 1. Build development image
docker compose -f docker-compose.local.yml build

# 2. Start development environment
docker compose -f docker-compose.local.yml up -d

# 3. View logs
docker compose -f docker-compose.local.yml logs -f

# 4. Execute commands in the container
docker compose -f docker-compose.local.yml exec listsync-full sh
```

#### Development Configuration
```bash
# .env.development
OVERSEERR_URL=http://localhost:5055
OVERSEERR_API_KEY=your_dev_api_key
IMDB_LISTS=top
SYNC_INTERVAL=0.5
AUTOMATED_MODE=false
LISTS_SYNC_ENGINE_ENABLED=false
```

## 📁 Project Structure

### Repository Layout

```
list-sync/
├── backend/                  # The Go service (API + sync engine + embedded UI)
│   ├── cmd/listsync/         # Entrypoint: config, store, server, engine
│   ├── internal/api/         # HTTP routes and middleware
│   ├── internal/auth/        # OIDC and session handling
│   ├── internal/config/      # Process configuration
│   ├── internal/listsimport/ # One-time *_LISTS import
│   ├── internal/provider/    # List providers (imdb, trakt, anilist, tmdb, ...)
│   ├── internal/secret/      # Fernet-compatible secret encryption
│   ├── internal/seerr/       # Seerr client
│   ├── internal/settings/    # Database-backed settings
│   ├── internal/store/       # SQLite schema, migrations, queries
│   ├── internal/sync/        # Scheduler and sync sessions
│   ├── internal/webui/       # Embedded static Nuxt export
│   └── go.mod
├── listsync-nuxt/            # Frontend application
│   ├── components/           # Vue components
│   ├── pages/                # Application pages
│   ├── composables/          # Vue composables
│   ├── stores/               # Pinia stores
│   ├── services/             # API services
│   ├── types/                # TypeScript types
│   └── utils/                # Utility functions
├── data/                     # Runtime data (DB, image cache, collections catalogue)
├── docs/                     # Documentation
├── Dockerfile                # Single-process image
├── docker-compose.yml        # Production Docker setup
├── docker-compose.local.yml  # Development Docker setup
├── .env.example              # Environment template
└── .pre-commit-config.yaml   # Pre-commit hooks
```

### Code Organization

#### Backend Structure
```go
// internal/sync/engine.go - sync orchestration
type Engine struct {
    providers *provider.Registry
    seerr     *seerr.Client
    store     *store.Store
}

func (e *Engine) Run(ctx context.Context, list store.List) error {
    items, err := e.providers.Fetch(ctx, list.Type, list.ID)
    if err != nil {
        return err
    }
    return e.processItems(ctx, items, list)
}

// internal/provider/imdb.go - IMDb provider
type IMDb struct{ client *http.Client }

func (p IMDb) Fetch(ctx context.Context, listID string) ([]sync.Item, error) { ... }

// internal/seerr/client.go - Seerr client
func (c *Client) Search(ctx context.Context, title, mediaType string, year int) (Result, error) { ... }
```

#### Frontend Structure
```typescript
// listsync-nuxt/composables/useApi.ts - API composable
export const useApi = () => {
  const apiClient = new ApiClient()

  const getSystemHealth = async () => {
    return await apiClient.get('/api/system/health')
  }

  return {
    getSystemHealth,
    // ... other API methods
  }
}

// listsync-nuxt/stores/lists.ts - Lists store
export const useListsStore = defineStore('lists', () => {
  const lists = ref<List[]>([])

  const fetchLists = async () => {
    const response = await api.get('/api/lists')
    lists.value = response.data.lists
  }

  return {
    lists,
    fetchLists,
    // ... other list methods
  }
})
```

## 📝 Coding Standards

### Go Standards

#### Code Style
- **gofmt**: Run `gofmt -w` (the CI checks `gofmt -l`)
- **go vet**: `go vet ./...` must be clean
- **Line Length**: No hard limit; keep lines readable
- **Errors**: Return errors; wrap with context where it helps
- **Imports**: Standard library first, then module-internal packages

#### Example Go Code
```go
package sync

import (
    "context"
    "fmt"
)

// Item is one media entry from a provider.
type Item struct {
    Title     string
    Year      int
    MediaType string // "movie" or "tv"
    IMDbID    string
}

// Provider fetches one list.
type Provider interface {
    Fetch(ctx context.Context, listID string) ([]Item, error)
}

// Process validates items before they are requested.
func Process(items []Item) error {
    for _, item := range items {
        if item.Title == "" {
            return fmt.Errorf("item has no title: %#v", item)
        }
        if item.MediaType != "movie" && item.MediaType != "tv" {
            return fmt.Errorf("bad media type %q", item.MediaType)
        }
    }
    return nil
}
```

#### Go Best Practices
- **Error Handling**: Return and wrap errors; do not panic on input
- **Logging**: Use `log/slog` with key/value attributes
- **Documentation**: Comment exported identifiers
- **Testing**: Table-driven tests; `httptest` for HTTP clients
- **Concurrency**: Respect `context.Context` cancellation

### TypeScript/Vue Standards

#### Code Style
- **ESLint**: Use ESLint with Vue 3 rules
- **Prettier**: Use Prettier for code formatting
- **TypeScript**: Use strict TypeScript configuration
- **Vue 3**: Use Composition API with `<script setup>`

#### Example TypeScript/Vue Code
```typescript
// types/index.ts
export interface List {
  id: number
  list_type: string
  list_id: string
  list_url: string
  description: string
  item_count: number
  last_synced: string | null
  status: 'active' | 'inactive' | 'pending'
  auto_sync: boolean
  priority: 'low' | 'normal' | 'high'
  created_at: string
  updated_at: string
}

export interface SyncResult {
  sync_id: string
  started_at: string
  completed_at: string | null
  duration_seconds: number | null
  status: 'running' | 'completed' | 'failed'
  items_processed: number
  items_requested: number
  items_available: number
  items_failed: number
  items_skipped: number
  lists_synced: number
  error_message: string | null
}
```

```vue
<!-- components/lists/ListCard.vue -->
<template>
  <div class="list-card" :class="cardClasses">
    <div class="list-header">
      <h3 class="list-title">{{ list.description }}</h3>
      <div class="list-meta">
        <span class="list-type">{{ list.list_type }}</span>
        <span class="item-count">{{ list.item_count }} items</span>
      </div>
    </div>

    <div class="list-actions">
      <button
        @click="handleSync"
        :disabled="isSyncing"
        class="btn btn-primary"
      >
        {{ isSyncing ? 'Syncing...' : 'Sync Now' }}
      </button>

      <button
        @click="handleEdit"
        class="btn btn-secondary"
      >
        Edit
      </button>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import type { List } from '~/types'

interface Props {
  list: List
}

interface Emits {
  (e: 'sync', listId: number): void
  (e: 'edit', listId: number): void
}

const props = defineProps<Props>()
const emit = defineEmits<Emits>()

const isSyncing = ref(false)

const cardClasses = computed(() => ({
  'list-card--active': props.list.status === 'active',
  'list-card--inactive': props.list.status === 'inactive',
  'list-card--pending': props.list.status === 'pending'
}))

const handleSync = async () => {
  isSyncing.value = true
  try {
    emit('sync', props.list.id)
  } finally {
    isSyncing.value = false
  }
}

const handleEdit = () => {
  emit('edit', props.list.id)
}
</script>

<style scoped>
.list-card {
  @apply bg-white rounded-lg shadow-md p-6 border border-gray-200;
}

.list-card--active {
  @apply border-green-500;
}

.list-card--inactive {
  @apply border-gray-300 opacity-75;
}

.list-card--pending {
  @apply border-yellow-500;
}

.list-header {
  @apply mb-4;
}

.list-title {
  @apply text-lg font-semibold text-gray-900 mb-2;
}

.list-meta {
  @apply flex gap-4 text-sm text-gray-600;
}

.list-actions {
  @apply flex gap-2;
}
</style>
```

### API Standards

#### REST API Design
- **HTTP Methods**: Use appropriate HTTP methods (GET, POST, PUT, DELETE)
- **Status Codes**: Return appropriate HTTP status codes
- **Response Format**: Consistent JSON response format
- **Error Handling**: Structured error responses
- **Documentation**: OpenAPI/Swagger documentation

#### Example API Endpoint
```go
// internal/api/lists.go
func (s *Server) handleAddList(w http.ResponseWriter, r *http.Request) {
    var req struct {
        ListType    string `json:"list_type"`
        ListID      string `json:"list_id"`
        Description string `json:"description"`
    }
    if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
        writeError(w, http.StatusBadRequest, "invalid JSON body")
        return
    }
    if _, ok := s.providers.Lookup(req.ListType); !ok {
        writeError(w, http.StatusBadRequest, "unknown list type")
        return
    }
    list, err := s.store.AddList(r.Context(), req.ListType, req.ListID, req.Description)
    if err != nil {
        writeError(w, http.StatusInternalServerError, "failed to add list")
        return
    }
    writeJSON(w, http.StatusCreated, list)
}
```

## 🧪 Testing Guidelines

### Testing Strategy

```mermaid
graph TB
    subgraph "Testing Pyramid"
        Unit[Unit Tests<br/>Fast, Isolated]
        Integration[Integration Tests<br/>Component Interaction]
        E2E[End-to-End Tests<br/>Full System]
    end

    subgraph "Test Types"
        Backend[Backend Tests<br/>Go/testing]
        Frontend[Frontend Tests<br/>Nuxt typecheck]
        API[API Tests<br/>httptest]
        E2E[Integration Tests<br/>real SQLite]
    end

    Unit --> Backend
    Unit --> Frontend
    Integration --> API
    E2E --> E2E

    style Unit fill:#4CAF50
    style Integration fill:#FF9800
    style E2E fill:#2196F3
```

### Backend Testing

#### Unit Tests
```go
// internal/provider/imdb_test.go
package provider

import (
    "context"
    "net/http"
    "net/http/httptest"
    "testing"
)

func TestIMDbChart(t *testing.T) {
    srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
        w.Header().Set("Content-Type", "application/json")
        w.Write([]byte(`{"items":[{"title":"The Shawshank Redemption","year":1994,"type":"movie"}]}`))
    }))
    defer srv.Close()

    p := IMDb{client: srv.Client(), baseURL: srv.URL}
    items, err := p.Fetch(context.Background(), "top")
    if err != nil {
        t.Fatal(err)
    }
    if len(items) != 1 {
        t.Fatalf("got %d items, want 1", len(items))
    }
    if items[0].Title != "The Shawshank Redemption" || items[0].Year != 1994 {
        t.Fatalf("unexpected item: %#v", items[0])
    }
}

func TestIMDbBadListID(t *testing.T) {
    p := IMDb{client: http.DefaultClient}
    if _, err := p.Fetch(context.Background(), ""); err == nil {
        t.Fatal("expected an error for an empty list id")
    }
}
```

#### Integration Tests
```go
// internal/api/integration_test.go
func TestReadOnlyAPIWithSQLite(t *testing.T) {
    st, err := store.Open(filepath.Join(t.TempDir(), "list_sync.db"))
    if err != nil {
        t.Fatal(err)
    }
    defer st.Close()

    srv := httptest.NewServer(api.NewServer(st, api.Options{}))
    defer srv.Close()

    resp, err := http.Get(srv.URL + "/api/lists")
    if err != nil {
        t.Fatal(err)
    }
    defer resp.Body.Close()
    if resp.StatusCode != http.StatusOK {
        t.Fatalf("status = %d, want 200", resp.StatusCode)
    }
}
```

### Frontend Testing

#### Component Tests
```typescript
// tests/components/ListCard.test.ts
import { describe, it, expect, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import ListCard from '~/components/lists/ListCard.vue'
import type { List } from '~/types'

const mockList: List = {
  id: 1,
  list_type: 'imdb',
  list_id: 'top',
  list_url: 'https://www.imdb.com/chart/top',
  description: 'IMDb Top 250 Movies',
  item_count: 250,
  last_synced: '2024-01-15T10:30:00Z',
  status: 'active',
  auto_sync: true,
  priority: 'normal',
  created_at: '2024-01-15T09:00:00Z',
  updated_at: '2024-01-15T10:30:00Z'
}

describe('ListCard', () => {
  it('renders list information correctly', () => {
    const wrapper = mount(ListCard, {
      props: { list: mockList }
    })

    expect(wrapper.find('.list-title').text()).toBe('IMDb Top 250 Movies')
    expect(wrapper.find('.list-type').text()).toBe('imdb')
    expect(wrapper.find('.item-count').text()).toBe('250 items')
  })

  it('emits sync event when sync button is clicked', async () => {
    const wrapper = mount(ListCard, {
      props: { list: mockList }
    })

    const syncButton = wrapper.find('[data-testid="sync-button"]')
    await syncButton.trigger('click')

    expect(wrapper.emitted('sync')).toBeTruthy()
    expect(wrapper.emitted('sync')?.[0]).toEqual([1])
  })

  it('emits edit event when edit button is clicked', async () => {
    const wrapper = mount(ListCard, {
      props: { list: mockList }
    })

    const editButton = wrapper.find('[data-testid="edit-button"]')
    await editButton.trigger('click')

    expect(wrapper.emitted('edit')).toBeTruthy()
    expect(wrapper.emitted('edit')?.[0]).toEqual([1])
  })

  it('applies correct CSS classes based on status', () => {
    const wrapper = mount(ListCard, {
      props: { list: { ...mockList, status: 'inactive' } }
    })

    expect(wrapper.find('.list-card').classes()).toContain('list-card--inactive')
  })
})
```

#### Store Tests
```typescript
// tests/stores/lists.test.ts
import { describe, it, expect, beforeEach, vi } from 'vitest'
import { setActivePinia, createPinia } from 'pinia'
import { useListsStore } from '~/stores/lists'
import type { List } from '~/types'

// Mock API client
vi.mock('~/composables/useApi', () => ({
  useApi: () => ({
    get: vi.fn(),
    post: vi.fn(),
    put: vi.fn(),
    delete: vi.fn()
  })
}))

describe('Lists Store', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
  })

  it('initializes with empty lists', () => {
    const store = useListsStore()
    expect(store.lists).toEqual([])
  })

  it('fetches lists from API', async () => {
    const mockLists: List[] = [
      {
        id: 1,
        list_type: 'imdb',
        list_id: 'top',
        list_url: 'https://www.imdb.com/chart/top',
        description: 'IMDb Top 250',
        item_count: 250,
        last_synced: null,
        status: 'active',
        auto_sync: true,
        priority: 'normal',
        created_at: '2024-01-15T09:00:00Z',
        updated_at: '2024-01-15T09:00:00Z'
      }
    ]

    const store = useListsStore()
    const { useApi } = await import('~/composables/useApi')
    const api = useApi()

    vi.mocked(api.get).mockResolvedValue({
      data: { lists: mockLists }
    })

    await store.fetchLists()

    expect(store.lists).toEqual(mockLists)
    expect(api.get).toHaveBeenCalledWith('/api/lists')
  })
})
```

### API Testing

#### API Endpoint Tests
```go
// internal/api/lists_test.go
func TestGetListsEmpty(t *testing.T) {
    st := newFakeStore()          // the API tests use a fake store
    srv := httptest.NewServer(api.NewServer(st, api.Options{}))
    defer srv.Close()

    resp, err := http.Get(srv.URL + "/api/lists")
    if err != nil {
        t.Fatal(err)
    }
    defer resp.Body.Close()

    if resp.StatusCode != http.StatusOK {
        t.Fatalf("status = %d, want 200", resp.StatusCode)
    }
    var body struct {
        Lists []struct{ ID int `json:"id"` } `json:"lists"`
    }
    if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
        t.Fatal(err)
    }
    if len(body.Lists) != 0 {
        t.Fatalf("got %d lists, want 0", len(body.Lists))
    }
}

func TestAddListRejectsUnknownType(t *testing.T) {
    st := newFakeStore()
    srv := httptest.NewServer(api.NewServer(st, api.Options{}))
    defer srv.Close()

    resp, err := http.Post(srv.URL+"/api/lists", "application/json",
        strings.NewReader(`{"list_type":"nope","list_id":"x"}`))
    if err != nil {
        t.Fatal(err)
    }
    defer resp.Body.Close()
    if resp.StatusCode != http.StatusBadRequest {
        t.Fatalf("status = %d, want 400", resp.StatusCode)
    }
}
```

### Running Tests

#### Backend Tests
```bash
# Run the full Go test suite
cd backend && go test ./... -count=1

# Run one package verbosely
cd backend && go test ./internal/provider -v

# Run tests matching a name
cd backend && go test ./internal/provider -run IMDb -v

# Formatting and vet gates
gofmt -l . && go vet ./...
```

#### Frontend Tests
There is no frontend unit-test runner configured in this repository. Use the
type checker and production build as the frontend verification step:
```bash
cd listsync-nuxt
npm run typecheck
npm run generate
```

#### E2E / Integration Tests
There is no browser E2E suite (Playwright/Cypress) in this repository. The Go
backend has an HTTP integration test that runs the real store against a
temporary SQLite database:
```bash
cd backend
go test ./internal/api -run TestReadOnlyAPIWithSQLite -v
```

## 📚 Documentation Standards

### Code Documentation

#### Go Doc Comments
```go
// Fetch retrieves media items from an IMDb list.
//
// listID can be a chart name (top, boxoffice, moviemeter, tvmeter), a user
// list ID (ls123456789), a watchlist ID (ur987654321) or a full IMDb URL.
//
// The IMDb provider uses public HTTP/JSON endpoints only; it does not drive a
// browser. Items whose title or media type cannot be determined are skipped.
//
// It returns an error when the request fails or the list ID is not recognised.
func (p IMDb) Fetch(ctx context.Context, listID string) ([]sync.Item, error) { ... }
```

#### TypeScript Documentation
```typescript
/**
 * Fetches media items from an IMDb list.
 *
 * This function retrieves media items from various types of IMDb lists,
 * including charts, user lists, and watchlists. It makes HTTP requests
 * to the ListSync API backend which handles the actual list fetching.
 *
 * @param listId - The IMDb list identifier. Can be:
 *   - Chart name (e.g., 'top', 'boxoffice', 'moviemeter', 'tvmeter')
 *   - User list ID (e.g., 'ls123456789')
 *   - User watchlist ID (e.g., 'ur987654321')
 *   - Full URL (e.g., 'https://www.imdb.com/list/ls123456789')
 *
 * @returns Promise resolving to list of media items
 *
 * @throws {ApiError} When API request fails
 * @throws {ValidationError} When list ID format is invalid
 *
 * @example
 * ```typescript
 * const items = await fetchIMDbList('top')
 * console.log(`Found ${items.length} items`)
 * items.slice(0, 3).forEach(item => {
 *   console.log(`${item.title} (${item.year})`)
 * })
 * ```
 *
 * @since 1.0.0
 */
export async function fetchIMDbList(listId: string): Promise<MediaItem[]> {
  // Implementation
}
```

### README Documentation

#### Project README Structure
```markdown
# ListSync

[Brief description of what ListSync does]

## Features

- [Feature 1]
- [Feature 2]
- [Feature 3]

## Quick Start

[Quick start instructions]

## Installation

[Detailed installation instructions]

## Usage

[Usage examples]

## Configuration

[Configuration options]

## API Reference

[Link to API documentation]

## Contributing

[Link to contributing guide]

## License

[License information]
```

### API Documentation

#### Endpoint Documentation

The Go API is documented by its handlers and route table (`internal/api/server.go`)
and in [API Reference](api-reference.md). When adding an endpoint:

1. Register the route with its method in `server.go`.
2. Document the request/response shape in `docs/api-reference.md`.
3. Add an `httptest`-based test.

**Supported List Types:**
- `imdb`: IMDb charts and user lists (HTTP/JSON only)
- `trakt`: Trakt lists and special collections
- `anilist`: AniList anime lists
- `tmdb`: TMDB lists
- `stevenlu`: Steven Lu popular movies
- `collections`: curated collections

Letterboxd, MDBList and TVDB are no longer supported because they require
browser automation; `simkl` list fetching returns empty by design.

**List ID Formats:**
- IMDb: `top`, `ls123456789`, `ur987654321`
- Trakt: `123456`, `trending:movies`, `popular:shows`
- AniList: `username`, `username/animelist/Planning`
- TMDB: `https://www.themoviedb.org/list/12345`
- Steven Lu: `stevenlu`

## 🔄 Pull Request Process

### PR Workflow

```mermaid
flowchart TD
    Start[Create Feature Branch] --> Develop[Develop Feature]
    Develop --> Test[Run Tests]
    Test --> Pass{Tests Pass?}
    Pass -->|No| Fix[Fix Issues]
    Pass -->|Yes| Commit[Commit Changes]
    Fix --> Test
    Commit --> Push[Push to Fork]
    Push --> PR[Create Pull Request]
    PR --> Review[Code Review]
    Review --> Approved{Approved?}
    Approved -->|No| Address[Address Feedback]
    Approved -->|Yes| Merge[Merge to Main]
    Address --> Review

    style Start fill:#4CAF50
    style Merge fill:#4CAF50
    style Fix fill:#FF9800
    style Address fill:#FF9800
```

### PR Guidelines

#### Before Creating a PR
1. **Fork the repository** and create a feature branch
2. **Write tests** for your changes
3. **Run all tests** and ensure they pass
4. **Update documentation** if needed
5. **Follow coding standards** and style guidelines
6. **Commit with clear messages** following conventional commits

#### PR Template
```markdown
## Description
Brief description of the changes made.

## Type of Change
- [ ] Bug fix (non-breaking change which fixes an issue)
- [ ] New feature (non-breaking change which adds functionality)
- [ ] Breaking change (fix or feature that would cause existing functionality to not work as expected)
- [ ] Documentation update
- [ ] Performance improvement
- [ ] Code refactoring

## Testing
- [ ] Unit tests added/updated
- [ ] Integration tests added/updated
- [ ] E2E tests added/updated
- [ ] Manual testing completed

## Checklist
- [ ] Code follows project style guidelines
- [ ] Self-review completed
- [ ] Documentation updated
- [ ] Tests added/updated
- [ ] No breaking changes (or documented if intentional)

## Screenshots (if applicable)
[Add screenshots for UI changes]

## Additional Notes
[Any additional information about the changes]
```

#### PR Review Process
1. **Automated Checks**: CI/CD pipeline runs tests and checks
2. **Code Review**: At least one maintainer reviews the code
3. **Feedback**: Address any feedback or requested changes
4. **Approval**: Maintainer approves the PR
5. **Merge**: PR is merged to main branch

### Commit Message Guidelines

#### Conventional Commits
```bash
# Format: type(scope): description
# Types: feat, fix, docs, style, refactor, test, chore

# Examples:
feat(api): add list management endpoints
fix(providers): handle IMDb rate limiting
docs(readme): update installation instructions
style(backend): gofmt internal/api
refactor(sync): improve error handling
test(providers): add IMDb provider tests
chore(deps): update dependencies
```

#### Commit Message Examples
```bash
# Good commit messages
feat(api): add POST /api/lists endpoint for creating lists
fix(imdb): handle empty list responses gracefully
docs(api): add OpenAPI documentation for list endpoints
test(providers): add unit tests for IMDb provider
refactor(sync): extract common sync logic into base class

# Bad commit messages
fix stuff
update
WIP
asdf
```

## 🚀 Release Process

### Release Workflow

```mermaid
flowchart TD
    Start[Start Release] --> Version[Update Version]
    Version --> Changelog[Update Changelog]
    Changelog --> Tag[Create Git Tag]
    Tag --> Build[Build Release]
    Build --> Test[Test Release]
    Test --> Pass{Tests Pass?}
    Pass -->|No| Fix[Fix Issues]
    Pass -->|Yes| Publish[Publish Release]
    Fix --> Build
    Publish --> Deploy[Deploy to Production]
    Deploy --> Complete[Release Complete]

    style Start fill:#4CAF50
    style Complete fill:#4CAF50
    style Fix fill:#FF9800
```

### Version Management

#### Semantic Versioning
- **MAJOR**: Breaking changes
- **MINOR**: New features (backward compatible)
- **PATCH**: Bug fixes (backward compatible)

#### Version Bumping
Versions are cut by `semantic-release` from Conventional Commit messages when
`main` is pushed. The commit type decides the bump:

```
fix: ...                 -> patch
feat: ...                -> minor
feat!: ... / BREAKING CHANGE: ...  -> major
```

`semantic-release` writes `CHANGELOG.md`, tags `vX.Y.Z` and publishes the GitHub
release; the tag push builds and publishes the Docker image. Do not bump
versions by hand.

### Release Checklist

#### Pre-Release
- [ ] All tests passing
- [ ] Documentation updated
- [ ] Changelog updated
- [ ] Version bumped
- [ ] Release notes prepared

#### Release
- [ ] Git tag created
- [ ] Docker images built
- [ ] Release published on GitHub
- [ ] Docker images pushed to registry

#### Post-Release
- [ ] Announcement posted
- [ ] Documentation deployed
- [ ] Monitoring alerts configured
- [ ] User feedback collected

## 👥 Community Guidelines

### Code of Conduct

#### Our Pledge
We are committed to providing a welcoming and inclusive environment for all contributors, regardless of:
- Age, body size, disability, ethnicity, gender identity and expression
- Level of experience, nationality, personal appearance, race, religion
- Sexual identity and orientation, socioeconomic status, or any other characteristic

#### Expected Behavior
- **Be respectful** and inclusive in all interactions
- **Be constructive** when providing feedback
- **Be patient** with newcomers and those learning
- **Be collaborative** and help others succeed
- **Be professional** in all communications

#### Unacceptable Behavior
- Harassment, trolling, or personal attacks
- Discriminatory language or behavior
- Spam or off-topic discussions
- Sharing private information without permission
- Any other unprofessional conduct

### Getting Help

#### Community Support
- **GitHub Discussions**: General questions and community help
- **GitHub Issues**: Bug reports and feature requests
- **Documentation**: Comprehensive guides and references

#### Maintainer Contact
- **GitHub**: @Woahai321
- **Email**: maintainers@listsync.dev

### Recognition

#### Contributors
We recognize and appreciate all contributors:
- **Code Contributors**: Feature development and bug fixes
- **Documentation Contributors**: Guides, tutorials, and examples
- **Community Contributors**: Support, feedback, and advocacy
- **Testing Contributors**: Bug reports and testing assistance

#### Recognition Methods
- **Contributors List**: Listed in README and documentation
- **Release Notes**: Acknowledged in release announcements
- **Community Highlights**: Featured in community updates
- **Special Recognition**: For significant contributions

---

This comprehensive contributing guide provides everything needed to contribute to ListSync effectively. For additional help, join our community discussions or reach out to the maintainers.
