#!/usr/bin/env bash
# Phase 0 PostgreSQL search evaluation runner.
#
# Runs one (candidate, extension) combination:
#   CANDIDATE=projection|user_id
#   EXTENSION=pg_textsearch|pg_search
#
# Required environment:
#   PGHOST/PGPORT/PGUSER/PGPASSWORD/PGDATABASE (defaults are 127.0.0.1:5432 postgres/test/search_eval)
# Optional:
#   MESSAGES=1000000 SESSIONS=20000 WARMUP=3 WARM_RUNS=30 COLD_RUNS=1
#   RUN_COLD=1 COLD_RESET_CMD='<restart db and drop OS page cache>'
#   RUN_WRITE=1 WRITE_ROWS=5000 OUTPUT_DIR=<dir>
#
# Cold cache is defined by the change design: database restart AND cleared OS
# page cache (Linux: sync; echo 3 > /proc/sys/vm/drop_caches). COLD_RESET_CMD is
# executed before every cold query so each cold result is a true first query.

set -euo pipefail

SCRIPT_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
CANDIDATE=${CANDIDATE:-projection}
EXTENSION=${EXTENSION:-pg_search}
MESSAGES=${MESSAGES:-1000000}
SESSIONS=${SESSIONS:-$(( (MESSAGES + 49) / 50 ))}
WARMUP=${WARMUP:-3}
WARM_RUNS=${WARM_RUNS:-30}
COLD_RUNS=${COLD_RUNS:-1}
RUN_COLD=${RUN_COLD:-1}
RUN_WRITE=${RUN_WRITE:-1}
WRITE_ROWS=${WRITE_ROWS:-5000}
LIMIT_RESULTS=${LIMIT_RESULTS:-20}
OUTPUT_DIR=${OUTPUT_DIR:-$SCRIPT_DIR/../out/postgres-${EXTENSION}-${CANDIDATE}}

BIG_USER=${BIG_USER:-10000000-0000-0000-0000-000000000001}
SMALL_USER=${SMALL_USER:-10000000-0000-0000-0000-000000000021}

case "$CANDIDATE" in
  projection|user_id) ;;
  *) echo "CANDIDATE must be projection or user_id (got: $CANDIDATE)" >&2; exit 2 ;;
esac
case "$EXTENSION" in
  pg_textsearch|pg_search) ;;
  *) echo "EXTENSION must be pg_textsearch or pg_search (got: $EXTENSION)" >&2; exit 2 ;;
esac
if (( MESSAGES > 1000000 )); then
  echo "MESSAGES must be <= 1000000 (seed script covers one million rows)" >&2
  exit 2
fi
if (( RUN_COLD == 1 )) && [[ -z "${COLD_RESET_CMD:-}" ]]; then
  echo "RUN_COLD=1 requires COLD_RESET_CMD (e.g. 'sudo systemctl restart postgresql && sync && echo 3 | sudo tee /proc/sys/vm/drop_caches >/dev/null')" >&2
  exit 2
fi

PSQL=(psql -X -q -v ON_ERROR_STOP=1
  -h "${PGHOST:-127.0.0.1}" -p "${PGPORT:-5432}"
  -U "${PGUSER:-postgres}" -d "${PGDATABASE:-search_eval}")
export PGPASSWORD="${PGPASSWORD:-test}"
export PGOPTIONS="-c client_min_messages=error${PGOPTIONS:+ $PGOPTIONS}"

SEARCH_SQL="$SCRIPT_DIR/search_${CANDIDATE}_${EXTENSION}.sql"
PLAN_SQL="$SEARCH_SQL"
if [[ "$EXTENSION" == "pg_search" ]]; then
  PLAN_SQL="$SCRIPT_DIR/plan_${CANDIDATE}_pg_search.sql"
fi
SETUP_SQL="$SCRIPT_DIR/setup_${EXTENSION}.sql"
INDEX_SQL="$SCRIPT_DIR/indexes_${CANDIDATE}_${EXTENSION}.sql"
WRITE_SQL="$SCRIPT_DIR/write_bench_${CANDIDATE}.sql"
QUERIES="$SCRIPT_DIR/queries.tsv"

mkdir -p "$OUTPUT_DIR/plans" "$OUTPUT_DIR/tmp"

