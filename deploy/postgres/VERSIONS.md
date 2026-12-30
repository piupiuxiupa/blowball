# PostgreSQL image versions

Recorded 2026-12-16 for `migrate-store-to-postgres` phase 0. The Dockerfiles pin
every external download with a SHA-256 checksum; update this file with the
Dockerfiles when any version changes.

These images are evaluation records. Actual deployment uses the upstream
ParadeDB image `paradedb/paradedb:0.28.2-pg17` (PostgreSQL 17.12 + `pg_search`
0.28.2 + `pgvector` 0.8.7 + `citext` 1.6).

## Base

| Component | Version | Notes |
| --- | --- | --- |
| Base image | `postgres:17` (multi-arch index `sha256:2c8b5bd9fc09bfde001dd6a6f7cd19294a20be098d555b64c945a1de8a233a49`) | official `postgres:17`, Debian 13 (trixie) |
| PostgreSQL server | `17.12-1.pgdg13+1` | `SELECT version()` observed in both built images |
| `citext` | `1.6` | shipped by Debian `postgresql-17`; no extra package |
| `plpgsql` | `1.0` | built-in |

## `deploy/postgres/Dockerfile` (pg_textsearch candidate)

Image tag built locally: `blowball-postgres:pg17-pg-textsearch-1.6.1`
(`sha256:af4d605d79848c354f482517ed5d54d0121f73f2c694f0f5696d5853ce7bfb85`,
linux/arm64).

| Component | Version | Pinned artifact SHA-256 |
| --- | --- | --- |
| `pg_textsearch` | `1.6.1` | amd64 zip `d94b3efa913381ef62f6ac49ee7d89d672794275a94e817cf0d1bc8bb30c33e0`; arm64 zip `8669cb8ef590664dea17b9628f248fa4115093b3c8b784a0fd2c032c492021df` |
| `zhparser` | `2.3` | source tarball `96fe19f1b72c922eab19ecfc305384381562ff840da4d3b77452e21fefe8f0d2` |
| SCWS (zhparser dependency) | `1.2.3` | source tarball `60d50ac3dc42cff3c0b16cb1cfee47d8cb8c8baa142a58bc62854477b81f1af5` |
| `shared_preload_libraries` | `pg_textsearch` | set in `postgresql.conf.sample` at image build |

Observed extension rows:

```
citext        1.6
pg_textsearch 1.6.1
plpgsql       1.0
zhparser      2.3
```

## `deploy/postgres/Dockerfile.pg_search` (control candidate)

Image tag built locally: `blowball-postgres:pg17-pg-search-0.26.5`
(`sha256:f0b00c85266045ce52f7fbf589e6ae5dc643ce9711ab66d5a814f7eac7dbcd81`,
linux/arm64).

| Component | Version | Pinned artifact SHA-256 |
| --- | --- | --- |
| `pg_search` | `0.26.5` (ParadeDB) | amd64 deb `7eda511ed068ebe8e0ea05ff502f4c7793dd6a7417eeede71cc5f5fe71bc3eb3`; arm64 deb `d5be9d55eea949b571b3bf41a877eb3895264a1e6ebb444740e33fe6f476e33e` |
| `pgvector` | `0.8.6` | source tarball `10bf9938906e5d643bbc4a7eea104b6f57ba4898e5b76b20e60484ea1d5a7f8f`; built with `OPTFLAGS=""` for portability |
| `libopenblas0` | `0.3.29+ds-3` | installed from Debian trixie as a pg_search dependency |
| `shared_preload_libraries` | `pg_search` | set in `postgresql.conf.sample` at image build |

Observed extension rows:

```
citext    1.6
pg_search 0.26.5
plpgsql   1.0
vector    0.8.6
```

`pg_search` declares `requires = 'vector'`; install it with
`CREATE EXTENSION vector;` followed by `CREATE EXTENSION pg_search;` (or use
`CREATE EXTENSION pg_search CASCADE`).

## Build commands

```bash
docker build -f deploy/postgres/Dockerfile -t blowball-postgres:pg17-pg-textsearch-1.6.1 .
docker build -f deploy/postgres/Dockerfile.pg_search -t blowball-postgres:pg17-pg-search-0.26.5 .
```

Both Dockerfiles support `linux/amd64` and `linux/arm64`. On the target Linux
server build them natively so the target and local environments run the same
pinned versions.