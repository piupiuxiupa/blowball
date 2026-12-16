# pgvector Migration Evaluation

- Run: `local-bm25-paradedb-replica-20261216`
- Mode: `live`
- Manifest: `616933dd6aa24c7cd412e20cf64f71cf5e631f0fbd2e1c8d0c862db1f4049ee0`
- Recommendation: `defer`

## Recommendation

postgres BM25 could not be verified on the declared read-replica topology

## Corpus

1033 sources, 1812 chunks, 16 queries across 4 owners (`synthetic`).

## Retrieval Paths

| Path | Recall@K | MRR | p95 ms | Exact recall | Semantic recall |
|---|---:|---:|---:|---:|---:|
| bm25 | 0.688 | 0.750 | 3.38 | 1.000 | 0.002 |
| bm25-hybrid | 0.875 | 0.750 | 4.89 | 1.000 | 0.601 |
| hybrid | 0.688 | 0.583 | 14.46 | 0.750 | 0.601 |
| keyword | 0.563 | 0.544 | 13.16 | 0.750 | 0.002 |
| vector | 0.562 | 0.365 | 1.51 | 0.750 | 0.600 |
| vector-exact | 0.562 | 0.365 | 2.19 | 0.750 | 0.600 |

## Retrieval Paths by Query Tier

| Path | Tier | Queries | Recall@K | MRR | p95 ms |
|---|---|---:|---:|---:|---:|
| bm25 | cjk | 1 | 1.000 | 1.000 | 3.38 |
| bm25 | code | 4 | 1.000 | 1.000 | 1.82 |
| bm25 | english | 1 | 1.000 | 1.000 | 1.53 |
| bm25 | exact | 4 | 1.000 | 1.000 | 2.69 |
| bm25 | long | 1 | 1.000 | 1.000 | 2.44 |
| bm25 | semantic | 5 | 0.002 | 0.200 | 1.61 |
| bm25-hybrid | cjk | 1 | 1.000 | 1.000 | 4.89 |
| bm25-hybrid | code | 4 | 1.000 | 0.625 | 2.97 |
| bm25-hybrid | english | 1 | 1.000 | 1.000 | 2.84 |
| bm25-hybrid | exact | 4 | 1.000 | 0.625 | 3.56 |
| bm25-hybrid | long | 1 | 1.000 | 1.000 | 3.71 |
| bm25-hybrid | semantic | 5 | 0.601 | 0.800 | 2.90 |
| hybrid | cjk | 1 | 0.000 | 0.000 | 12.74 |
| hybrid | code | 4 | 0.750 | 0.375 | 14.01 |
| hybrid | english | 1 | 1.000 | 0.333 | 14.46 |
| hybrid | exact | 4 | 0.750 | 0.625 | 12.38 |
| hybrid | long | 1 | 1.000 | 1.000 | 14.10 |
| hybrid | semantic | 5 | 0.601 | 0.800 | 10.00 |
| keyword | cjk | 1 | 1.000 | 0.200 | 11.24 |
| keyword | code | 4 | 0.750 | 0.750 | 12.77 |
| keyword | english | 1 | 1.000 | 0.500 | 13.16 |
| keyword | exact | 4 | 0.750 | 0.750 | 11.14 |
| keyword | long | 1 | 1.000 | 1.000 | 12.82 |
| keyword | semantic | 5 | 0.002 | 0.200 | 8.71 |
| vector | cjk | 1 | 0.000 | 0.000 | 1.51 |
| vector | code | 4 | 0.750 | 0.375 | 1.25 |
| vector | english | 1 | 0.000 | 0.000 | 1.31 |
| vector | exact | 4 | 0.750 | 0.333 | 1.24 |
| vector | long | 1 | 0.000 | 0.000 | 1.27 |
| vector | semantic | 5 | 0.600 | 0.600 | 1.46 |
| vector-exact | cjk | 1 | 0.000 | 0.000 | 2.19 |
| vector-exact | code | 4 | 0.750 | 0.375 | 1.24 |
| vector-exact | english | 1 | 0.000 | 0.000 | 1.09 |
| vector-exact | exact | 4 | 0.750 | 0.333 | 1.19 |
| vector-exact | long | 1 | 0.000 | 0.000 | 1.20 |
| vector-exact | semantic | 5 | 0.600 | 0.600 | 1.20 |

