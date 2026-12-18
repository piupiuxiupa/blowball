#!/usr/bin/env bash
# MySQL -> PostgreSQL migration precheck.
#
# Reports table row counts, server time zone / collation, and fails non-zero if
# it finds values that cannot be migrated safely: unsigned values beyond the
# PostgreSQL signed range, zero dates, or NUL bytes in text columns.
#
# Environment: MYSQL_HOST MYSQL_PORT MYSQL_USER MYSQL_PASSWORD MYSQL_DATABASE

set -euo pipefail

MYSQL_HOST=${MYSQL_HOST:-127.0.0.1}
MYSQL_PORT=${MYSQL_PORT:-3306}
MYSQL_USER=${MYSQL_USER:-root}
MYSQL_DATABASE=${MYSQL_DATABASE:-blowball}
export MYSQL_PWD=${MYSQL_PASSWORD:-}

MYSQL=(mysql --protocol=TCP -h "$MYSQL_HOST" -P "$MYSQL_PORT" -u "$MYSQL_USER" \
  --default-character-set=utf8mb4 --batch --skip-column-names "$MYSQL_DATABASE")

run() { "${MYSQL[@]}" -e "$1"; }
issues=0

echo "== server / time zone / collation"
run "SELECT VERSION(), @@global.time_zone, @@session.time_zone, @@character_set_server, @@collation_server;"
echo "-- table collations:"
run "SELECT TABLE_NAME, TABLE_COLLATION FROM information_schema.TABLES WHERE TABLE_SCHEMA = DATABASE() ORDER BY TABLE_NAME;"

echo "== row counts (copy this list into verify.py comparison)"
for table in $(run "SELECT TABLE_NAME FROM information_schema.TABLES WHERE TABLE_SCHEMA = DATABASE() AND TABLE_TYPE = 'BASE TABLE' ORDER BY TABLE_NAME"); do
  count=$(run "SELECT COUNT(*) FROM \`$table\`")
  printf '%s\t%s\n' "$table" "$count"
done

echo "== unsigned columns outside PostgreSQL signed range"
while IFS=$'\t' read -r table column ctype; do
  [[ -z "$table" ]] && continue
  case "$ctype" in
    tinyint\(*\)*) max=127 ;;
    smallint\(*\)*) max=32767 ;;
    mediumint\(*\)*) max=8388607 ;;
    int\(*\)*) max=2147483647 ;;
    bigint\(*\)*) max=9223372036854775807 ;;
    *) continue ;;
  esac
  count=$(run "SELECT COUNT(*) FROM \`$table\` WHERE \`$column\` > $max")
  if [[ "$count" != "0" ]]; then
    echo "OUT_OF_RANGE $table.$column ($ctype) rows=$count max_signed=$max"
    issues=1
  fi
done < <(run "SELECT TABLE_NAME, COLUMN_NAME, COLUMN_TYPE FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND COLUMN_TYPE LIKE '%unsigned%' ORDER BY TABLE_NAME, ORDINAL_POSITION")

echo "== zero dates"
while IFS=$'\t' read -r table column dtype; do
  [[ -z "$table" ]] && continue
  count=$(run "SELECT COUNT(*) FROM \`$table\` WHERE CAST(\`$column\` AS CHAR) LIKE '0000-00-00%'")
  if [[ "$count" != "0" ]]; then
    echo "ZERO_DATE $table.$column ($dtype) rows=$count"
    issues=1
  fi
done < <(run "SELECT TABLE_NAME, COLUMN_NAME, DATA_TYPE FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND DATA_TYPE IN ('date','datetime','timestamp') ORDER BY TABLE_NAME, ORDINAL_POSITION")

echo "== NUL bytes in text columns"
while IFS=$'\t' read -r table column dtype; do
  [[ -z "$table" ]] && continue
  count=$(run "SELECT COUNT(*) FROM \`$table\` WHERE INSTR(CAST(\`$column\` AS BINARY), UNHEX('00')) > 0")
  if [[ "$count" != "0" ]]; then
    echo "NUL_BYTE $table.$column ($dtype) rows=$count"
    issues=1
  fi
done < <(run "SELECT TABLE_NAME, COLUMN_NAME, DATA_TYPE FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND DATA_TYPE IN ('char','varchar','tinytext','text','mediumtext','longtext') ORDER BY TABLE_NAME, ORDINAL_POSITION")

if [[ "$issues" != "0" ]]; then
  echo "PRECHECK FAILED: resolve the reported rows before migration" >&2
  exit 1
fi
echo "PRECHECK PASSED"