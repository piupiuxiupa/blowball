#!/usr/bin/env bash
# Phase 0 MySQL 8.0 baseline runner (reproduces the pre-migration ngram query).
#
# Environment:
#   MYSQL_HOST/MYSQL_PORT/MYSQL_USER/MYSQL_PASSWORD/MYSQL_DATABASE
#   MESSAGES=1000000 SESSIONS=20000 WARMUP=3 WARM_RUNS=30 COLD_RUNS=1
#   RUN_COLD=1 COLD_RESET_CMD='<restart mysql and drop OS page cache>'
#   OUTPUT_DIR=<dir>
#
# The query SQL mirrors pkg/store/mysql/session_search.go so latency and
# EXPLAIN ANALYZE are directly comparable with the PostgreSQL candidates.

set -euo pipefail

SCRIPT_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
MESSAGES=${MESSAGES:-1000000}
SESSIONS=${SESSIONS:-$(( (MESSAGES + 49) / 50 ))}
WARMUP=${WARMUP:-3}
WARM_RUNS=${WARM_RUNS:-30}
COLD_RUNS=${COLD_RUNS:-1}
RUN_COLD=${RUN_COLD:-1}
LIMIT_RESULTS=${LIMIT_RESULTS:-20}
OUTPUT_DIR=${OUTPUT_DIR:-$SCRIPT_DIR/../out/mysql}

BIG_USER=${BIG_USER:-10000000-0000-0000-0000-000000000001}
SMALL_USER=${SMALL_USER:-10000000-0000-0000-0000-000000000021}

if (( MESSAGES > 1000000 )); then
  echo "MESSAGES must be <= 1000000 (seed script covers one million rows)" >&2
  exit 2
fi
if (( RUN_COLD == 1 )) && [[ -z "${COLD_RESET_CMD:-}" ]]; then
  echo "RUN_COLD=1 requires COLD_RESET_CMD (e.g. 'sudo systemctl restart mysql && sync && echo 3 | sudo tee /proc/sys/vm/drop_caches >/dev/null')" >&2
  exit 2
fi

MYSQL=(mysql --protocol=TCP
  -h "${MYSQL_HOST:-127.0.0.1}" -P "${MYSQL_PORT:-3306}"
  -u "${MYSQL_USER:-root}" --default-character-set=utf8mb4
  --batch --skip-column-names "${MYSQL_DATABASE:-search_eval}")
MYSQL_RAW=(mysql --protocol=TCP
  -h "${MYSQL_HOST:-127.0.0.1}" -P "${MYSQL_PORT:-3306}"
  -u "${MYSQL_USER:-root}" --default-character-set=utf8mb4
  --batch --skip-column-names --raw "${MYSQL_DATABASE:-search_eval}")
export MYSQL_PWD="${MYSQL_PASSWORD:-root}"

mkdir -p "$OUTPUT_DIR/plans" "$OUTPUT_DIR/tmp"

