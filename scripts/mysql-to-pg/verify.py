#!/usr/bin/env python3
"""Verify a MySQL -> PostgreSQL migration after import.

Usage: verify.py

Checks, for every MySQL table:
  * identical row count on both backends,
  * identical SHA-256 checksum of rows ordered by the primary key,
plus on PostgreSQL:
  * every identity sequence current value >= max(column),
  * every foreign key has no orphan child rows.

Exits non-zero on any mismatch. Environment:
  MYSQL_HOST MYSQL_PORT MYSQL_USER MYSQL_PASSWORD MYSQL_DATABASE
  PGHOST PGPORT PGUSER PGPASSWORD PGDATABASE (or PG_DSN)
"""

import datetime
import hashlib
import json
import os
import re
import subprocess
import sys

BOOL_COLS = {
    ("context_compactions", "anchor_truncated"),
    ("scheduled_context_compactions", "anchor_truncated"),
    ("model_catalog_entries", "thinking"),
    ("model_catalog_entries", "vision"),
    ("scheduled_execution_receipts", "stop_proof_present"),
    ("scheduled_sessions", "context_compacted"),
    ("scheduled_sessions_deleted", "context_compacted"),
    ("scheduled_sessions", "result_viewed"),
    ("scheduled_sessions_deleted", "result_viewed"),
    ("scheduled_subagent_runs", "resume_eligible"),
    ("scheduled_tasks", "enabled"),
    ("scheduled_titles", "is_manual"),
    ("sessions", "context_compacted"),
    ("sessions", "last_cite_sources"),
    ("sessions_deleted", "last_cite_sources"),
    ("subagent_runs", "resume_eligible"),
    ("titles", "is_manual"),
}


def run_mysql(sql):
    env = dict(os.environ)
    env["MYSQL_PWD"] = os.environ.get("MYSQL_PASSWORD", "")
    cmd = [
        "mysql", "--protocol=TCP",
        "-h", os.environ.get("MYSQL_HOST", "127.0.0.1"),
        "-P", os.environ.get("MYSQL_PORT", "3306"),
        "-u", os.environ.get("MYSQL_USER", "root"),
        "--default-character-set=utf8mb4", "--batch", "--raw", "--skip-column-names",
        os.environ.get("MYSQL_DATABASE", "blowball"),
        "-e", "SET time_zone = '+00:00'; " + sql,
    ]
    return subprocess.check_output(cmd, env=env).decode("utf-8")


def run_pg(sql):
    env = dict(os.environ)
    env["PGTZ"] = "UTC"
    cmd = ["psql", "-X", "-q", "-A", "-t", "-v", "ON_ERROR_STOP=1", "-F", "\t"]
    if os.environ.get("PG_DSN"):
        cmd.append(os.environ["PG_DSN"])
    cmd += ["-c", sql]
    return subprocess.check_output(cmd, env=env).decode("utf-8")


def normalize_ts(value):
    s = str(value).strip().replace(" ", "T").replace("Z", "+00:00")
    # PostgreSQL trims fractional seconds, while Python <=3.10 only accepts
    # three- or six-digit fractions in datetime.fromisoformat().
    match = re.fullmatch(r"(.+T\d{2}:\d{2}:\d{2})\.(\d+)([+-]\d{2}:\d{2})?", s)
    if match:
        fraction = match.group(2)[:6].ljust(6, "0")
        s = f"{match.group(1)}.{fraction}{match.group(3) or ''}"
    dt = datetime.datetime.fromisoformat(s)
    if dt.tzinfo is not None:
        dt = dt.astimezone(datetime.timezone.utc).replace(tzinfo=None)
    return dt.isoformat(timespec="microseconds")


def canonical_value(table, column, kind, value):
    if value is None:
        return None
    if (table, column) in BOOL_COLS:
        if isinstance(value, str):
            return value.lower() in ("1", "t", "true")
        return bool(value)
    if kind in ("timestamp", "datetime"):
        return normalize_ts(value)
    if kind == "json":
        if isinstance(value, str):
            try:
                value = json.loads(value)
            except ValueError:
                return value
        return json.dumps(value, ensure_ascii=False, sort_keys=True, separators=(",", ":"))
    return value


