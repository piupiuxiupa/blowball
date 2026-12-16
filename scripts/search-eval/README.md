# Phase 0 search evaluation scripts

These scripts are the stage 0 decision gate for `migrate-store-to-postgres`.
They deliberately do not reuse `tools/pgvectoreval` (that tool lives in an
unmerged worktree and targets chunk-level vector evaluation).

## Layout

- `postgres/`
  - `schema.sql` — sessions / titles / messages matching the store's relevant columns
  - `schema_projection.sql` — candidate A: trigger-maintained projection table
  - `schema_user_id.sql`, `populate_user_id.sql` — candidate B: `messages.user_id`
    and its partial owner index
  - `setup_pg_search.sql`, `setup_pg_textsearch.sql` — extension + zhparser setup
  - `indexes_<candidate>_<extension>.sql` — BM25 index DDL (recorded build time)
  - `search_<candidate>_<extension>.sql` — store-equivalent query with session
    dedup, `(update_time DESC, session_id DESC)` order and keyset cursor
  - `seed.sql` — deterministic million-scale, skewed data set (seed 20261216)
  - `write_bench_*.sql` — message write throughput probe with/without BM25 index
  - `run.sh` — schema/seed/index/timing driver; records warm p50/p95/p99,
    cold first-query latency, `EXPLAIN (ANALYZE, BUFFERS)`, index build time,
    index size and write throughput
- `mysql/`
  - `schema.sql`, `seed.sql` — same distribution generated for MySQL 8.0
  - `indexes.sql` — existing `idx_messages_content_ngram` ngram FULLTEXT index
  - `search.sql` — the current store query SQL shape (parameterized via user vars)
  - `run.sh` — same warm/cold timing and `EXPLAIN ANALYZE` capture

## Data distribution

Fixed and identical across both databases:

- 1,000,000 messages across 20,000 sessions (50 messages per session).
- User 1 owns 40% of sessions/messages (8,000 sessions); users 2–6 own
  15%, 10%, 8%, 5% and 4%; users 7–100 share the remaining 8%.
- Every 10th message in a session is non-searchable (tool payload, reasoning,
  lifecycle marker, or sub-agent output containing `run_id`/`agent_instance_id`).
- Query set (`queries.tsv`): Chinese (`季度报告`), English (`quarterly report`),
  code identifier (`SearchSessionContent`), common word (`common`), and the two
  stress queries for the largest user (`季度报告` and `common`).
- Deterministic ids: largest user
  `10000000-0000-0000-0000-000000000001`, small user
  `10000000-0000-0000-0000-000000000021`.

`MESSAGES` can be reduced (divisible by 50 is best) for smoke tests; the script
refuses values above 1,000,000.

## PostgreSQL usage

On the target Linux server (psql available, extension images deployed), run
from the repository root with the server reachable:

```bash
PGHOST=127.0.0.1 PGPORT=5432 PGUSER=postgres PGPASSWORD=... PGDATABASE=search_eval \
CANDIDATE=projection EXTENSION=pg_search \
COLD_RESET_CMD='sudo systemctl restart postgresql && sync && echo 3 | sudo tee /proc/sys/vm/drop_caches >/dev/null' \
scripts/search-eval/postgres/run.sh
```

Run the matrix of both candidates (`projection`, `user_id`) and both extensions
(`pg_textsearch`, `pg_search`). The pg_textsearch image must start PostgreSQL
with `shared_preload_libraries=pg_textsearch`.

Cold cache follows the change design: PostgreSQL restart plus cleared OS page
cache. `COLD_RESET_CMD` is executed before every cold query, so each measured
value is the true first query after a cold reset. Set `RUN_COLD=0` to run only
warm measurements.

Inside a container (e.g. a disposable local Linux container), mount the repo and
run the same script inside the database container; pass `RUN_COLD=0` and perform
cold resets from the host wrapper if the container cannot restart itself.

## MySQL usage

```bash
MYSQL_HOST=127.0.0.1 MYSQL_PORT=3306 MYSQL_USER=root MYSQL_PASSWORD=... MYSQL_DATABASE=search_eval \
COLD_RESET_CMD='sudo systemctl restart mysql && sync && echo 3 | sudo tee /proc/sys/vm/drop_caches >/dev/null' \
scripts/search-eval/mysql/run.sh
```

The MySQL script reproduces the current ngram query from
`pkg/store/mysql/session_search.go`; `EXPLAIN ANALYZE` and warm/cold latency are
saved under `out/mysql/` (by default `scripts/search-eval/out/mysql/`).

## Outputs

`OUTPUT_DIR` defaults to `scripts/search-eval/out/postgres-<extension>-<candidate>`
or `scripts/search-eval/out/mysql`:

- `metrics.tsv` — versions, counts, index build seconds, index bytes, write throughput
- `warm_results.tsv` — p50 / p95 / p99 execution milliseconds per query
- `cold_results.tsv` — first-query execution and client milliseconds per cold reset
- `plans/warm_<query>.txt`, `plans/cold_<query>.txt` — `EXPLAIN ANALYZE` output
- `index_build.log`, `tmp/` — raw logs and generated SQL