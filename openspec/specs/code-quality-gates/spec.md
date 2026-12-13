# code-quality-gates Specification

## Purpose

Keep formatting, vetting and tests enforced in CI so quality regressions cannot be merged.

## Requirements
### Requirement: Formatting is enforced everywhere

All Go code SHALL be gofmt-formatted, and the same check SHALL run locally and in CI.

#### Scenario: Format check runs

- **WHEN** CI runs
- **THEN** `test -z "$(gofmt -l ./cmd ./internal)"` runs in `backend/` and fails the build if any file is unformatted

### Requirement: Vet is clean

`go vet ./...` SHALL pass with no findings.

#### Scenario: New vet finding fails CI

- **WHEN** a commit introduces a vet finding
- **THEN** the CI Go job exits non-zero and the build is red

### Requirement: Tests gate the build

The Go test suite SHALL pass before release, and the required check SHALL be a stable job name.

#### Scenario: Tests run

- **WHEN** CI runs
- **THEN** `go test ./... -count=1` runs in `backend/` and a failure fails the required `Tests` check

### Requirement: The rule set stays honest

Formatting, vet and test gates SHALL NOT be disabled or made non-blocking to make a change pass; any reduction SHALL be a reviewed, documented decision.

#### Scenario: Gate removal is intentional

- **WHEN** a gate is removed or softened
- **THEN** the change documents why, so the gate shrinks knowingly rather than accidentally
