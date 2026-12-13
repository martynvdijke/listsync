# error-handling Specification

## Purpose

Make failures visible: no swallowed errors, structured logs, correct HTTP status codes, and loud startup failures.

## Requirements
### Requirement: Errors are returned, not ignored

Go code SHALL handle returned errors; it SHALL NOT discard an error silently. Where an error is intentionally ignored, the reason SHALL be obvious from the code.

#### Scenario: No unchecked error paths

- **WHEN** reviewing code that calls a function returning `error`
- **THEN** the error is checked, wrapped, or explicitly ignored with a comment explaining why

#### Scenario: Wrapped errors keep context

- **WHEN** an operation fails
- **THEN** the returned error names the operation and the relevant identifier (`fmt.Errorf("...: %w", err)`)

### Requirement: No silent failures

A failure SHALL be logged with context or returned to the caller; it SHALL NOT be dropped.

#### Scenario: Failures are diagnosable

- **WHEN** an unexpected error occurs
- **THEN** a log record carries the operation and identifiers, and the caller also receives the error where it matters

### Requirement: Application logging uses slog

Application code SHALL log through `log/slog`; `fmt.Print*` SHALL NOT be used for operational or diagnostic output.

#### Scenario: No print in application code

- **WHEN** searching backend packages for `fmt.Print`
- **THEN** no operational print calls remain (test output excepted)

#### Scenario: Log records carry context

- **WHEN** an error is logged
- **THEN** the record includes key/value attributes, not just the error string

### Requirement: Correct HTTP error semantics

API handlers SHALL return an appropriate error status when an operation fails, rather than returning success with degraded or empty data.

#### Scenario: Failed operation returns an error status

- **WHEN** a handler's underlying operation fails unexpectedly
- **THEN** the response is a 5xx (or a specific 4xx for client errors), not a 200 with empty content

#### Scenario: Unexpected errors surface

- **WHEN** an unhandled failure escapes a handler
- **THEN** it is logged and the client receives an error response

### Requirement: Startup fails loudly

If the application cannot initialize a required resource, startup SHALL fail rather than continue in a broken state.

#### Scenario: Initialization failure stops startup

- **WHEN** a required resource (database, configuration, OIDC issuer) cannot be initialized
- **THEN** startup logs an actionable error and exits non-zero
