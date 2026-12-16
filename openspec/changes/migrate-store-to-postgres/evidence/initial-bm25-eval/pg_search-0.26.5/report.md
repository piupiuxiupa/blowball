# pgvector Migration Evaluation

- Run: `local-bm25-paradedb-20261216`
- Mode: `live`
- Manifest: `8d5b5fc4994d056fdd2e85a02c50b63aa787ea70ddb9aacdefcd0d4d0241232e`
- Recommendation: `defer`

## Recommendation

required evidence is missing or unverified: retrieval-quality, ann-query-plan, ann-recall, backup-restore, extension-lifecycle, fault-tolerance

## Corpus

1033 sources, 1812 chunks, 16 queries across 4 owners (`synthetic`).

## Retrieval Paths

| Path | Recall@K | MRR | p95 ms | Exact recall | Semantic recall |
|---|---:|---:|---:|---:|---:|
| bm25 | 0.688 | 0.750 | 3.46 | 1.000 | 0.002 |
| bm25-hybrid | 0.875 | 0.750 | 4.93 | 1.000 | 0.601 |
| hybrid | 0.688 | 0.583 | 14.14 | 0.750 | 0.601 |
| keyword | 0.563 | 0.544 | 12.72 | 0.750 | 0.002 |
| vector | 0.562 | 0.365 | 1.48 | 0.750 | 0.600 |
| vector-exact | 0.562 | 0.365 | 1.94 | 0.750 | 0.600 |

## Retrieval Paths by Query Tier

| Path | Tier | Queries | Recall@K | MRR | p95 ms |
|---|---|---:|---:|---:|---:|
| bm25 | cjk | 1 | 1.000 | 1.000 | 3.46 |
| bm25 | code | 4 | 1.000 | 1.000 | 2.19 |
| bm25 | english | 1 | 1.000 | 1.000 | 1.37 |
| bm25 | exact | 4 | 1.000 | 1.000 | 1.35 |
| bm25 | long | 1 | 1.000 | 1.000 | 1.92 |
| bm25 | semantic | 5 | 0.002 | 0.200 | 1.37 |
| bm25-hybrid | cjk | 1 | 1.000 | 1.000 | 4.93 |
| bm25-hybrid | code | 4 | 1.000 | 0.625 | 3.05 |
| bm25-hybrid | english | 1 | 1.000 | 1.000 | 2.79 |
| bm25-hybrid | exact | 4 | 1.000 | 0.625 | 2.49 |
| bm25-hybrid | long | 1 | 1.000 | 1.000 | 3.07 |
| bm25-hybrid | semantic | 5 | 0.601 | 0.800 | 2.65 |
| hybrid | cjk | 1 | 0.000 | 0.000 | 12.73 |
| hybrid | code | 4 | 0.750 | 0.375 | 13.72 |
| hybrid | english | 1 | 1.000 | 0.333 | 14.14 |
| hybrid | exact | 4 | 0.750 | 0.625 | 11.55 |
| hybrid | long | 1 | 1.000 | 1.000 | 13.54 |
| hybrid | semantic | 5 | 0.601 | 0.800 | 9.63 |
| keyword | cjk | 1 | 1.000 | 0.200 | 11.25 |
| keyword | code | 4 | 0.750 | 0.750 | 12.43 |
| keyword | english | 1 | 1.000 | 0.500 | 12.72 |
| keyword | exact | 4 | 0.750 | 0.750 | 10.36 |
| keyword | long | 1 | 1.000 | 1.000 | 12.39 |
| keyword | semantic | 5 | 0.002 | 0.200 | 8.35 |
| vector | cjk | 1 | 0.000 | 0.000 | 1.48 |
| vector | code | 4 | 0.750 | 0.375 | 1.29 |
| vector | english | 1 | 0.000 | 0.000 | 1.41 |
| vector | exact | 4 | 0.750 | 0.333 | 1.19 |
| vector | long | 1 | 0.000 | 0.000 | 1.15 |
| vector | semantic | 5 | 0.600 | 0.600 | 1.28 |
| vector-exact | cjk | 1 | 0.000 | 0.000 | 1.94 |
| vector-exact | code | 4 | 0.750 | 0.375 | 1.12 |
| vector-exact | english | 1 | 0.000 | 0.000 | 1.12 |
| vector-exact | exact | 4 | 0.750 | 0.333 | 1.01 |
| vector-exact | long | 1 | 0.000 | 0.000 | 1.05 |
| vector-exact | semantic | 5 | 0.600 | 0.600 | 1.12 |