def column_kind(dtype):
    d = dtype.lower()
    if "timestamp" in d or "datetime" in d or d == "date":
        return "timestamp"
    if "json" in d:
        return "json"
    return "scalar"


def fetch_metadata():
    my_tables = [r for r in run_mysql(
        "SELECT TABLE_NAME FROM information_schema.TABLES "
        "WHERE TABLE_SCHEMA = DATABASE() AND TABLE_TYPE = 'BASE TABLE' ORDER BY TABLE_NAME"
    ).splitlines() if r]
    my_cols = {}
    for line in run_mysql(
        "SELECT TABLE_NAME, COLUMN_NAME, DATA_TYPE FROM information_schema.COLUMNS "
        "WHERE TABLE_SCHEMA = DATABASE() ORDER BY TABLE_NAME, ORDINAL_POSITION"
    ).splitlines():
        if not line:
            continue
        t, c, d = line.split("\t")
        my_cols.setdefault(t, []).append((c, column_kind(d)))
    my_pk = {}
    for line in run_mysql(
        "SELECT TABLE_NAME, COLUMN_NAME FROM information_schema.STATISTICS "
        "WHERE TABLE_SCHEMA = DATABASE() AND INDEX_NAME = 'PRIMARY' "
        "ORDER BY TABLE_NAME, SEQ_IN_INDEX"
    ).splitlines():
        if not line:
            continue
        t, c = line.split("\t")
        my_pk.setdefault(t, []).append(c)
    return my_tables, my_cols, my_pk


def fetch_pg_columns(table):
    out = run_pg(
        "SELECT column_name, data_type, udt_name FROM information_schema.columns "
        f"WHERE table_schema='public' AND table_name='{table}' ORDER BY ordinal_position"
    )
    cols = []
    for line in out.splitlines():
        if not line:
            continue
        name, dtype, udt = line.split("\t")
        kind = "json" if dtype == "jsonb" or udt == "jsonb" else column_kind(dtype + " " + udt)
        cols.append((name, kind))
    return cols


def table_checksum(table, columns, pk, query):
    select_list = ", ".join('"' + c.replace('"', '""') + '"' if query == "pg" else "`" + c + "`"
                            for c, _ in columns)
    order_list = ", ".join('"' + c.replace('"', '""') + '"' if query == "pg" else "`" + c + "`"
                           for c in pk) if pk else "1"
    if query == "mysql":
        sql = f"SELECT JSON_ARRAY({select_list}) FROM `{table}` ORDER BY {order_list}"
        raw = run_mysql(sql)
        rows = [json.loads(line) for line in raw.split("\n") if line]
    else:
        sql = f'SELECT json_build_array({select_list}) FROM "{table}" ORDER BY {order_list}'
        raw = run_pg(sql)
        rows = [json.loads(line) for line in raw.split("\n") if line]
    digest = hashlib.sha256()
    for row in rows:
        norm = [canonical_value(table, columns[i][0], columns[i][1], row[i]) for i in range(len(columns))]
        digest.update(json.dumps(norm, ensure_ascii=False, sort_keys=True, separators=(",", ":")).encode("utf-8"))
        digest.update(b"\n")
    return len(rows), digest.hexdigest()


