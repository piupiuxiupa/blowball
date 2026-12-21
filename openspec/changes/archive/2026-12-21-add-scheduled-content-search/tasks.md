## 1. Search contracts and shared primitives

- [x] 1.1 Add scheduled task/session search request, params, result and match models, including required title/content scope, bounded snippets and 5-second search error semantics; add normalization and DTO unit tests without changing ordinary search behavior.
- [x] 1.2 Add versioned task and session search cursor codecs bound to their complete query fingerprints and stable sort tuples; test tampering, cross-q/scope/task reuse, limit+1 paging and equal-timestamp tie breaks.
- [x] 1.3 Extend `api/proto/scheduler/v1/scheduler.proto` with authenticated `SearchTasks` request/response and explicit search error mappings, restrict the method to the main-service identity, run `make proto`, and add RPC authorization/contract tests.

## 2. Database search structures

- [x] 2.1 Add the sequential MySQL migration for ngram FULLTEXT indexes on `scheduled_tasks(name,prompt)`, `scheduled_titles(title)` and `scheduled_messages(content)`, with existing-row, rollback, literal-operator and migration tests plus documented operational caveats.
- [x] 2.2 Add the sequential PostgreSQL migration for the task/title/message search projections, jieba BM25 indexes, backfill and synchronization triggers; test existing rows, searchable-row exclusion, updates, deletes, task soft delete/restore and session deletion against real PostgreSQL.

## 3. Scheduler task search

- [x] 3.1 Implement Scheduler store task search on both dialects using parameterized full-text matching, owner/deleted filtering, `(update_time,task_id)` keyset pagination and complete task rows; add SQL-shape and real MySQL/PostgreSQL behavior tests.
- [x] 3.2 Implement Scheduler task service and RPC search validation, cursor handling, fixed storage deadline and error mapping without a local API fallback; add service/RPC tests for invalid input, owner isolation, unavailable dependencies and stable pages.

## 4. Scheduled session title/content search

- [x] 4.1 Extend the source-bound scheduled session service/store interfaces with independent title/content search params and results, optional task filtering, cursor validation, 5-second deadlines and no Redis access; add validation, timeout, cross-user task and source-isolation unit tests.
- [x] 4.2 Implement MySQL title and content search queries with separate indexes, owner/task predicates, session deduplication, latest representative messages, fixed joins and rune-safe bounded snippets; add real MySQL coverage for global/task-scoped searches and excluded content.
- [x] 4.3 Implement PostgreSQL title and content page/representative queries over the projections with owner/task index pushdown and equivalent pagination/snippets; add real PostgreSQL behavior and query-plan assertions without N+1 enrichment.

## 5. HTTP and public API

- [x] 5.1 Add both authenticated handlers and static routes, Scheduler/session wiring, complete response DTOs and uniform `INVALID_SEARCH_*`/`SEARCH_UNAVAILABLE` mappings; test route coexistence, validation before dependencies, title/content response shapes and cross-user empty results.
- [x] 5.2 Update `api/openapi.yaml` with both endpoints, query parameters, discriminated session match schemas, cursor pagination and error responses; verify the contract and add HTTP/integration tests for deleted-parent history and deleted-session exclusion.

## 6. Verification, performance evidence and rollout

- [x] 6.1 Update `docs/scheduled-tasks.md` and the search migration/runbook with MySQL/PostgreSQL apply order, backfill/trigger checks, Scheduler-before-API deployment, rollback and client examples for global and task-scoped title/content searches.
- [x] 6.2 Run representative MySQL 8.0 and PostgreSQL 17 migration, lifecycle and performance matrices, capture cold/warm latency, `EXPLAIN ANALYZE`, index/projection size, DDL/backfill duration and write amplification under `openspec/changes/add-scheduled-content-search/evidence/`; do not pass the gate unless the specified limits hold.
- [x] 6.3 Run the required real-database suites with both `MYSQL_TEST_DSN` and `PG_TEST_DSN`, then run `make test`, `make lint`, `openspec validate --all --strict --no-interactive` and `git diff --check`; review the complete diff and record verification evidence.
