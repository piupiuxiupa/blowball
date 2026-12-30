# Proposal

## Why

New deployments currently need to apply a long sequence of backend-specific SQL files, while the model catalog cannot express different reasoning-effort choices for different models. Scheduled-session search also lacks the date/read-state filters and total count needed by the UI, and the ordinary scheduled-session list cannot filter by read state.

## What Changes

- Provide one complete, one-shot schema initialization SQL file for MySQL and one for PostgreSQL. Keep the numbered incremental migration tracks for upgrading existing databases, and verify that each initialization file produces the same schema as its corresponding migration track.
- Configure supported reasoning-effort levels per model and expose those choices through the model list. An explicitly requested unsupported level is rejected. When a request omits the level, resolve it from the model-specific default, falling back to the existing deployment default only when supported by that model.
- Extend `GET /api/v1/scheduled-sessions/search` with date and `result_viewed` filters and an exact `count` of distinct matching sessions independent of the cursor position. Include the effective `result_viewed` state in search results.
- Extend `GET /api/v1/scheduled-sessions` with the same `result_viewed` filter while preserving its existing date filtering, pagination, and count behavior.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `database-backend`: Define one-shot empty-database initialization files for both backends while preserving incremental upgrades.
- `database-backed-model-catalog`: Store and publish per-model supported reasoning efforts and model defaults.
- `agent-reasoning-configuration`: Define model-aware effort resolution and wire behavior.
- `per-request-model-selection`: Validate requested and default effort against the selected model.
- `scheduled-content-search`: Add filters and exact count to scheduled-session search while preserving cursor semantics.
- `scheduled-task-sessions`: Add result-viewed filtering to the scheduled-session list.

## Impact

- Database initialization SQL, numbered migrations, and schema parity checks for MySQL and PostgreSQL.
- Model catalog loading/validation, `GET /api/v1/models`, turn and scheduled-task model validation, and OpenAPI contracts.
- Scheduled-session search/list HTTP parsing, service/store filters, both SQL dialects, cursor validation, and search/list tests.
- `api/openapi.yaml` and the affected capability specs and deployment documentation.
