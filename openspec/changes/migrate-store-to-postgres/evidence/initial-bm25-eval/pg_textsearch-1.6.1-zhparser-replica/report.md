# pgvector Migration Evaluation

- Run: `local-bm25-textsearch-zh-replica-20261216`
- Mode: `live`
- Manifest: `cccd944c4b542d30b580650482fd1722ce8750fa59b9098023851767d7237d28`
- Recommendation: `defer`

## Recommendation

required evidence is missing or unverified: retrieval-quality, ann-query-plan, ann-recall, backup-restore, extension-lifecycle, fault-tolerance

## Corpus

1033 sources, 1812 chunks, 16 queries across 4 owners (`synthetic`).

## Retrieval Paths

| Path | Recall@K | MRR | p95 ms | Exact recall | Semantic recall |
|---|---:|---:|---:|---:|---:|
| bm25 | 0.688 | 0.750 | 16.38 | 1.000 | 0.002 |
| bm25-hybrid | 0.875 | 0.938 | 18.08 | 1.000 | 0.601 |
| hybrid | 0.688 | 0.583 | 14.63 | 0.750 | 0.601 |
| keyword | 0.563 | 0.544 | 13.46 | 0.750 | 0.002 |
| vector | 0.562 | 0.365 | 1.71 | 0.750 | 0.600 |
| vector-exact | 0.562 | 0.365 | 1.42 | 0.750 | 0.600 |

## Retrieval Paths by Query Tier

| Path | Tier | Queries | Recall@K | MRR | p95 ms |
|---|---|---:|---:|---:|---:|
| bm25 | cjk | 1 | 1.000 | 1.000 | 16.38 |
| bm25 | code | 4 | 1.000 | 1.000 | 13.51 |
| bm25 | english | 1 | 1.000 | 1.000 | 14.37 |
| bm25 | exact | 4 | 1.000 | 1.000 | 12.61 |
| bm25 | long | 1 | 1.000 | 1.000 | 14.59 |
| bm25 | semantic | 5 | 0.002 | 0.200 | 15.56 |
| bm25-hybrid | cjk | 1 | 1.000 | 1.000 | 18.08 |
| bm25-hybrid | code | 4 | 1.000 | 1.000 | 14.68 |
| bm25-hybrid | english | 1 | 1.000 | 1.000 | 15.54 |
| bm25-hybrid | exact | 4 | 1.000 | 1.000 | 13.77 |
| bm25-hybrid | long | 1 | 1.000 | 1.000 | 15.83 |
| bm25-hybrid | semantic | 5 | 0.601 | 0.800 | 16.64 |
| hybrid | cjk | 1 | 0.000 | 0.000 | 12.78 |
| hybrid | code | 4 | 0.750 | 0.375 | 14.18 |
| hybrid | english | 1 | 1.000 | 0.333 | 14.63 |
| hybrid | exact | 4 | 0.750 | 0.625 | 11.53 |
| hybrid | long | 1 | 1.000 | 1.000 | 13.63 |
| hybrid | semantic | 5 | 0.601 | 0.800 | 9.96 |
| keyword | cjk | 1 | 1.000 | 0.200 | 11.07 |
| keyword | code | 4 | 0.750 | 0.750 | 13.01 |
| keyword | english | 1 | 1.000 | 0.500 | 13.46 |
| keyword | exact | 4 | 0.750 | 0.750 | 10.36 |
| keyword | long | 1 | 1.000 | 1.000 | 12.39 |
| keyword | semantic | 5 | 0.002 | 0.200 | 8.73 |
| vector | cjk | 1 | 0.000 | 0.000 | 1.71 |
| vector | code | 4 | 0.750 | 0.375 | 1.17 |
| vector | english | 1 | 0.000 | 0.000 | 1.17 |
| vector | exact | 4 | 0.750 | 0.333 | 1.16 |
| vector | long | 1 | 0.000 | 0.000 | 1.24 |
| vector | semantic | 5 | 0.600 | 0.600 | 1.23 |
| vector-exact | cjk | 1 | 0.000 | 0.000 | 1.42 |
| vector-exact | code | 4 | 0.750 | 0.375 | 1.09 |
| vector-exact | english | 1 | 0.000 | 0.000 | 1.04 |
| vector-exact | exact | 4 | 0.750 | 0.333 | 1.08 |
| vector-exact | long | 1 | 0.000 | 0.000 | 1.00 |
| vector-exact | semantic | 5 | 0.600 | 0.600 | 1.07 |

