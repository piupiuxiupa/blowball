# Design

## Context

See `proposal.md` for motivation. The relevant existing contracts are `database-backend`, `database-backed-model-catalog`, `agent-reasoning-configuration`, `per-request-model-selection`, `scheduled-content-search`, and `scheduled-task-sessions`.

MySQL's numbered migration files live in `migrations/mysql/`; PostgreSQL starts from `migrations/postgres/040_baseline.sql` and applies later same-numbered migrations. Model entries currently expose one `thinking` flag and share a deployment default effort. Scheduled-session search uses keyset pagination ordered by `update_time, session_id`, while the ordinary scheduled-session list already has exact count and `create_time`/`update_time` filters.

## Goals / Non-Goals

**Goals:**

- Make a fresh schema install one SQL invocation per selected database backend without changing the upgrade path for existing databases.
- Express model-specific reasoning choices and resolve an omitted request effort deterministically.
- Add the requested filters and exact count without weakening owner/source isolation or cursor stability.

**Non-Goals:**

- Do not remove or renumber existing incremental migrations.
- Do not add model-catalog CRUD or runtime hot reload.
- Do not change the scheduled-task definition search API; read state belongs to scheduled sessions.
- Do not change relevance ranking, snippet generation, or the five-second search deadline.

## Decisions

### D1: Keep incremental migrations and add two bootstrap snapshots

Add one MySQL and one PostgreSQL full-schema SQL file under a bootstrap-only location outside the directories scanned as incremental migrations. Treat each as a checked-in snapshot of its backend's current migration result. Keep the existing numbered migrations as the source for upgrades and the reference used by schema-parity tests.

This is preferable to replacing migration history: existing installations still need ordered, incremental upgrades. A single cross-backend SQL file is also rejected because backend DDL and search definitions differ. Snapshot tests will apply the regular migration track and the one-shot file to disposable schemas and compare the resulting schema.

Whenever a schema migration is added, update the corresponding bootstrap snapshot and run the parity checks for both backends. The files are snapshots, not a second upgrade mechanism.

### D2: Store per-model effort choices relationally

Keep `thinking` as the wire-family capability. Add a child relation keyed by model name for supported effort values and an optional model-level default on the catalog entry. A normalized relation avoids backend-specific JSON decoding and makes duplicate model/effort pairs constrainable in both databases.

For backward-compatible migration, existing thinking entries are initially populated with the existing closed effort set. Operators can then narrow each model's set and set a model default where the deployment default is unsupported. Non-thinking entries have no supported effort rows and no model-level effort default.

Load entries, supported effort rows, and settings in the same read-only consistent transaction. The immutable snapshot carries the supported set and the resolved model default; non-thinking models have an empty set and a `null` public default. Resolution for thinking models is:

1. Explicit request effort, if supplied.
2. Model-level default, if supplied.
3. Deployment-level default.

The selected value must be supported by the selected thinking model. An omitted model default therefore requires the deployment default to be supported by that model; otherwise startup validation fails and gives the operator a clear model-specific error. Non-thinking models retain the existing behavior of not sending an effort parameter.

Expose supported efforts and each model's effective default in `/api/v1/models`; keep the top-level deployment default for compatibility. Server-side request validation remains authoritative even if a client uses the exposed choices.

### D3: Share filter semantics, keep search ordering stable

The scheduled-session list and search both accept `time_field=create_time|update_time`, RFC3339 bounds, and the tri-state `result_viewed` filter (`true`, `false`, or literal `null`; omitted means no state filter). List keeps its existing behavior, where `time_field` selects both filtering and ordering. Search filters on the selected time field but keeps its existing `update_time DESC, session_id DESC` ordering so pagination remains a stable keyset.

Carry the validated filters from HTTP through service and store parameters. Apply owner, live-session, optional task, date, and result-viewed conditions to the session row in both database dialects before page selection. Content search must still select at most one representative message per session.

### D4: Count distinct search sessions before cursor pagination

The search count is the exact number of distinct matching sessions after owner, task, full-text scope/query, date, and viewed-state filters, but before applying the keyset cursor. It is not the current page length and does not shrink on later cursor pages.

Implement a fixed additional count query per request using the same full-text candidate and session filters as the result query, excluding only the cursor predicate and page limit. Count sessions rather than matching messages. Return `result_viewed` with each search result so clients can display the state represented by the filter.

Extend the session-search cursor binding to include `time_field`, both time bounds, and `result_viewed`, in addition to normalized query, scope, and task ID. A cursor from a different filter set is invalid. Existing cursors without the new binding are rejected and clients can restart from the first page.

The fixed five-second storage deadline remains in force. Both backend real-database suites must verify filter parity, distinct counts, cursor binding, and acceptable query plans; the count query must not introduce per-result lookups.

## Risks / Trade-offs

- [A full-text count can cost more than fetching one page] → Reuse indexed candidates, count distinct sessions in SQL, preserve owner/task predicates in the indexed access path, and run real-backend performance tests under the existing deadline.
- [A stale bootstrap snapshot can diverge from migrations] → Add disposable-schema parity tests and require snapshot updates with every schema migration.
- [Existing model rows may claim unsupported effort values] → Backfill the previous closed set for compatibility, then require operators to narrow choices and set a model default for models that cannot use the deployment default before rollout.
- [New cursor binding invalidates previously issued search cursors] → Return the existing invalid-cursor error and have clients restart the search; no stored cursor state is lost.
- [A model-level default can conflict with structured output] → Validate effective defaults in startup checks and explicit effort in request/task validation; do not silently downgrade.

## Migration Plan

1. Add the next same-numbered MySQL and PostgreSQL schema migration after the current shared migration sequence for the model-level default and supported-effort relation; backfill existing thinking models to the old allowed set.
2. Update both full-schema bootstrap snapshots to include the catalog change and the complete current schema. Verify fresh-install parity against each ordered migration track.
3. Before deploying API/Agent, configure actual per-model supported levels; set a model-level default where the deployment default is unsupported. Restart API and Agent to load the new validated catalog snapshot.
4. Deploy the scheduled-session filter/count changes and clients that send the new filters or read `count`. Search clients must restart a query if an older cursor is rejected.
5. For rollback, roll back application binaries while retaining the additive schema. Older binaries ignore the new catalog relation/column and search fields; do not remove the schema during application rollback.
