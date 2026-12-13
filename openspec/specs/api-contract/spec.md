# api-contract Specification

## Purpose

Keep the frontend's view of the API consistent with the Go handlers that serve it.

## Requirements
### Requirement: Frontend contract is kept in sync with the handlers

Changes to a route's path, method, request body or response shape SHALL update the frontend types (`listsync-nuxt/types/api.ts`) and `docs/api-reference.md` in the same change.

There is no schema generator at present: the Go handlers are the source of truth and the committed TypeScript types are maintained alongside them.

#### Scenario: Contract change is reviewed together

- **WHEN** a handler's response shape changes
- **THEN** the same pull request updates the frontend type and the API reference

#### Scenario: Stale types are caught in review

- **WHEN** a response field used by the frontend is renamed or removed
- **THEN** the TypeScript change and the handler change appear together, so the compiler surfaces the mismatch

### Requirement: Frontend uses the typed API layer

The frontend's API calls SHALL go through its typed service layer so response shapes are checked at build time.

#### Scenario: Typed call sites

- **WHEN** reading `useApiService()` and the stores
- **THEN** calls reference the declared types and a response-shape mismatch is a type error

### Requirement: Streaming TODOs resolved

The frontend SHALL either consume the existing SSE/streaming endpoints or explicitly document why it does not, and the stale TODO comments SHALL be removed.

#### Scenario: SSE TODO removed or justified

- **WHEN** searching the frontend for `TODO: Enable when backend implements SSE endpoint`
- **THEN** the TODOs are gone, replaced by working streaming integration or an explicit, dated note explaining the blocker

### Requirement: JSON responses have a documented shape

Routes that return JSON to the frontend SHALL document their response shape in `docs/api-reference.md`, with a handler test that asserts it.

#### Scenario: Documented response

- **WHEN** a route returns JSON
- **THEN** its response shape is described in the API reference and covered by a test

#### Scenario: Runtime output is unchanged by documentation

- **WHEN** the API reference is updated
- **THEN** no runtime behaviour changes