now_ms() { date +%s%3N; }
extract_exec_ms() {
  awk -F': ' '/Execution Time:/ { v = $2; gsub(/ ms.*/, "", v); val = v } END { print val }'
}
sum_exec_ms() {
  awk -F': ' '/Execution Time:/ { v = $2; gsub(/ ms.*/, "", v); sum += v } END { printf "%.3f", sum }'
}
measure_output_ms() {
  if [[ "$EXTENSION" == "pg_search" ]]; then
    awk -F': ' '/^Time: / { v = $2; gsub(/ ms.*/, "", v); sum += v } END { printf "%.3f", sum }'
  else
    extract_exec_ms
  fi
}
run_search() { # user query after_id after_time
  "${PSQL[@]}" -v user_id="$1" -v q="$2" -v after_id="$3" -v after_time="$4" \
    -v limit="$((LIMIT_RESULTS + 1))" -f "$SEARCH_SQL"
}
percentile() {
  local p=$1 file=$2
  sort -n "$file" | awk -v p="$p" '{ a[NR] = $1 } END {
    if (NR == 0) { print "nan"; exit }
    i = int((p / 100.0) * NR + 0.999999)
    if (i < 1) i = 1
    if (i > NR) i = NR
    printf "%.3f", a[i]
  }'
}
resolve_user() {
  case "$1" in
    big) echo "$BIG_USER" ;;
    small) echo "$SMALL_USER" ;;
    *) echo "$1" ;;
  esac
}

echo "== resetting schema and loading $MESSAGES messages in $SESSIONS sessions"
"${PSQL[@]}" -f "$SETUP_SQL"
"${PSQL[@]}" -f "$SCRIPT_DIR/schema.sql"
if [[ "$CANDIDATE" == "projection" ]]; then
  "${PSQL[@]}" -f "$SCRIPT_DIR/schema_projection.sql"
else
  "${PSQL[@]}" -f "$SCRIPT_DIR/schema_user_id.sql"
fi
"${PSQL[@]}" -v messages="$MESSAGES" -v sessions="$SESSIONS" -f "$SCRIPT_DIR/seed.sql" >/dev/null
if [[ "$CANDIDATE" == "user_id" ]]; then
  "${PSQL[@]}" -f "$SCRIPT_DIR/populate_user_id.sql" >/dev/null
fi
"${PSQL[@]}" -c "ANALYZE sessions; ANALYZE titles; ANALYZE messages;" >/dev/null
if [[ "$CANDIDATE" == "projection" ]]; then
  "${PSQL[@]}" -c "ANALYZE message_search_projection;" >/dev/null
fi

INDEX_NAME="idx_messages_bm25"
if [[ "$CANDIDATE" == "projection" ]]; then
  INDEX_NAME="idx_projection_bm25"
fi

baseline_seconds=""
baseline_rows_per_s=""
if [[ "$RUN_WRITE" == "1" ]]; then
  echo "== write throughput baseline (before BM25 index)"
  start=$(now_ms)
  "${PSQL[@]}" -v write_rows="$WRITE_ROWS" -f "$WRITE_SQL" >/dev/null
  end=$(now_ms)
  baseline_seconds=$(awk -v ms="$((end - start))" 'BEGIN { printf "%.4f", ms / 1000.0 }')
  baseline_rows_per_s=$(awk -v n="$WRITE_ROWS" -v s="$baseline_seconds" 'BEGIN { if (s > 0) printf "%.1f", n / s; else print "0" }')
fi

echo "== building BM25 index"
start=$(now_ms)
"${PSQL[@]}" -f "$INDEX_SQL" >"$OUTPUT_DIR/index_build.log" 2>&1
end=$(now_ms)
index_build_seconds=$(awk -v ms="$((end - start))" 'BEGIN { printf "%.4f", ms / 1000.0 }')
index_bytes=$("${PSQL[@]}" -At -c "SELECT pg_relation_size('public.${INDEX_NAME}')")

"${PSQL[@]}" -c "ANALYZE messages;" >/dev/null
if [[ "$CANDIDATE" == "projection" ]]; then
  "${PSQL[@]}" -c "ANALYZE message_search_projection;" >/dev/null
fi

indexed_seconds=""
indexed_rows_per_s=""
if [[ "$RUN_WRITE" == "1" ]]; then
  echo "== write throughput with BM25 index"
  start=$(now_ms)
  "${PSQL[@]}" -v write_rows="$WRITE_ROWS" -f "$WRITE_SQL" >/dev/null
  end=$(now_ms)
  indexed_seconds=$(awk -v ms="$((end - start))" 'BEGIN { printf "%.4f", ms / 1000.0 }')
  indexed_rows_per_s=$(awk -v n="$WRITE_ROWS" -v s="$indexed_seconds" 'BEGIN { if (s > 0) printf "%.1f", n / s; else print "0" }')
fi

server_version=$("${PSQL[@]}" -At -c "SHOW server_version")
preload=$("${PSQL[@]}" -At -c "SHOW shared_preload_libraries")
if [[ "$EXTENSION" == "pg_textsearch" ]]; then
  extension_version=$("${PSQL[@]}" -At -c "SELECT extversion FROM pg_extension WHERE extname = 'pg_textsearch'")
  zhparser_version=$("${PSQL[@]}" -At -c "SELECT extversion FROM pg_extension WHERE extname = 'zhparser'")