def main():
    failures = []
    my_tables, my_cols, my_pk = fetch_metadata()
    pg_tables = set(r for r in run_pg(
        "SELECT tablename FROM pg_tables WHERE schemaname='public'"
    ).splitlines() if r)

    for table in my_tables:
        if table not in pg_tables:
            failures.append(f"missing PostgreSQL table {table}")
            continue
        pg_cols = fetch_pg_columns(table)
        my_names = [c for c, _ in my_cols[table]]
        pg_names = [c for c, _ in pg_cols]
        missing = [c for c in pg_names if c not in my_names]
        if missing:
            failures.append(f"{table}: PostgreSQL columns missing from MySQL: {missing}")
            continue
        extra = [c for c in my_names if c not in pg_names]
        if extra:
            print(f"NOTE {table}: skipping source-only columns {extra}")
        check_cols = [c for c in my_cols[table] if c[0] in set(pg_names)]
        pg_pk = [r for r in run_pg(
            "SELECT a.attname FROM pg_index i "
            "JOIN pg_class c ON c.oid=i.indrelid "
            "JOIN pg_namespace n ON n.oid=c.relnamespace "
            "JOIN LATERAL unnest(i.indkey) WITH ORDINALITY AS k(attnum, ord) ON TRUE "
            "JOIN pg_attribute a ON a.attrelid=i.indrelid AND a.attnum=k.attnum "
            f"WHERE n.nspname='public' AND c.relname='{table}' AND i.indisprimary ORDER BY k.ord"
        ).splitlines() if r]
        my_count, my_sum = table_checksum(table, check_cols, my_pk.get(table, []), "mysql")
        try:
            pg_count, pg_sum = table_checksum(table, check_cols, pg_pk, "pg")
        except subprocess.CalledProcessError as e:
            failures.append(f"{table}: PostgreSQL read failed: {e}")
            continue
        status = "OK" if my_count == pg_count and my_sum == pg_sum else "MISMATCH"
        print(f"{status} {table}: rows mysql={my_count} pg={pg_count} checksum mysql={my_sum[:12]} pg={pg_sum[:12]}")
        if status != "OK":
            failures.append(f"{table}: count/checksum mismatch")

    # Sequence check
    print("== identity sequences")
    seq_rows = run_pg(
        "SELECT table_name, column_name FROM information_schema.columns "
        "WHERE table_schema='public' AND is_identity='YES' ORDER BY table_name, column_name"
    ).splitlines()
    for line in seq_rows:
        if not line:
            continue
        table, column = line.split("\t")
        seq = run_pg(f"SELECT pg_get_serial_sequence('\"{table}\"', '{column}')").strip()
        max_id = int(run_pg(f'SELECT COALESCE(MAX("{column}"), 0) FROM "{table}"').strip() or 0)
        if not seq:
            failures.append(f"{table}.{column}: no identity sequence")
            continue
        last = int(run_pg(f'SELECT COALESCE(last_value, 1) FROM {seq}').strip() or 0)
        if last < max_id:
            failures.append(f"{table}.{column}: sequence {seq} last_value={last} < max={max_id}")
        print(f"SEQ {table}.{column}: last_value={last} max={max_id}")

    # Foreign-key integrity check
    print("== foreign key integrity")
    fks = run_pg(
        "SELECT child.relname, con.conname, parent.relname, "
        "(SELECT string_agg(a.attname, ',' ORDER BY u.ord) FROM unnest(con.conkey) WITH ORDINALITY u(attnum, ord) "
        " JOIN pg_attribute a ON a.attrelid=con.conrelid AND a.attnum=u.attnum), "
        "(SELECT string_agg(a.attname, ',' ORDER BY u.ord) FROM unnest(con.confkey) WITH ORDINALITY u(attnum, ord) "
        " JOIN pg_attribute a ON a.attrelid=con.confrelid AND a.attnum=u.attnum) "
        "FROM pg_constraint con JOIN pg_class child ON child.oid=con.conrelid "
        "JOIN pg_class parent ON parent.oid=con.confrelid JOIN pg_namespace n ON n.oid=child.relnamespace "
        "WHERE con.contype='f' AND n.nspname='public' ORDER BY child.relname, con.conname"
    )
    for line in fks.splitlines():
        if not line:
            continue
        child, name, parent, child_cols, parent_cols = line.split("\t")
        cc = child_cols.split(",")
        pc = parent_cols.split(",")
        join = " AND ".join(f'p."{pc[i]}" = c."{cc[i]}"' for i in range(len(cc)))
        orphan = int(run_pg(
            f'SELECT COUNT(*) FROM "{child}" c WHERE NOT EXISTS '
            f'(SELECT 1 FROM "{parent}" p WHERE {join})'
        ).strip() or 0)
        if orphan:
            failures.append(f"FK {name} on {child}: {orphan} orphan rows")
        print(f"FK {child}.{name} -> {parent}: orphans={orphan}")

    if failures:
        print("\nVERIFY FAILED:", file=sys.stderr)
        for f in failures:
            print(" -", f, file=sys.stderr)
        sys.exit(1)
    print("\nVERIFY PASSED")


if __name__ == "__main__":
    main()