## Owner Filter Selectivity

| Owner | Sources | Queries | Recall@K | p95 ms |
|---|---:|---:|---:|---:|
| owner-000 | 1024 | 7 | 0.000 | 1.48 |
| owner-001 | 3 | 3 | 1.000 | 0.77 |
| owner-002 | 3 | 3 | 1.000 | 0.86 |
| owner-003 | 3 | 3 | 1.000 | 0.93 |

## Gates

| Gate | Status | Measured | Threshold | Detail |
|---|---|---|---|---|
| keyword-baseline | pass | 16 queries | all queries completed |  |
| retrieval-quality | unverified | vector recall=0.562 hybrid recall=0.688 | a declared real Embedding model | synthetic vectors validate mechanism only, not production semantic quality |
| owner-isolation | pass | 6 paths | owner predicate in every database query |  |
| index-support | pass | build=0.14s rebuild=0.14s bytes=942080 | index created and rebuilt |  |
| ann-query-plan | unverified | 0/16 queries used idx_embeddings_ann | at least one representative query uses the ANN index | planner selected no verified ANN access path |
| ann-recall | unverified |  | planner-selected ANN results | ANN index was not selected, so recall against exact search was not measured |
| latency | pass | p95=1.48ms | <=250.00ms |  |
| index-size | pass | 942080 bytes | <=536870912 bytes |  |
| lifecycle-integrity | pass | duplicate write collapsed, model versions isolated, replacement and delete propagated |  |  |
| oltp-regression | pass | baseline_p95=0.60ms mixed_p95=1.11ms regression=85.23% vector_queries=2882 | regression<=200.00% | baseline_rows/s=4163.0; mixed_rows/s=2356.1; vector_p95=1.72ms; baseline_wal_bytes=1981552; mixed_wal_bytes=1121920; blocks_read_delta=1 deadlocks_delta=0 |
| backup-restore | unverified |  | target rpo/rto and restore query | ops evidence was not supplied |
| extension-lifecycle | unverified |  | installed version and upgrade path | ops evidence was not supplied |
| fault-tolerance | unverified |  | failover verification | ops evidence was not supplied |
| bm25-index | pass | build=0.21s rebuild=0.02s bytes=3170304 | BM25 index created, rebuilt, and used | BM25 index created, rebuilt, and selected by the query plan |
| bm25-lifecycle | pass | replacement and delete updated the BM25 index | replacement and delete reflected in the BM25 index |  |
| bm25-quality | pass | bm25=0.688 bm25_hybrid=0.875 mysql_ngram=0.563 | bm25>=0.600 bm25_hybrid>=0.700 |  |
| bm25-latency | pass | p95=3.46ms | <=250.00ms |  |

## Limitations

- retrieval latency statistics exclude one untimed warm-up query per path
- MySQL baseline version differs from the production MySQL 8.0 lineage; interpret FULLTEXT behavior accordingly
- planner selected the ANN index for 0/16 representative queries

## Residual Risks

- synthetic corpus may not represent production query and document distributions
- synthetic vectors validate database mechanics but not production semantic quality
- evaluation results apply only to the recorded data scale, workload, versions, and target topology

## Evidence Files

- `query-plan.json`: pgvector EXPLAIN (ANALYZE, BUFFERS) (`sha256:177b769e5465a6ee0658f9b263a22c3acb33c3e9d83a8b47e66c05b6509ca962`)
- `workload.json`: OLTP and vector mixed-load measurements (`sha256:b02e89c76d4d095b151eccd61e736cbdd92217c2630c187d2b6e08360c53ba10`)
- `bm25.json`: BM25 pg_search/0.26.5 index, plan, and replica measurements (`sha256:1b76be29e42c41344cd8fad3dd32cab69dadf7299b18dc740950672f253a469b`)