## Owner Filter Selectivity

| Owner | Sources | Queries | Recall@K | p95 ms |
|---|---:|---:|---:|---:|
| owner-000 | 1024 | 7 | 0.000 | 1.51 |
| owner-001 | 3 | 3 | 1.000 | 0.87 |
| owner-002 | 3 | 3 | 1.000 | 0.94 |
| owner-003 | 3 | 3 | 1.000 | 0.98 |

## Gates

| Gate | Status | Measured | Threshold | Detail |
|---|---|---|---|---|
| keyword-baseline | pass | 16 queries | all queries completed |  |
| retrieval-quality | unverified | vector recall=0.562 hybrid recall=0.688 | a declared real Embedding model | synthetic vectors validate mechanism only, not production semantic quality |
| owner-isolation | pass | 6 paths | owner predicate in every database query |  |
| index-support | pass | build=0.14s rebuild=0.13s bytes=942080 | index created and rebuilt |  |
| ann-query-plan | unverified | 0/16 queries used idx_embeddings_ann | at least one representative query uses the ANN index | planner selected no verified ANN access path |
| ann-recall | unverified |  | planner-selected ANN results | ANN index was not selected, so recall against exact search was not measured |
| latency | pass | p95=1.51ms | <=250.00ms |  |
| index-size | pass | 942080 bytes | <=536870912 bytes |  |
| lifecycle-integrity | pass | duplicate write collapsed, model versions isolated, replacement and delete propagated |  |  |
| oltp-regression | pass | baseline_p95=0.91ms mixed_p95=1.31ms regression=44.18% vector_queries=2607 | regression<=200.00% | baseline_rows/s=3264.3; mixed_rows/s=2012.5; vector_p95=1.94ms; baseline_wal_bytes=1553624; mixed_wal_bytes=962192; blocks_read_delta=24 deadlocks_delta=0; replica_used=true; max_replica_lag_bytes=232 samples=40 |
| backup-restore | unverified |  | target rpo/rto and restore query | ops evidence was not supplied |
| extension-lifecycle | unverified |  | installed version and upgrade path | ops evidence was not supplied |
| fault-tolerance | unverified |  | failover verification | ops evidence was not supplied |
| replica-routing | pass | 2607 vector queries on replica | writes on primary; vector reads on replica |  |
| replica-lag | pass | max=232 bytes over 40 samples | <=4194304 bytes |  |
| bm25-index | pass | build=0.20s rebuild=0.03s bytes=3170304 | BM25 index created, rebuilt, and used | BM25 index created, rebuilt, and selected by the query plan |
| bm25-lifecycle | pass | replacement and delete updated the BM25 index | replacement and delete reflected in the BM25 index |  |
| bm25-quality | pass | bm25=0.688 bm25_hybrid=0.875 mysql_ngram=0.563 | bm25>=0.600 bm25_hybrid>=0.700 |  |
| bm25-latency | pass | p95=3.38ms | <=250.00ms |  |
| bm25-replica-routing | fail | 16 BM25 queries | BM25 reads on a verified recovery replica | read BM25 replica during catch-up: EOF |

## Limitations

- retrieval latency statistics exclude one untimed warm-up query per path
- MySQL baseline version differs from the production MySQL 8.0 lineage; interpret FULLTEXT behavior accordingly
- planner selected the ANN index for 0/16 representative queries
- BM25 read-replica route was not usable: read BM25 replica during catch-up: EOF

## Residual Risks

- synthetic corpus may not represent production query and document distributions
- synthetic vectors validate database mechanics but not production semantic quality
- async read replicas can briefly expose deleted or stale vector results after the measured lag
- evaluation results apply only to the recorded data scale, workload, versions, and target topology

## Evidence Files

- `query-plan.json`: pgvector EXPLAIN (ANALYZE, BUFFERS) (`sha256:e1b648a05d5ca719011f15c20b31876f51db67e6003dd47c9fa0891b5310e9b3`)
- `workload.json`: OLTP and vector mixed-load measurements (`sha256:38fa0b87648f47c8d83beebd4df9fbd5eb576365e7363ba59cec66b2a3a0dac3`)
- `bm25.json`: BM25 pg_search/0.26.5 index, plan, and replica measurements (`sha256:e7d5ad823128f421b7965454d792c611fa0f7c1512271a5c1bce0539bbbaf491`)

