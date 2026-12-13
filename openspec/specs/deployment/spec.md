# deployment Specification

## Purpose

Ship one Go service in one image, with one documented path per deployment mode.

## Requirements
### Requirement: One canonical path per deployment mode

Each supported deployment mode SHALL have exactly one documented canonical command and configuration.

#### Scenario: Modes are enumerated

- **WHEN** reading the deployment documentation
- **THEN** each mode (published image, local build) has one documented build/run path

#### Scenario: Redundant variants removed

- **WHEN** inspecting compose files and start scripts
- **THEN** no two files express the same mode in competing ways

### Requirement: Single process and binary

The image SHALL run exactly one program, the Go binary, which serves the API, the embedded frontend and the sync engine.

#### Scenario: Supervisor has one program

- **WHEN** inspecting the image's supervisor configuration
- **THEN** it declares only the `listsync` program, with no Python, Node, Xvfb or browser process

#### Scenario: Single dependency manifest

- **WHEN** inspecting the backend's dependency declaration
- **THEN** `backend/go.mod` is the only source of Go dependencies

### Requirement: No dead entry points or scaffolds

The repository SHALL NOT contain dead entry-point files or unused framework scaffolds.

#### Scenario: Python runtime removed

- **WHEN** inspecting the repository root
- **THEN** there is no `list_sync/` package, `api_server.py`, `start_api.py`, `pyproject.toml`, `poetry.lock` or Python test tree

#### Scenario: No duplicate start/stop wrappers

- **WHEN** inspecting start/stop scripts
- **THEN** there is one documented portable path, and wrappers that merely duplicate it are removed unless they add real behavior

### Requirement: Environment examples are aligned

There SHALL be one reference environment file, and it SHALL reflect the variables the application actually reads.

#### Scenario: Env files match the code

- **WHEN** comparing `.env.example` against the configuration loader and settings keys
- **THEN** documented variables match what the app reads, with no stale entries

### Requirement: Runtime data is not shipped as scratch

One-off development scripts and analysis artifacts SHALL NOT remain in the application's tracked entry surface.

#### Scenario: Scratch is pruned or relocated

- **WHEN** inspecting development-only directories
- **THEN** one-off scripts are removed or clearly isolated from the deployable surface