else
  extension_version=$("${PSQL[@]}" -At -c "SELECT extversion FROM pg_extension WHERE extname = 'pg_search'")
  zhparser_version=""
fi
message_count=$("${PSQL[@]}" -At -c "SELECT count(*) FROM messages")

{
  printf 'metric\tvalue\n'
  printf 'candidate\t%s\n' "$CANDIDATE"
  printf 'extension\t%s\n' "$EXTENSION"
  printf 'server_version\t%s\n' "$server_version"
  printf 'extension_version\t%s\n' "$extension_version"
  printf 'zhparser_version\t%s\n' "$zhparser_version"
  printf 'shared_preload_libraries\t%s\n' "$preload"
  printf 'messages\t%s\n' "$message_count"
  printf 'sessions\t%s\n' "$SESSIONS"
  printf 'index_build_seconds\t%s\n' "$index_build_seconds"
  printf 'index_bytes\t%s\n' "$index_bytes"
  printf 'write_baseline_seconds\t%s\n' "$baseline_seconds"
  printf 'write_baseline_rows_per_s\t%s\n' "$baseline_rows_per_s"
  printf 'write_indexed_seconds\t%s\n' "$indexed_seconds"
  printf 'write_indexed_rows_per_s\t%s\n' "$indexed_rows_per_s"
} >"$OUTPUT_DIR/metrics.tsv"

echo "== warm timing ($WARMUP warmup + $WARM_RUNS runs per query)"
{
  printf 'query_id\tuser_id\tquery\tp50_ms\tp95_ms\tp99_ms\truns\n'
} >"$OUTPUT_DIR/warm_results.tsv"

while IFS=$'\t' read -r qid userref query || [[ -n "${qid:-}" ]]; do
  [[ -z "${qid:-}" ]] && continue
  user=$(resolve_user "$userref")
  for _ in $(seq 1 "$WARMUP"); do
    run_search "$user" "$query" '' '' >/dev/null
  done
  : >"$OUTPUT_DIR/tmp/${qid}.ms"
  plan_saved=0
  for _ in $(seq 1 "$WARM_RUNS"); do
    if [[ "$EXTENSION" == "pg_search" ]]; then
      out=$("${PSQL[@]}" -v user_id="$user" -v q="$query" -v after_id='' -v after_time='' \
        -v limit="$((LIMIT_RESULTS + 1))" -f "$PLAN_SQL")
      if (( plan_saved == 0 )); then
        printf '%s\n' "$out" >"$OUTPUT_DIR/plans/warm_${qid}.txt"
      fi
      ms=$(printf '%s\n' "$out" | sum_exec_ms)
    else
      out=$(run_search "$user" "$query" '' '')
      if (( plan_saved == 0 )); then
        printf '%s\n' "$out" >"$OUTPUT_DIR/plans/warm_${qid}.txt"
      fi
      ms=$(printf '%s\n' "$out" | extract_exec_ms)
    fi
    plan_saved=1
    printf '%s\n' "$ms" >>"$OUTPUT_DIR/tmp/${qid}.ms"
  done
  p50=$(percentile 50 "$OUTPUT_DIR/tmp/${qid}.ms")
  p95=$(percentile 95 "$OUTPUT_DIR/tmp/${qid}.ms")
  p99=$(percentile 99 "$OUTPUT_DIR/tmp/${qid}.ms")
  printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\n' \
    "$qid" "$user" "$query" "$p50" "$p95" "$p99" "$WARM_RUNS" >>"$OUTPUT_DIR/warm_results.tsv"
done < <(tail -n +2 "$QUERIES")

if [[ "$RUN_COLD" == "1" ]]; then
  echo "== cold timing ($COLD_RUNS first query per query after reset)"
  {
    printf 'query_id\tuser_id\tquery\texecution_ms\tclient_ms\trun\n'
  } >"$OUTPUT_DIR/cold_results.tsv"
  while IFS=$'\t' read -r qid userref query || [[ -n "${qid:-}" ]]; do
    [[ -z "${qid:-}" ]] && continue
    user=$(resolve_user "$userref")
    for run in $(seq 1 "$COLD_RUNS"); do
      bash -c "$COLD_RESET_CMD" >"$OUTPUT_DIR/cold_reset_${qid}_${run}.log" 2>&1
      start=$(now_ms)
      out=$(run_search "$user" "$query" '' '')
      end=$(now_ms)
      printf '%s\n' "$out" >"$OUTPUT_DIR/plans/cold_${qid}_${run}.txt"
      exec_ms=$(printf '%s\n' "$out" | measure_output_ms)
      printf '%s\t%s\t%s\t%s\t%s\t%s\n' \
        "$qid" "$user" "$query" "$exec_ms" "$((end - start))" "$run" >>"$OUTPUT_DIR/cold_results.tsv"
    done
  done < <(tail -n +2 "$QUERIES")
fi

echo "== done: results in $OUTPUT_DIR"