# data-layer Specification

## Purpose

Keep all SQLite access inside `backend/internal/store` so the rest of the service uses named operations.

## Requirements
### Requirement: All application database access is mediated by the store

Packages outside `backend/internal/store` SHALL NOT open connections to the application database or execute SQL against it; they SHALL call store methods.

#### Scenario: No raw connections outside the store

- **WHEN** searching non-store packages for `sql.Open` or `database/sql` usage against the application database
- **THEN** no matches exist outside `backend/internal/store`

#### Scenario: No inline SQL in handlers

- **WHEN** reading route handlers
- **THEN** persistence is performed by calling store methods, not by building SQL inline

### Requirement: A single canonical list-id normalizer

The store SHALL have exactly one list-ID normalizer, and all callers SHALL use it.

#### Scenario: Duplicate normalizer removed

- **WHEN** searching the codebase for the list-ID normalization helper
- **THEN** exactly one definition exists (in the store) and the API and import paths call it

#### Scenario: Identifiers normalize consistently

- **WHEN** a list is looked up using either a bare id or a pasted URL
- **THEN** both forms resolve to the same stored row regardless of which package performs the lookup

### Requirement: Consistent connection and transaction handling

The store SHALL provide shared helpers so commit, rollback, and close behavior is applied uniformly.

#### Scenario: Failures roll back

- **WHEN** a store mutation fails partway through
- **THEN** the transaction is rolled back and rows are not partially written

### Requirement: Schema changes are idempotent

Schema DDL SHALL be applied when the store opens, using `CREATE TABLE IF NOT EXISTS` / guarded `ALTER` so an existing database upgrades in place.

#### Scenario: Existing database opens

- **WHEN** the service starts against a database created by an older release
- **THEN** the missing tables, columns and indexes are created without losing data
