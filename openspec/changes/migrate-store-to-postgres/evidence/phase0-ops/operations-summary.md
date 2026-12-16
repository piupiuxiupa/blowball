# Phase 0 operational evidence

Environment for these runs: Linux containers on the local development host
(Docker, arm64) using the repository-pinned images from
`deploy/postgres/VERSIONS.md` and MySQL 8.0.46. All PostgreSQL runs used the
full 1,000,000-message / 20,000-session synthetic data set from
`scripts/search-eval`.

## Extension/query selection (tasks 2.3-2.4)

| Run | Candidate / extension | Warm p50 | Warm p95 | Warm p99 | Cold first query | Result |
| --- | --- | --- | --- | --- | --- | --- |
| `projection-pg_search` | projection / pg_search 0.26.5 | 14.3–37.9 ms | 14.6–38.6 ms | 15.4–38.6 ms | 159–469 ms (all < 1 s) | **selected** |
| `user_id-pg_search` | messages.user_id / pg_search 0.26.5 | 57.2–409 ms | 75.4–845 ms | 75.4–845 ms | not run (warm target failed) | rejected |
| `projection-pg_textsearch` | projection / pg_textsearch 1.6.1 + zhparser 2.3 | 18.5–3840 ms | 18.5–3840 ms | 18.5–3840 ms | not run (warm target failed) | rejected |

Targets: warm p95 <= 50 ms, warm p99 <= 200 ms, cold first query <= 1 s.
`pg_search` + projection passed every query (including the largest user with
`common` and `季度报告`) with a large margin; `pg_search` + `messages.user_id`
failed because aggregate scanning the wide partial BM25 index took ~360 ms per
query; `pg_textsearch` failed because the natural store query cannot push the
owner predicate into its single-column BM25 index (plan: sequential/owner scan
plus `bm25_text_bm25query_score` filter; 240,000 rows removed by filter on the
largest-user query, 3.35 s / 3.84 s).

Index/build/write metrics:

- projection + pg_search: index build 6.34 s, index size 110.4 MiB, writes
  19,607 rows/s -> 15,152 rows/s.
- user_id + pg_search: index build 9.46 s, index size 109.8 MiB, writes
  15,385 rows/s -> 17,241 rows/s.
- projection + pg_textsearch: index build 41.27 s, index size 294.4 MiB, writes
  10,870 rows/s -> 7,813 rows/s.

Raw files: `evidence/phase0/projection-pg_search/`,
`evidence/phase0/user_id-pg_search/`, `evidence/phase0/projection-pg_textsearch/`
(all include `metrics.tsv`, `warm_results.tsv` and `EXPLAIN (ANALYZE, BUFFERS)`
plans; projection-pg_search also has `cold_results.tsv`).

## MySQL 8.0 baseline timeout reproduction (task 3.4)

`evidence/phase0/mysql/` contains the 1,000,000-message MySQL 8.0.46 run. Warm
p50 was 1.66 s / 5.08 s / 7.86 s / 4.86 s / 2.35 s / 6.16 s for the six queries
and cold first queries were 2.56 s / 5.68 s / 8.43 s / 5.15 s / 2.52 s / 8.10 s;
`english`, `code`, `common` and `common_big` exceeded the 5-second deadline.
The `EXPLAIN ANALYZE` plan (`plans/warm_cjk.txt`) shows the full-text index
matching 345,911 rows across all users before the sessions owner filter (311,320
rows fed into the owner lookup), confirming the "match whole corpus first, then
filter by owner" I/O inference.

## Backup / restore (task 3.1)

- Logical: `pg_dump -Fc` of the full projection-pg_search database took 3.83 s
  (93,069,798 bytes); `pg_restore --no-owner` into a fresh host-mounted
  PostgreSQL 17.12 cluster took 24.91 s. Row counts matched exactly:
  `messages=1002000`, `sessions=20000`, `titles=20000`,
  `message_search_projection=902000`. The restored database answered the
  two-statement search query (21 rows, 16 ms server time).
- Physical: `pg_basebackup -Ft -z -X stream -c fast` took 11.0 s (219,582,464
  bytes); extracting into a fresh host-mounted PGDATA and starting PostgreSQL
  until the same search query succeeded took 1.58 s; counts matched exactly.
- RPO/RTO: with writes stopped for the migration window, RPO = 0 for both; RTO
  was 24.9 s logical restore (excluding cluster start) and 1.58 s physical
  restore start-to-search. Full logs: `evidence/phase0-ops/logical-backup-restore.txt`
  and `physical-backup-restore.txt`.

## Extension install / upgrade (task 3.2)

Logs: `evidence/phase0-ops/extension-install-upgrade-*.txt`.

- pg_search image: `CREATE EXTENSION vector` 88 ms, fresh pg_search 0.26.5
  110 ms; upgrade 0.26.4 -> 0.26.5 via `ALTER EXTENSION pg_search UPDATE TO
  '0.26.5'` 67 ms (`pg_search--0.26.4.sql` extracted from the official 0.26.4
  package for the test); citext create 74 ms; jieba tokenizer present.
- pg_textsearch image: pg_textsearch 0.4.0 -> 1.6.1 via `ALTER EXTENSION UPDATE`
  65 ms; fresh zhparser 2.3 67 ms; **zhparser 2.2 -> 2.3 has no ALTER EXTENSION
  UPDATE path** (`ERROR: extension "zhparser" has no update path from version
  "2.2" to version "2.3"`); upgrade procedure must drop/recreate the parser and
  text-search configuration, so the selected pg_search image avoids this
  operational gap.
- Version summary matches `deploy/postgres/VERSIONS.md`.

## Streaming replica and failover (task 3.3)

Log: `evidence/phase0-ops/streaming-replica-pg-search.txt`.

- Primary with pg_search index replicated to a streaming standby succeeded;
  the standby reached recovery and accepted connections.
- On the standby, **pg_search Community 0.26.5 rejects reads**: both `SELECT
  count(*) FROM msg` and the BM25 search query failed with "Serving reads from a
  standby requires write-ahead log (WAL) integration, which is supported on
  ParadeDB Enterprise, not ParadeDB Community". This is recorded as the
  confirmed single-node limitation for the selected extension.
- `SELECT pg_promote()` promoted the standby (`pg_is_in_recovery()=f`), and a
  post-failover insert + `SELECT count(*)` succeeded (5,001 rows).