# Session content search — migration / rollout / rollback

## Contract

`GET /api/v1/sessions/search?q=...&limit=20&cursor=...` is registered only in the
authenticated api partition. `q` is trimmed and must contain 2–100 runes;
`limit` is 1–100 (default 20). The response is `{sessions, limit, next_cursor}`.
There is deliberately no exact count or second count query. `next_cursor` is
always present and is `""` on the last page.

The search covers only live ordinary sessions owned by the authenticated user,
and only complete user rows plus root Confucius assistant body/final rows. It
excludes sub-agents, reasoning, tool payloads, lifecycle events, scheduled tables
and deletion archives. Each session contributes its latest matching row by
`(msg_time DESC, id DESC)`; results use `(update_time DESC, session_id DESC)` and
an opaque, query-bound keyset cursor. Snippets are rune-safe plain text, at most
240 runes, with no server-generated HTML highlighting.

This is MySQL ngram FULLTEXT keyword search, **not** arbitrary substring, pinyin,
fuzzy or semantic search. Natural-language mode treats quotes and other boolean
operators as input data; clients cannot select boolean-mode SQL.

## Apply migration 036

Fresh MySQL 8.0 volumes execute `036_session_content_search.sql` through the
initdb mount automatically. Existing databases must apply it manually before
publishing the new route:

```bash
mysql -h <host> -u <user> -p <database> < migrations/mysql/036_session_content_search.sql
# PostgreSQL: 先应用 040 基线，再应用 041 检索投影 + pg_search BM25 索引
psql -h <host> -U <user> -d <database> -v ON_ERROR_STOP=1 -f migrations/postgres/040_baseline.sql
psql -h <host> -U <user> -d <database> -v ON_ERROR_STOP=1 -f migrations/postgres/041_message_search_projection.sql
```

The migration creates `idx_messages_content_ngram` directly on
`messages.content`; existing rows are indexed by MySQL and require no copy or
backfill. The FULLTEXT index also covers non-searchable rows, so evaluate its
write amplification, disk use, DDL duration, locking and replication lag on a
representative backup/replica before production rollout. The migration does not
claim `LOCK=NONE`.

## Performance gate

Before release, seed representative multi-user data and run the actual result
query with `EXPLAIN ANALYZE`. Record the MySQL version, row/session counts,
FULLTEXT access path, owner filtering, actual rows examined, temporary table /
filesort behavior and elapsed time. Include Chinese, English, common-token and
special-operator queries, plus exclusion and cross-user checks. A unit fake or
SQL-text test is not performance evidence. Adjust the derived table/CTE/join
order only when measurements support it, then rerun the same matrix.

The API applies a fixed five-second database context deadline. Deadline or
cancellation maps to 503 `SEARCH_UNAVAILABLE`; other storage failures use the
uniform 500 envelope. Search never reads the Redis message cache and uses one
result SQL statement rather than per-session title/snippet queries.

### Recorded local MySQL 8.0 baseline — 2026-12-03

The opt-in `TestSessionContentSearch_PerformanceMySQL` ran against MySQL
**8.0.46** with 10 users, 1,000 sessions and 20,000 messages. Chinese, English,
common-token and natural-language special-operator searches passed, including
owner isolation and `limit+1` cursors. The fresh-volume migration, pre-existing
row visibility and DROP INDEX rollback were also exercised separately.

| Query | FULLTEXT rows | Rows after scope/owner/window stages | Returned | Actual elapsed |
| --- | ---: | --- | ---: | ---: |
| `季度报告` | 2,150 | 150 scoped; 15 owner matches; 15 representatives | 10 | 2.73–2.75ms |
| `quarterly report` | 4,000 | 2,000 scoped; 200 owner matches; 200 representatives | 21 | 7.19–7.23ms |
| `common` | 3,000 | 1,000 scoped; 100 owner matches; 100 representatives | 21 | 4.86–4.89ms |

All three plans used `idx_messages_content_ngram`, owner filtering through the
sessions primary-key join, and titles only for the limited outer rows. MySQL used
a temporary table plus window and result sorts for representative selection and
stable ordering; `limit+1` does not eliminate the matching/window cost. The full
`EXPLAIN ANALYZE` output is saved in
`docs/session-content-search-mysql8-plan.txt`. This is a local baseline, not a
substitute for the production-scale DDL and latency gate above.

## Rollback

1. Remove search traffic and roll back the frontend/apiserver code first. Old
   code does not use the index.
2. Keep the index during ordinary code rollback; this is non-destructive and
   leaves message history unchanged.
3. Only after confirming that no new search binary is running, optionally drop
   the index during a low-traffic window:

```sql
ALTER TABLE `messages` DROP INDEX `idx_messages_content_ngram`;
```

Do not drop the index before stopping search traffic: the new query requires it
for its bounded full-text access path.
