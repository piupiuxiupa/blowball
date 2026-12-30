# Scheduled content search — migration / rollout / rollback

## Contract

Two authenticated `api/all` routes expose scheduled content search:

| Method | Path | Purpose |
| --- | --- | --- |
| GET | `/api/v1/scheduled-tasks/search?q=&limit=&cursor=` | Full-text search over the current user's live task `name` and `prompt` |
| GET | `/api/v1/scheduled-sessions/search?q=&scope=title\|content&task_id=&time_field=&start_time=&end_time=&result_viewed=&limit=&cursor=` | Classified search over live scheduled-session titles or message bodies with exact distinct-session count |

Common rules:

* `q` is trimmed and must contain 2–100 runes; `limit` is 1–100 (default 20)
  and values outside the range are rejected.
* Responses are `{tasks, limit, next_cursor}` for task search and
  `{sessions, count, limit, next_cursor}` for session search. Task search has no
  exact count. Session search computes an exact `count` of distinct matching
  sessions after all filters and before cursor pagination via one fixed count
  query; the count is identical on every cursor page. `next_cursor` is always
  present and is `""` on the last page.
* Task results are ordered by `(update_time DESC, task_id DESC)` and returned as
  complete current `ScheduledTask` settings. A task page may contain fewer
  tasks than `limit` when the aggregate response-size budget (about 3 MiB of
  task payload) is reached so it stays below gRPC's default 4 MiB message
  limit; use `next_cursor` to fetch the remainder. Session results are ordered
  by `(update_time DESC, session_id DESC)` and carry `session_id`, `task_id`,
  `occurrence_id`, `run_id`, `title`, `update_time`, tri-state `result_viewed`
  and a discriminated `match`. Optional `time_field=create_time|update_time`
  (default `update_time`) selects the session date filter column while ordering
  stays `(update_time DESC, session_id DESC)`; `start_time`/`end_time` are
  half-open RFC3339 bounds usable independently; `result_viewed=true|false|null`
  filters the viewed state exactly (omitted includes all states).
* `scope` is required and accepts only the exact lowercase `title` or `content`.
  Missing, `all`, unknown or differently-cased values return
  `400 INVALID_SEARCH_SCOPE`.
* `task_id` is optional; after trimming, empty means all task sessions owned by
  the current user. Another owner's `task_id` yields `200` with an empty result.
* Title hits have `match.type=title` with a bounded plain-text title snippet and
  **no** message fields (`message_id`, `trace_id`, `msg_index`, `msg_time`,
  `role`). Content hits have `match.type=content` with the latest matching
  representative message by `(msg_time DESC, id DESC)` and its bounded
  plain-text snippet (at most 240 runes, no server-generated HTML). Sessions are
  deduplicated within a page.
* Content search covers only searchable scheduled messages: complete user rows
  and root Confucius final/legacy body rows. Tool payloads, tool calls/results,
  sub-agents, reasoning and lifecycle rows are excluded, as are ordinary tables,
  `*_deleted` archives and `.cron` resources.
* Soft-deleting a parent task hides it from task search but does **not** hide
  its live history sessions from scheduled-session search. Deleting a session
  removes its title and content from both scopes.
* Search never reads Redis, uses a fixed 5-second storage deadline, and maps
  timeout/cancellation or an unavailable search dependency to
  `503 SEARCH_UNAVAILABLE` (logged with `trace_id`). Other storage failures use
  the uniform `500 INTERNAL` envelope.
* Task search is delegated through the authenticated Scheduler `SearchTasks`
  RPC. The method is authorized only for main-service identities
  (`blowball-api` / `blowball-main`), never `blowball-agent` or
  `blowball-scheduler`. API has no local task-store fallback.
* Cursors are opaque, versioned, and bound to the complete query fingerprint:
  trimmed `q` for tasks; trimmed `q`, `scope`, trimmed `task_id`, `time_field`,
  `start_time`, `end_time` and `result_viewed` for sessions. Reusing a cursor
  with a different query, scope or filter set returns
  `400 INVALID_SEARCH_CURSOR` before any storage call. Pre-change cursors are
  rejected and clients restart from the first page.

### Client examples

