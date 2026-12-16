# pgvector Migration Evaluation

- Run: `local-bm25-textsearch-zh-20261216`
- Mode: `live`
- Manifest: `b2eb870eedaaea8e8d92ffd3af9378a9919be4e642687162c76b89501f0dee87`
- Recommendation: `defer`

## Recommendation

required evidence is missing or unverified: retrieval-quality, ann-query-plan, ann-recall, backup-restore, extension-lifecycle, fault-tolerance

## Corpus

1033 sources, 1812 chunks, 16 queries across 4 owners (`synthetic`).

## Retrieval Paths

| Path | Recall@K | MRR | p95 ms | Exact recall | Semantic recall |
|---|---:|---:|---:|---:|---:|
| bm25 | 0.688 | 0.750 | 16.25 | 1.000 | 0.002 |
| bm25-hybrid | 0.875 | 0.938 | 17.31 | 1.000 | 0.601 |
| hybrid | 0.688 | 0.583 | 13.95 | 0.750 | 0.601 |
| keyword | 0.563 | 0.544 | 12.80 | 0.750 | 0.002 |
| vector | 0.562 | 0.365 | 1.27 | 0.750 | 0.600 |
| vector-exact | 0.562 | 0.365 | 1.37 | 0.750 | 0.600 |

## Retrieval Paths by Query Tier

| Path | Tier | Queries | Recall@K | MRR | p95 ms |
|---|---|---:|---:|---:|---:|
| bm25 | cjk | 1 | 1.000 | 1.000 | 16.08 |
| bm25 | code | 4 | 1.000 | 1.000 | 14.19 |
| bm25 | english | 1 | 1.000 | 1.000 | 15.35 |
| bm25 | exact | 4 | 1.000 | 1.000 | 13.39 |
| bm25 | long | 1 | 1.000 | 1.000 | 14.22 |
| bm25 | semantic | 5 | 0.002 | 0.200 | 16.25 |
| bm25-hybrid | cjk | 1 | 1.000 | 1.000 | 17.30 |
| bm25-hybrid | code | 4 | 1.000 | 1.000 | 15.46 |
| bm25-hybrid | english | 1 | 1.000 | 1.000 | 16.49 |
| bm25-hybrid | exact | 4 | 1.000 | 1.000 | 14.54 |
| bm25-hybrid | long | 1 | 1.000 | 1.000 | 15.30 |
| bm25-hybrid | semantic | 5 | 0.601 | 0.800 | 17.31 |
| hybrid | cjk | 1 | 0.000 | 0.000 | 12.34 |
| hybrid | code | 4 | 0.750 | 0.375 | 13.76 |
| hybrid | english | 1 | 1.000 | 0.333 | 13.95 |
| hybrid | exact | 4 | 0.750 | 0.625 | 11.13 |
| hybrid | long | 1 | 1.000 | 1.000 | 13.50 |
| hybrid | semantic | 5 | 0.601 | 0.800 | 9.49 |
| keyword | cjk | 1 | 1.000 | 0.200 | 11.12 |
| keyword | code | 4 | 0.750 | 0.750 | 12.50 |
| keyword | english | 1 | 1.000 | 0.500 | 12.80 |
| keyword | exact | 4 | 0.750 | 0.750 | 9.98 |
| keyword | long | 1 | 1.000 | 1.000 | 12.41 |
| keyword | semantic | 5 | 0.002 | 0.200 | 8.37 |
| vector | cjk | 1 | 0.000 | 0.000 | 1.22 |
| vector | code | 4 | 0.750 | 0.375 | 1.27 |
| vector | english | 1 | 0.000 | 0.000 | 1.15 |
| vector | exact | 4 | 0.750 | 0.333 | 1.15 |
| vector | long | 1 | 0.000 | 0.000 | 1.08 |
| vector | semantic | 5 | 0.600 | 0.600 | 1.12 |
| vector-exact | cjk | 1 | 0.000 | 0.000 | 1.37 |
| vector-exact | code | 4 | 0.750 | 0.375 | 1.03 |
| vector-exact | english | 1 | 0.000 | 0.000 | 0.98 |
| vector-exact | exact | 4 | 0.750 | 0.333 | 0.98 |
| vector-exact | long | 1 | 0.000 | 0.000 | 0.95 |
| vector-exact | semantic | 5 | 0.600 | 0.600 | 1.09 |