now_ms() { date +%s%3N; }
extract_ms() {
  awk -F'\t' '$1 ~ /^[0-9]+$/ && $2 ~ /^[0-9]+\.[0-9]+$/ { d = $2 }
    END { if (d == "") print "nan"; else printf "%.3f", d * 1000 }'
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
render_sql() { # outfile explain_prefix user after_id after_time qhex limit
  local out=$1 prefix=$2 user=$3 after_id=$4 after_time=$5 qhex=$6 limit=$7
  sed -e "s/__Q_HEX__/${qhex}/g" \
      -e "s/__USER_ID__/${user}/g" \
      -e "s/__AFTER_ID__/${after_id}/g" \
      -e "s/__AFTER_TIME__/${after_time}/g" \
      -e "s/__LIMIT__/${limit}/g" \
      -e "s/__EXPLAIN__/${prefix}/g" "$SCRIPT_DIR/search.sql" >"$out"
}
run_timed() { # qid user query
  local qid=$1 user=$2 query=$3
  local qhex after_id='' after_time='1970-01-01 00:00:00.000'
  qhex=$(printf '%s' "$query" | od -An -tx1 | tr -d ' \n')
  render_sql "$OUTPUT_DIR/tmp/${qid}_body.sql" "" "$user" "$after_id" "$after_time" "$qhex" "$((LIMIT_RESULTS + 1))"
  {
    echo 'SET profiling = 1;'
    cat "$OUTPUT_DIR/tmp/${qid}_body.sql"
    echo 'SHOW PROFILES;'
  } >"$OUTPUT_DIR/tmp/${qid}_timed.sql"
  "${MYSQL[@]}" <"$OUTPUT_DIR/tmp/${qid}_timed.sql"
}

echo "== resetting schema and loading $MESSAGES messages in $SESSIONS sessions"
"${MYSQL[@]}" <"$SCRIPT_DIR/schema.sql"
sed -e "s/@MESSAGES@/${MESSAGES}/g" -e "s/@SESSIONS@/${SESSIONS}/g" \
  "$SCRIPT_DIR/seed.sql" >"$OUTPUT_DIR/tmp/seed.sql"
"${MYSQL[@]}" <"$OUTPUT_DIR/tmp/seed.sql"
"${MYSQL[@]}" -e "ANALYZE TABLE sessions, titles, messages;" >/dev/null

echo "== building ngram FULLTEXT index"
start=$(now_ms)
"${MYSQL[@]}" <"$SCRIPT_DIR/indexes.sql" >"$OUTPUT_DIR/index_build.log" 2>&1 || {
  cat "$OUTPUT_DIR/index_build.log" >&2
  exit 1
}
end=$(now_ms)
index_build_seconds=$(awk -v ms="$((end - start))" 'BEGIN { printf "%.4f", ms / 1000.0 }')

server_version=$("${MYSQL[@]}" -e "SELECT VERSION()")
message_count=$("${MYSQL[@]}" -e "SELECT COUNT(*) FROM messages")
fulltext_present=$("${MYSQL[@]}" -e "SELECT COUNT(*) FROM information_schema.statistics WHERE table_schema = DATABASE() AND table_name = 'messages' AND index_name = 'idx_messages_content_ngram'")

{
  printf 'metric\tvalue\n'
  printf 'server_version\t%s\n' "$server_version"
  printf 'messages\t%s\n' "$message_count"
  printf 'sessions\t%s\n' "$SESSIONS"
  printf 'index_build_seconds\t%s\n' "$index_build_seconds"
  printf 'fulltext_index_present\t%s\n' "$fulltext_present"
} >"$OUTPUT_DIR/metrics.tsv"

echo "== warm timing ($WARMUP warmup + $WARM_RUNS runs per query)"
{
  printf 'query_id\tuser_id\tquery\tp50_ms\tp95_ms\tp99_ms\truns\n'
} >"$OUTPUT_DIR/warm_results.tsv"

while IFS=$'\t' read -r qid userref query || [[ -n "${qid:-}" ]]; do
  [[ -z "${qid:-}" ]] && continue
  user=$(resolve_user "$userref")
  qhex=$(printf '%s' "$query" | od -An -tx1 | tr -d ' \n')

  render_sql "$OUTPUT_DIR/tmp/${qid}_explain.sql" "EXPLAIN ANALYZE " \
    "$user" '' '1970-01-01 00:00:00.000' "$qhex" "$((LIMIT_RESULTS + 1))"
  "${MYSQL_RAW[@]}" <"$OUTPUT_DIR/tmp/${qid}_explain.sql" >"$OUTPUT_DIR/plans/warm_${qid}.txt" 2>&1

  for _ in $(seq 1 "$WARMUP"); do
    run_timed "$qid" "$user" "$query" >/dev/null
  done
  : >"$OUTPUT_DIR/tmp/${qid}.ms"
  for _ in $(seq 1 "$WARM_RUNS"); do
    out=$(run_timed "$qid" "$user" "$query")
    ms=$(printf '%s\n' "$out" | extract_ms)
    printf '%s\n' "$ms" >>"$OUTPUT_DIR/tmp/${qid}.ms"
  done
  p50=$(percentile 50 "$OUTPUT_DIR/tmp/${qid}.ms")
  p95=$(percentile 95 "$OUTPUT_DIR/tmp/${qid}.ms")
  p99=$(percentile 99 "$OUTPUT_DIR/tmp/${qid}.ms")
  printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\n' \
    "$qid" "$user" "$query" "$p50" "$p95" "$p99" "$WARM_RUNS" >>"$OUTPUT_DIR/warm_results.tsv"
done < <(tail -n +2 "$SCRIPT_DIR/queries.tsv")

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
      out=$(run_timed "$qid" "$user" "$query")
      end=$(now_ms)
      exec_ms=$(printf '%s\n' "$out" | extract_ms)
      printf '%s\t%s\t%s\t%s\t%s\t%s\n' \
        "$qid" "$user" "$query" "$exec_ms" "$((end - start))" "$run" >>"$OUTPUT_DIR/cold_results.tsv"
    done
  done < <(tail -n +2 "$SCRIPT_DIR/queries.tsv")
fi

echo "== done: results in $OUTPUT_DIR"