```bash
TOKEN='<jwt>'
BASE='http://localhost:8080'

# Task name/prompt search (default limit 20)
curl -sS -G "$BASE/api/v1/scheduled-tasks/search" \
  -H "Authorization: Bearer $TOKEN" \
  --data-urlencode 'q=季度报告' --data-urlencode 'limit=20'

# Global title search across all owned task sessions
curl -sS -G "$BASE/api/v1/scheduled-sessions/search" \
  -H "Authorization: Bearer $TOKEN" \
  --data-urlencode 'q=季度报告' --data-urlencode 'scope=title' --data-urlencode 'limit=20'

# Global content search, next page
curl -sS -G "$BASE/api/v1/scheduled-sessions/search" \
  -H "Authorization: Bearer $TOKEN" \
  --data-urlencode 'q=季度报告' --data-urlencode 'scope=content' \
  --data-urlencode 'cursor=<next_cursor>'

# Task-scoped content search (same q/scope/task_id as the first page)
curl -sS -G "$BASE/api/v1/scheduled-sessions/search" \
  -H "Authorization: Bearer $TOKEN" \
  --data-urlencode 'q=季度报告' --data-urlencode 'scope=content' \
  --data-urlencode 'task_id=<task_id>'

# Filtered content search: creation-time range + unviewed results
curl -sS -G "$BASE/api/v1/scheduled-sessions/search" \
  -H "Authorization: Bearer $TOKEN" \
  --data-urlencode 'q=季度报告' --data-urlencode 'scope=content' \
  --data-urlencode 'time_field=create_time' \
  --data-urlencode 'start_time=2026-01-01T00:00:00Z' \
  --data-urlencode 'end_time=2026-01-02T00:00:00Z' \
  --data-urlencode 'result_viewed=false'
```

Example title hit:

```json
{
  "sessions": [
    {
      "session_id": "sched-sess-1",
      "task_id": "task-1",
      "occurrence_id": "occ-1",
      "run_id": "run-1",
      "title": "Quarterly planning",
      "update_time": "2026-12-03T14:00:00Z",
      "result_viewed": false,
      "match": {"type": "title", "snippet": "Quarterly planning"}
    }
  ],
  "count": 1,
  "limit": 20,
  "next_cursor": ""
}
```

Example content hit:

```json
{
  "sessions": [
    {
      "session_id": "sched-sess-2",
      "task_id": "task-1",
      "occurrence_id": "occ-2",
      "run_id": "run-2",
      "title": "Report",
      "update_time": "2026-12-03T13:00:00Z",
      "result_viewed": null,
      "match": {
        "type": "content",
        "message_id": 42,
        "trace_id": "018f9b8a-7c1a-7e6a-8e6a-6c1a7c1a7c1a",
        "msg_index": 1,
        "msg_time": "2026-12-03T12:59:00.123Z",
        "role": "assistant",
        "snippet": "…near the 季度报告 match…"
      }
    }
  ],
  "count": 1,
  "limit": 20,
  "next_cursor": ""
}
```

Error codes: `400 INVALID_SEARCH_QUERY`, `INVALID_SEARCH_LIMIT`,
`INVALID_SEARCH_CURSOR`, `INVALID_SEARCH_SCOPE`, `INVALID_TIME_FIELD`,
`INVALID_TIME_RANGE`, `INVALID_RESULT_VIEWED`; `401 UNAUTHORIZED`;
`503 SEARCH_UNAVAILABLE`; `500 INTERNAL`.

## Apply order

Apply the schema migration before deploying binaries that serve the new routes.
Older binaries tolerate the additive structures. Both migration tracks are
sequential and additive; no content rows are rewritten or moved.

### MySQL 8.0

`migrations/mysql/042_scheduled_content_search.sql` adds ngram FULLTEXT indexes to
`scheduled_tasks(name, prompt)`, `scheduled_titles(title)` and
`scheduled_messages(content)`:

* `idx_scheduled_tasks_name_prompt_ngram`
* `idx_scheduled_titles_title_ngram`
* `idx_scheduled_messages_content_ngram`

Existing rows are indexed by MySQL directly; no backfill is required. Evaluate
disk use, DDL duration, locking and replication lag on a representative
backup/replica first; do not add `LOCK=NONE` without verifying it on the target
version and workload.

```bash
mysql -h <host> -u <user> -p <database> < migrations/mysql/042_scheduled_content_search.sql
```

Verify indexes after applying:

```sql
SELECT table_name, index_name, index_type,
       GROUP_CONCAT(column_name ORDER BY seq_in_index) AS columns
FROM information_schema.statistics
WHERE table_schema = DATABASE()
  AND index_name IN (
    'idx_scheduled_tasks_name_prompt_ngram',
    'idx_scheduled_titles_title_ngram',
    'idx_scheduled_messages_content_ngram'
  )
GROUP BY table_name, index_name, index_type;
```

### PostgreSQL 17

`migrations/postgres/042_scheduled_content_search.sql` requires the `pg_search`
extension and migration `041_message_search_projection.sql` (install them in
order: `040_baseline.sql` on a fresh database, then `041`, then `042`). A fresh
empty database may use the single bootstrap snapshot
`migrations/bootstrap/postgres.sql` (or `migrations/bootstrap/mysql.sql` for
MySQL) instead of the ordered files; existing databases apply only the new
numbered migration files.

```bash
# Fresh database
for f in migrations/postgres/040_baseline.sql \
         migrations/postgres/041_message_search_projection.sql \
         migrations/postgres/042_scheduled_content_search.sql; do
  psql -h <host> -U <user> -d <database> -v ON_ERROR_STOP=1 -f "$f"
done

# Existing database already on 041
psql -h <host> -U <user> -d <database> -v ON_ERROR_STOP=1 \
  -f migrations/postgres/042_scheduled_content_search.sql
```

The migration creates three projection tables with triggers and backfills
existing rows, then creates jieba BM25 indexes:

* `scheduled_task_search_projection` (only live tasks) + `idx_sched_task_search_bm25`
* `scheduled_title_search_projection` (live session current titles) + `idx_sched_title_search_bm25`
* `scheduled_message_search_projection` (searchable messages only) + `idx_sched_message_search_bm25`

`user_id` and optional `task_id` are literal fields in the BM25 indexes so owner
and task predicates participate in index access. Triggers run with invoker
privileges: the database role writing `scheduled_tasks`, `scheduled_titles`,
`scheduled_messages` or `scheduled_sessions` needs `INSERT/UPDATE/DELETE` on the
projection tables in addition to its existing permissions.

Verify backfill counts and trigger presence/sync after applying:

```sql
-- Projection must equal the authoritative live/searchable row sets.
SELECT (SELECT count(*) FROM scheduled_tasks WHERE deleted_at IS NULL) AS live_tasks,
       (SELECT count(*) FROM scheduled_task_search_projection) AS projected_tasks;

SELECT (SELECT count(*) FROM scheduled_titles t
        JOIN scheduled_sessions s ON s.session_id = t.session_id) AS live_titles,
       (SELECT count(*) FROM scheduled_title_search_projection) AS projected_titles;

SELECT (SELECT count(*) FROM scheduled_messages m
        JOIN scheduled_sessions s ON s.session_id = m.session_id
        WHERE ((m.role = 'user' AND m.agent = 'user' AND m.event_type = 'message')
            OR (m.role = 'assistant' AND m.agent = 'Confucius'
                AND m.event_type IN ('message', 'token')))
          AND COALESCE(m.run_id, '') = ''
          AND COALESCE(m.agent_instance_id, '') = '') AS searchable_messages,
       (SELECT count(*) FROM scheduled_message_search_projection) AS projected_messages;

-- Orphan/stale checks: every query must return 0 rows.
SELECT p.task_id FROM scheduled_task_search_projection p
LEFT JOIN scheduled_tasks t ON t.task_id = p.task_id
WHERE t.task_id IS NULL OR t.deleted_at IS NOT NULL;

SELECT p.session_id FROM scheduled_title_search_projection p
LEFT JOIN scheduled_titles t ON t.session_id = p.session_id
LEFT JOIN scheduled_sessions s ON s.session_id = p.session_id
WHERE t.session_id IS NULL OR s.session_id IS NULL;

SELECT p.message_id FROM scheduled_message_search_projection p
LEFT JOIN scheduled_messages m ON m.id = p.message_id
LEFT JOIN scheduled_sessions s ON s.session_id = p.session_id
WHERE m.id IS NULL OR s.session_id IS NULL;

-- Trigger and index inventory.
SELECT tgname FROM pg_trigger
WHERE NOT tgisinternal AND tgname LIKE 'trg_scheduled_%_search_projection_%'
ORDER BY tgname;

SELECT indexname FROM pg_indexes
WHERE schemaname = 'public'
  AND indexname IN ('idx_sched_task_search_bm25', 'idx_sched_title_search_bm25', 'idx_sched_message_search_bm25')
ORDER BY indexname;
```