## Owner Filter Selectivity

| Owner | Sources | Queries | Recall@K | p95 ms |
|---|---:|---:|---:|---:|
| owner-000 | 1024 | 7 | 0.000 | 1.27 |
| owner-001 | 3 | 3 | 1.000 | 0.72 |
| owner-002 | 3 | 3 | 1.000 | 0.92 |
| owner-003 | 3 | 3 | 1.000 | 0.98 |

## Gates

| Gate | Status | Measured | Threshold | Detail |
|---|---|---|---|---|
| keyword-baseline | pass | 16 queries | all queries completed |  |
| retrieval-quality | unverified | vector recall=0.562 hybrid recall=0.688 | a declared real Embedding model | synthetic vectors validate mechanism only, not production semantic quality |
| owner-isolation | pass | 6 paths | owner predicate in every database query |  |
| index-support | pass | build=0.15s rebuild=0.14s bytes=942080 | index created and rebuilt |  |
| ann-query-plan | unverified | 0/16 queries used idx_embeddings_ann | at least one representative query uses the ANN index | planner selected no verified ANN access path |
| ann-recall | unverified |  | planner-selected ANN results | ANN index was not selected, so recall against exact search was not measured |
| latency | pass | p95=1.27ms | <=250.00ms |  |
| index-size | pass | 942080 bytes | <=536870912 bytes |  |
| lifecycle-integrity | pass | duplicate write collapsed, model versions isolated, replacement and delete propagated |  |  |
| oltp-regression | pass | baseline_p95=1.04ms mixed_p95=1.63ms regression=57.41% vector_queries=2640 | regression<=200.00% | baseline_rows/s=3344.3; mixed_rows/s=2065.9; vector_p95=2.63ms; baseline_wal_bytes=1591992; mixed_wal_bytes=984616; blocks_read_delta=1 deadlocks_delta=0 |
| backup-restore | unverified |  | target rpo/rto and restore query | ops evidence was not supplied |
| extension-lifecycle | unverified |  | installed version and upgrade path | ops evidence was not supplied |
| fault-tolerance | unverified |  | failover verification | ops evidence was not supplied |
| bm25-index | pass | build=0.02s rebuild=0.01s bytes=147456 | BM25 index created, rebuilt, and used | BM25 index used after disabling sequential, bitmap, and explicit-sort plans for the plan check |
| bm25-lifecycle | pass | replacement and delete updated the BM25 index | replacement and delete reflected in the BM25 index |  |
| bm25-quality | pass | bm25=0.688 bm25_hybrid=0.875 mysql_ngram=0.563 | bm25>=0.600 bm25_hybrid>=0.700 |  |
| bm25-latency | pass | p95=16.25ms | <=250.00ms |  |

## Limitations

- retrieval latency statistics exclude one untimed warm-up query per path
- MySQL baseline version differs from the production MySQL 8.0 lineage; interpret FULLTEXT behavior accordingly
- planner selected the ANN index for 0/16 representative queries
- normal planner did not select the pg_textsearch index for the representative query; index access was verified with enable_seqscan=off, enable_bitmapscan=off, and enable_sort=off

## Residual Risks

- synthetic corpus may not represent production query and document distributions
- synthetic vectors validate database mechanics but not production semantic quality
- evaluation results apply only to the recorded data scale, workload, versions, and target topology

## Evidence Files

- `query-plan.json`: pgvector EXPLAIN (ANALYZE, BUFFERS) (`sha256:f7cf7557cd237059d0ef0d2024a73ee31f6c0e6a5c9c516e4e5b3450dab38314`)
- `workload.json`: OLTP and vector mixed-load measurements (`sha256:5b099bd5f144256e30dbda074dfea14656d99dfd36f6c332db4def2f2ef336fc`)
- `bm25.json`: BM25 pg_textsearch/1.6.1 index, plan, and replica measurements (`sha256:f98721fa42d7d288317f513bc24636c94f6aa5b94965f18e5f86688c793a058a`)

