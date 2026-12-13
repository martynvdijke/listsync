# sync-reporting Specification

## Purpose

Report sync outcomes from structured database rows, never by re-parsing historical logs.

## Requirements
### Requirement: Single source of truth for sync reporting

All sync reporting and analytics SHALL be derived from structured database tables written during the sync run; reporting SHALL NOT derive per-item outcomes by parsing the sync log file.

#### Scenario: Failures endpoint reads the database

- **WHEN** `/api/failures` is requested
- **THEN** the response is produced from structured sync result rows

#### Scenario: Successful and processed endpoints agree

- **WHEN** `/api/successful` and `/api/processed` are requested for the same sync session
- **THEN** both read the same structured source and their status counts are mutually consistent

#### Scenario: Log file is not a reporting dependency

- **WHEN** the sync log file is truncated, rotated, or absent
- **THEN** `/api/failures`, `/api/successful`, `/api/processed`, `/api/requested`, `/api/sync-history` and `/api/stats/*` still return correct results from the database

### Requirement: Every reported outcome is persisted at sync time

The sync pipeline SHALL persist every fact required by the reporting surface before a sync session is marked complete; a reported status SHALL NOT exist only in the log text.

#### Scenario: Persist-then-report

- **WHEN** a media item finishes with a status of requested, already available, already requested, skipped, not found, or error
- **THEN** that status and its session/list association are written to the database in the same run

#### Scenario: No log-only fields remain in the reporting surface

- **WHEN** auditing each field returned by the reporting endpoints against the database schema
- **THEN** every field maps to a stored column or is explicitly removed from the API contract

### Requirement: One log-line reader retained for the live tail only

The codebase SHALL contain at most one function that parses log text lines, and it SHALL be used only for the live log tail / streaming endpoints, not for historical reporting.

#### Scenario: No historical log parsing

- **WHEN** searching the backend for log-parsing entry points
- **THEN** no parser reconstructs per-item sync outcomes; only the live-tail reader remains

#### Scenario: Live tail still streams

- **WHEN** a client subscribes to the log stream
- **THEN** new log lines are still delivered in real time using the single retained reader

### Requirement: Analytics are computed from structured events

Analytics aggregations SHALL be computed over structured sync records rather than re-parsed log entries.

#### Scenario: Analytics endpoints use structured data

- **WHEN** `/api/stats/sync`, `/api/stats/data-quality`, `/api/stats/status-breakdown` or `/api/sync-history/stats` are requested
- **THEN** the aggregation queries structured records and returns consistent metrics

#### Scenario: Historic data is not lost in migration

- **WHEN** the service starts over an existing installation
- **THEN** it reads the existing structured rows and does not require a log-file backfill
