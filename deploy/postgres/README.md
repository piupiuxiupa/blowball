# PostgreSQL deployment images

Deployment uses the upstream ParadeDB image `paradedb/paradedb:0.28.2-pg17`
(PostgreSQL 17.12 + `pg_search` 0.28.2 + `pgvector` 0.8.7 + `citext` 1.6).

The two Dockerfiles in this directory are the phase 0 evaluation images kept
for reproducing the extension comparison:

- `deploy/postgres/Dockerfile` — PostgreSQL 17 + `pg_textsearch` 1.6.1 +
  `zhparser` 2.3 + SCWS 1.2.3 + `citext`. The candidate image evaluated in
  phase 0 (not adopted).
- `deploy/postgres/Dockerfile.pg_search` — PostgreSQL 17 + ParadeDB
  `pg_search` 0.26.5 + `pgvector` 0.8.6 + `citext`. The pg_search control image
  used for the phase 0 extension comparison.

Pinned versions and SHA-256 checksums are recorded in
[`VERSIONS.md`](VERSIONS.md).

## Build

```bash
docker build -f deploy/postgres/Dockerfile -t blowball-postgres:pg17-pg-textsearch-1.6.1 .
docker build -f deploy/postgres/Dockerfile.pg_search -t blowball-postgres:pg17-pg-search-0.26.5 .
```

## Key settings

- `shared_preload_libraries` is set in the image's
  `postgresql.conf.sample` (`pg_textsearch` or `pg_search`), so fresh data
  directories inherit it automatically.
- Extensions are **not** created automatically. The application migration
  track creates them:
  - pg_textsearch image: `CREATE EXTENSION pg_textsearch;`,
    `CREATE EXTENSION zhparser;` and the `public.chinese` text search
    configuration.
  - pg_search image: `CREATE EXTENSION vector; CREATE EXTENSION pg_search;`
    (or `CREATE EXTENSION pg_search CASCADE;`).
- `citext` comes from the official image's `postgresql-17` package.

## Health check

Use `pg_isready -U "$POSTGRES_USER" -d "$POSTGRES_DB"` (the compose service in
`deploy/compose/all-in-one.yaml` uses the same probe). The PostgreSQL server
accepts connections only after extension preloading has succeeded; a failed
preload causes the container to exit during startup.