Optional trigger sync smoke check (rolled back; never run on production data
without a transaction):

```sql
BEGIN;
UPDATE scheduled_titles SET title = title || ' check'
WHERE session_id = (SELECT session_id FROM scheduled_title_search_projection LIMIT 1);
SELECT count(*) = 0 AS synced
FROM scheduled_title_search_projection p
JOIN scheduled_titles t USING (session_id)
WHERE p.title <> t.title;
ROLLBACK;
```

If rows were imported outside the normal write path (for example via
`scripts/mysql-to-pg/`), rebuild these derived projections after import by
running the backfill `INSERT ... SELECT ... ON CONFLICT DO NOTHING` statements
from `042` again (after any needed delete of stale projection rows).

## Deployment order (Scheduler before API)

1. Apply the MySQL or PostgreSQL migration and run the checks above. Do not
   expose client search traffic yet.
2. Deploy the **Scheduler** with `SearchTasks` first. The proto change is wire
   compatible and old API binaries do not call the new method. Verify the RPC
   allowlist still gives `SearchTasks` only to `blowball-api` / `blowball-main`.
3. Deploy the **API** with the two static search routes (and regenerate clients
   from `api/openapi.yaml`). Old clients ignore the additive endpoints.
4. Validate task name/prompt search, global and task-scoped title/content
   search, owner isolation, cross-user `task_id` empty results, cursor binding,
   deleted-session exclusion, Scheduler-offline `503 SEARCH_UNAVAILABLE`, and
   that ordinary session search still excludes scheduled tables.
5. Apply the performance gate on representative MySQL 8.0 and PostgreSQL 17
   data before opening client traffic. Warm p95 must be ≤ 50 ms and p99 ≤
   200 ms; with database and OS page caches cold, the first search must be
   ≤ 1 s. Capture `EXPLAIN ANALYZE`, index/projection size, DDL/backfill
   duration and write amplification under
   `openspec/changes/archive/2026-12-21-add-scheduled-content-search/evidence/`. Fakes or SQL
   mocks are not performance evidence.

## Rollback

1. Stop client search traffic and roll back the **API** (and frontend) first.
   Then roll back the **Scheduler**. The new RPC/HTTP surface disappears without
   any data migration.
2. Keep the new MySQL indexes and PostgreSQL projections for ordinary code
   rollback: old binaries ignore them and authoritative data is unchanged.
3. Only when no binary serving search and no search traffic remain, optionally
   remove the structures as a separate database operation:

   MySQL:

   ```sql
   ALTER TABLE `scheduled_tasks` DROP INDEX `idx_scheduled_tasks_name_prompt_ngram`;
   ALTER TABLE `scheduled_titles` DROP INDEX `idx_scheduled_titles_title_ngram`;
   ALTER TABLE `scheduled_messages` DROP INDEX `idx_scheduled_messages_content_ngram`;
   ```

   PostgreSQL:

   ```sql
   DROP TRIGGER IF EXISTS trg_scheduled_tasks_search_projection_write ON scheduled_tasks;
   DROP TRIGGER IF EXISTS trg_scheduled_tasks_search_projection_delete ON scheduled_tasks;
   DROP TRIGGER IF EXISTS trg_scheduled_titles_search_projection_write ON scheduled_titles;
   DROP TRIGGER IF EXISTS trg_scheduled_titles_search_projection_delete ON scheduled_titles;
   DROP TRIGGER IF EXISTS trg_scheduled_messages_search_projection_write ON scheduled_messages;
   DROP TRIGGER IF EXISTS trg_scheduled_messages_search_projection_delete ON scheduled_messages;
   DROP TRIGGER IF EXISTS trg_scheduled_sessions_search_projection_delete ON scheduled_sessions;
   DROP TABLE IF EXISTS scheduled_task_search_projection;
   DROP TABLE IF EXISTS scheduled_title_search_projection;
   DROP TABLE IF EXISTS scheduled_message_search_projection;
   DROP FUNCTION IF EXISTS sync_scheduled_task_search_projection();
   DROP FUNCTION IF EXISTS sync_scheduled_title_search_projection();
   DROP FUNCTION IF EXISTS sync_scheduled_message_search_projection();
   DROP FUNCTION IF EXISTS sync_scheduled_session_search_projection();
   ```

Never mix the binary rollback with dropping structures: stop search traffic
first, then remove indexes/projections only if structurally required.