## Owner Filter Selectivity

| Owner | Sources | Queries | Recall@K | p95 ms |
|---|---:|---:|---:|---:|
| owner-000 | 1024 | 7 | 0.000 | 1.71 |
| owner-001 | 3 | 3 | 1.000 | 0.69 |
| owner-002 | 3 | 3 | 1.000 | 0.80 |
| owner-003 | 3 | 3 | 1.000 | 0.76 |

## Gates

| Gate | Status | Measured | Threshold | Detail |
|---|---|---|---|---|
| keyword-baseline | pass | 16 queries | all queries completed |  |
| retrieval-quality | unverified | vector recall=0.562 hybrid recall=0.688 | a declared real Embedding model | synthetic vectors validate mechanism only, not production semantic quality |
| owner-isolation | pass | 6 paths | owner predicate in every database query |  |
| index-support | pass | build=0.15s rebuild=0.15s bytes=942080 | index created and rebuilt |  |
| ann-query-plan | unverified | 0/16 queries used idx_embeddings_ann | at least one representative query uses the ANN index | planner selected no verified ANN access path |
| ann-recall | unverified |  | planner-selected ANN results | ANN index was not selected, so recall against exact search was not measured |
| latency | pass | p95=1.71ms | <=250.00ms |  |
| index-size | pass | 942080 bytes | <=536870912 bytes |  |
| lifecycle-integrity | pass | duplicate write collapsed, model versions isolated, replacement and delete propagated |  |  |
| oltp-regression | pass | baseline_p95=0.68ms mixed_p95=1.21ms regression=77.87% vector_queries=2807 | regression<=200.00% | baseline_rows/s=3598.1; mixed_rows/s=2078.6; vector_p95=1.72ms; baseline_wal_bytes=1712648; mixed_wal_bytes=993224; blocks_read_delta=1 deadlocks_delta=0; replica_used=true; max_replica_lag_bytes=336 samples=40 |
| backup-restore | unverified |  | target rpo/rto and restore query | ops evidence was not supplied |
| extension-lifecycle | unverified |  | installed version and upgrade path | ops evidence was not supplied |
| fault-tolerance | unverified |  | failover verification | ops evidence was not supplied |
| replica-routing | pass | 2807 vector queries on replica | writes on primary; vector reads on replica |  |
| replica-lag | pass | max=336 bytes over 40 samples | <=4194304 bytes |  |
| bm25-index | pass | build=0.02s rebuild=0.01s bytes=147456 | BM25 index created, rebuilt, and used | BM25 index used after disabling sequential, bitmap, and explicit-sort plans for the plan check |
| bm25-lifecycle | pass | replacement and delete updated the BM25 index | replacement and delete reflected in the BM25 index |  |
| bm25-quality | pass | bm25=0.688 bm25_hybrid=0.875 mysql_ngram=0.563 | bm25>=0.600 bm25_hybrid>=0.700 |  |
| bm25-latency | pass | p95=16.38ms | <=250.00ms |  |
| bm25-replica-routing | pass | 16 BM25 queries | BM25 reads on a verified recovery replica | 16 BM25 queries executed on the verified recovery replica |

## Limitations

- retrieval latency statistics exclude one untimed warm-up query per path
- MySQL baseline version differs from the production MySQL 8.0 lineage; interpret FULLTEXT behavior accordingly
- planner selected the ANN index for 0/16 representative queries
- normal planner did not select the pg_textsearch index for the representative query; index access was verified with enable_seqscan=off, enable_bitmapscan=off, and enable_sort=off

## Residual Risks

- synthetic corpus may not represent production query and document distributions
- synthetic vectors validate database mechanics but not production semantic quality
- async read replicas can briefly expose deleted or stale vector results after the measured lag
- evaluation results apply only to the recorded data scale, workload, versions, and target topology

## Evidence Files

- `query-plan.json`: pgvector EXPLAIN (ANALYZE, BUFFERS) (`sha256:466c39200b4e239563db6a36d2893db28e0451060b9d27877d2827c41b2c6c3f`)
- `workload.json`: OLTP and vector mixed-load measurements (`sha256:933146e8629848639d1859d5bfe291532cbd584091c9fd27f879113fae1929d5`)
- `bm25.json`: BM25 pg_textsearch/1.6.1 index, plan, and replica measurements (`sha256:277948c67fe6efb71fd50909d21656542d45ce699b0d03da095b2b6def381caf`)

