# api-server-structure Specification

## Purpose

Keep the Go HTTP layer organised by domain so handlers stay thin and testable.

## Requirements
### Requirement: Domain-based handler organization

The API SHALL be organized into Go files grouped by domain under `backend/internal/api`, and no single file SHALL contain the majority of the application's route handlers.

#### Scenario: Routes are grouped by domain

- **WHEN** inspecting `backend/internal/api`
- **THEN** handlers are separated into files such as system, lists/items, sync, collections, images, settings, logs, analytics, and sync-history

#### Scenario: No monolith module remains

- **WHEN** counting route registrations per file
- **THEN** no single file contains every route; handlers are distributed across domain files

### Requirement: Single server constructor

The HTTP server SHALL be constructed by one function that registers routes and middleware and accepts its dependencies (store, providers, config), so it can be built in tests without binding a port.

#### Scenario: Server can be built in a test

- **WHEN** a test calls the server constructor with a fake or temporary store
- **THEN** a configured `http.Handler` is returned and routes are registered, without starting the sync engine or binding a port

### Requirement: Thin HTTP handlers

HTTP handlers SHALL decode and validate input, call a store or engine function, and shape the response; they SHALL NOT contain large inline algorithms.

#### Scenario: Handler delegates logic

- **WHEN** reading any route handler
- **THEN** its non-trivial logic lives in a store, provider, or engine package, and the handler body is primarily request/response plumbing

### Requirement: Stable entrypoint

The service entrypoint SHALL remain `backend/cmd/listsync`, building one binary that serves the API and the embedded frontend.

#### Scenario: Existing start command still works

- **WHEN** the service starts via `docker compose up -d` or `go run ./cmd/listsync`
- **THEN** the API and frontend are served on port 4222

### Requirement: No observable API behavior change without intent

A refactor SHALL NOT change HTTP behavior unintentionally; the route inventory (paths, methods, response shapes) SHALL be updated in `docs/api-reference.md` whenever it changes.

#### Scenario: Route inventory is reviewed

- **WHEN** a route is added, removed or renamed
- **THEN** `docs/api-reference.md` and the handler tests are updated in the same change
