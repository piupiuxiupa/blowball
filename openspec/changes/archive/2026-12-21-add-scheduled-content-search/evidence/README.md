# Scheduled content search — real-backend performance and migration evidence

Date: 2026-12-18. Environment details: [environment.txt](environment.txt).

## Dataset and method

Both backends received the same deterministic representative dataset (seed code in
`services/scheduler/internal/store/scheduled_search_performance_test.go`):

* 10 users with single-user skew: `perf-u00` owns 600 of 1,000 sessions and
  1,200 of 2,000 tasks (soft-deleted tasks included in the table).
* 2,000 `scheduled_tasks`, 1,000 `scheduled_sessions`, 1,000 `scheduled_titles`,
  20,000 `scheduled_messages` (16 searchable + 4 excluded tool/reasoning/sub-agent/
  lifecycle rows per session).
* Keywords cover Chinese (`季度报告`), English (`quarterly report`), a code
  identifier (`ReportPayload_v2`), a common term (`common`, present in ~20% of
  sessions' message rows → 4,000 FULLTEXT docs / 3,200 searchable rows), special
  operators / SQL metacharacters, optional `task_id` filtering, and deep cursors
  generated from the mid-point of the matching result order.
* Warm runs: 3 warmups + 50 measured calls per matrix entry, wall-time measured
  around the real store/service call (`SearchTasks` / `SearchScheduledSessions`).
* Cold runs: DB container restart + OS page cache drop
  (`sync; echo 3 > /proc/sys/vm/drop_caches` via a privileged container), then a
  single measured call after connection setup. Four common-term probes per
  backend: `task_common`, `title_common`, `content_common`,
  `content_task_common`.
* Raw evidence: [mysql-prepare.txt](mysql-prepare.txt),
  [mysql-warm.txt](mysql-warm.txt) (includes all `EXPLAIN ANALYZE` plans),
  [mysql-cold.txt](mysql-cold.txt), [postgres-prepare.txt](postgres-prepare.txt),
  [postgres-warm.txt](postgres-warm.txt) (includes all `EXPLAIN (ANALYZE, BUFFERS,
  FORMAT TEXT)` plans), [postgres-cold.txt](postgres-cold.txt).

Gate: warm p95 ≤ 50 ms and p99 ≤ 200 ms for every matrix entry; cold first query
≤ 1,000 ms.

## Migration, backfill and write amplification

Before applying `042_scheduled_content_search.sql` on the already-seeded pre-042
schema, an equal 8,000-row benchmark workload (1,000 tasks, 1,000 sessions,
1,000 titles, 5,000 messages) was inserted, timed and removed; after applying
042 the same workload was repeated and removed.

| Metric | MySQL 8.0 | PostgreSQL 17 |
| --- | ---: | ---: |
| Seed duration (ms) | 673.3 | 549.9 |
| Migration 042 duration incl. backfill/index build (ms) | 1603.2 | 621.5 |
| Write benchmark before 042 (ms / rows/s) | 192.9 / 41468.5 | 209.6 / 38170.0 |
| Write benchmark after 042 (ms / rows/s) | 395.5 / 20225.4 | 738.3 / 10835.6 |
| Write amplification (after / before) | 2.05× | 3.52× |

MySQL existing rows were indexed directly by `ALTER TABLE ... ADD FULLTEXT INDEX
... WITH PARSER ngram` (no backfill). PostgreSQL existing rows were backfilled
by the migration's `INSERT ... SELECT ... ON CONFLICT DO NOTHING` statements
before the BM25 indexes were created; trigger/backfill verification is covered
by `TestPostgresScheduledSearchMigration_BackfillsExistingRows` and
`TestPostgresScheduledSearchProjections_SyncLifecycleAndExclusions`.

### Sizes after migration

MySQL (InnoDB table sizes; FULLTEXT indexes are included in `index_mb`; MySQL
does not expose FULLTEXT entries in `mysql.innodb_index_stats`):

```
relation=scheduled_messages data_mb=7.52 index_mb=3.77 total_mb=11.28
relation=scheduled_sessions data_mb=0.28 index_mb=0.84 total_mb=1.13
relation=scheduled_tasks data_mb=1.52 index_mb=0.61 total_mb=2.13
relation=scheduled_titles data_mb=0.16 index_mb=0.08 total_mb=0.23
```

PostgreSQL (authoritative tables, projection tables and BM25 indexes):

```
relation=scheduled_tasks total=2616 kB
relation=scheduled_sessions total=1880 kB
relation=scheduled_titles total=368 kB
relation=scheduled_messages total=11 MB
relation=scheduled_task_search_projection total=4184 kB
relation=scheduled_title_search_projection total=3200 kB
relation=scheduled_message_search_projection total=8440 kB
```

## Warm latency matrix

### MySQL 8.0

| Query | Rows | p50 (ms) | p95 (ms) | p99 (ms) | max (ms) |
| --- | ---: | ---: | ---: | ---: | ---: |
| task_chinese | 20 | 2.271 | 2.914 | 3.949 | 3.949 |
| task_english | 20 | 5.273 | 5.516 | 5.678 | 5.678 |
| task_code | 20 | 4.980 | 5.329 | 6.020 | 6.020 |
| task_common | 20 | 2.922 | 3.263 | 3.841 | 3.841 |
| task_deep_common | 20 | 3.023 | 3.202 | 3.421 | 3.421 |
| task_operators | 20 | 3.557 | 4.190 | 4.783 | 4.783 |
| title_chinese | 20 | 0.921 | 1.075 | 1.558 | 1.558 |
| title_english | 20 | 2.131 | 2.236 | 2.347 | 2.347 |
| title_code | 20 | 1.013 | 1.223 | 1.986 | 1.986 |
| title_common | 20 | 1.359 | 1.458 | 1.533 | 1.533 |
| title_task_scoped | 12 | 0.889 | 1.198 | 1.559 | 1.559 |
| title_deep_common | 20 | 1.317 | 1.496 | 1.533 | 1.533 |
| title_operators | 20 | 3.238 | 3.374 | 3.618 | 3.618 |
| content_chinese | 20 | 3.225 | 3.444 | 3.457 | 3.457 |
| content_english | 20 | 9.066 | 9.538 | 11.778 | 11.778 |
| content_code | 20 | 2.930 | 3.116 | 3.136 | 3.136 |
| content_common | 20 | 15.323 | 15.870 | 16.827 | 16.827 |
| content_task_chinese | 12 | 2.844 | 2.974 | 3.103 | 3.103 |
| content_task_common | 12 | 12.195 | 12.978 | 18.614 | 18.614 |
| content_deep_common | 20 | 14.724 | 15.030 | 15.186 | 15.186 |
| content_operators | 20 | 14.715 | 15.321 | 16.610 | 16.610 |

### PostgreSQL 17

| Query | Rows | p50 (ms) | p95 (ms) | p99 (ms) | max (ms) |
| --- | ---: | ---: | ---: | ---: | ---: |
| task_chinese | 20 | 1.056 | 1.677 | 9.465 | 9.465 |
| task_english | 20 | 1.576 | 1.870 | 2.560 | 2.560 |
| task_code | 20 | 0.944 | 1.367 | 1.826 | 1.826 |
| task_common | 20 | 1.069 | 1.170 | 1.380 | 1.380 |
| task_deep_common | 20 | 1.675 | 1.823 | 1.981 | 1.981 |
| task_operators | 20 | 1.799 | 1.910 | 2.317 | 2.317 |
| title_chinese | 20 | 0.729 | 1.363 | 7.418 | 7.418 |
| title_english | 20 | 3.337 | 3.470 | 3.702 | 3.702 |
| title_code | 20 | 0.575 | 0.723 | 1.042 | 1.042 |
| title_common | 20 | 1.070 | 1.174 | 1.625 | 1.625 |
| title_task_scoped | 12 | 0.472 | 1.180 | 1.402 | 1.402 |
| title_deep_common | 20 | 0.931 | 1.269 | 7.651 | 7.651 |
| title_operators | 20 | 3.372 | 3.541 | 3.912 | 3.912 |
| content_chinese | 20 | 2.280 | 4.068 | 14.751 | 14.751 |
| content_english | 20 | 5.071 | 5.696 | 5.805 | 5.805 |
| content_code | 20 | 1.913 | 2.375 | 2.504 | 2.504 |
| content_common | 20 | 2.601 | 2.912 | 3.306 | 3.306 |
| content_task_chinese | 12 | 1.892 | 2.843 | 3.263 | 3.263 |
| content_task_common | 12 | 1.846 | 2.085 | 2.304 | 2.304 |
| content_deep_common | 20 | 2.474 | 2.683 | 2.913 | 2.913 |
| content_operators | 20 | 5.571 | 6.247 | 6.511 | 6.511 |

## Cold-cache first-query latency

### MySQL 8.0

| Query | Rows | First-query elapsed (ms) |
| --- | ---: | ---: |
| task_common | 20 | 89.221 |
| title_common | 20 | 82.899 |
| content_common | 20 | 119.103 |
| content_task_common | 12 | 109.009 |

### PostgreSQL 17

| Query | Rows | First-query elapsed (ms) |
| --- | ---: | ---: |
| task_common | 20 | 268.476 |
| title_common | 20 | 255.835 |
| content_common | 20 | 467.816 |
| content_task_common | 12 | 388.690 |

## Query-plan observations

* MySQL task search uses `idx_scheduled_tasks_name_prompt_ngram`; title search
  uses `idx_scheduled_titles_title_ngram`; content search uses
  `idx_scheduled_messages_content_ngram`, then the `scheduled_sessions` primary
  key for owner/task filtering and the dedupe window over latest matching rows.
  Scoped content plans show `Full-text index search ... (content='common')` with
  owner/task filters applied on the session join; no plan uses `LIKE` or scans
  `*_deleted` / ordinary tables.
* PostgreSQL task/title/message plans show `Custom Scan (ParadeDB Base Scan)`
  on the respective `scheduled_*_search_projection` via
  `idx_sched_task_search_bm25` / `idx_sched_title_search_bm25` /
  `idx_sched_message_search_bm25`. Tantivy queries include literal `user_id`
  and, for scoped title/content queries, literal `task_id` terms; the content
  representative statement adds the page's `session_id` term set. No plan uses
  `LIKE` or scans ordinary/archive tables.
* Full plans for every matrix query are in the warm logs above.

## Reproduction

The opt-in perf test is driven by `SCHEDULED_SEARCH_PERF=1`,
`SCHEDULED_SEARCH_PERF_BACKEND=mysql|postgres`, `SCHEDULED_SEARCH_PERF_MODE=prepare|warm|cold`,
`SCHEDULED_SEARCH_PERF_DSN`, and (cold) `SCHEDULED_SEARCH_PERF_QUERY`:

```bash
# prepare (fresh pre-042 DB): seed, write benchmark before/after 042, time 042, sizes
SCHEDULED_SEARCH_PERF=1 SCHEDULED_SEARCH_PERF_BACKEND=mysql SCHEDULED_SEARCH_PERF_MODE=prepare \
  SCHEDULED_SEARCH_PERF_DSN='<dsn>' go test ./services/scheduler/internal/store -run TestScheduledSearchPerformance -count=1 -v

# warm matrix (3 warmups + 50 runs per query, then EXPLAIN ANALYZE plans)
SCHEDULED_SEARCH_PERF=1 SCHEDULED_SEARCH_PERF_BACKEND=mysql SCHEDULED_SEARCH_PERF_MODE=warm \
  SCHEDULED_SEARCH_PERF_DSN='<dsn>' go test ./services/scheduler/internal/store -run TestScheduledSearchPerformance -count=1 -v

# cold first-query probe (restart DB + drop OS page cache before each key)
SCHEDULED_SEARCH_PERF=1 SCHEDULED_SEARCH_PERF_BACKEND=mysql SCHEDULED_SEARCH_PERF_MODE=cold \
  SCHEDULED_SEARCH_PERF_QUERY=content_common SCHEDULED_SEARCH_PERF_DSN='<dsn>' \
  go test ./services/scheduler/internal/store -run TestScheduledSearchPerformance -count=1 -v
```

Full gate commands and results are recorded in [verification.txt](verification.txt).

## Gate result

| Backend | Warm p95 ≤ 50 ms | Warm p99 ≤ 200 ms | Cold first ≤ 1,000 ms |
| --- | --- | --- | --- |
| MySQL 8.0 | PASS (max p95 15.870 ms) | PASS (max p99 18.614 ms) | PASS (max 119.103 ms) |
| PostgreSQL 17 | PASS (max p95 6.247 ms) | PASS (max p99 14.751 ms) | PASS (max 467.816 ms) |

Lifecycle/behavior matrix for both backends is covered by the real-database
suites in `pkg/store/mysql` and `services/scheduler/internal/store` (see
`lifecycle-tests.txt`, produced with both `MYSQL_TEST_DSN` and `PG_TEST_DSN`).
