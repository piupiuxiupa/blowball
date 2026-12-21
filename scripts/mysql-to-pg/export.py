#!/usr/bin/env python3
"""Export MySQL business tables as PostgreSQL COPY text files.

Usage: export.py [OUTPUT_DIR]

Environment: MYSQL_HOST MYSQL_PORT MYSQL_USER MYSQL_PASSWORD MYSQL_DATABASE
(defaults 127.0.0.1:3306 root "" blowball).

Schema is never exported: the PostgreSQL schema must be created by applying
migrations/postgres/ first. Data is ordered by primary key and tables are
exported in FK-friendly order (users, sessions, scheduled_sessions first, then
the remaining tables). manifest.json records the exact column order and table
order consumed by import.py and verify.py.
"""

import json
import os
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

ORDERED_PREFIX = ["users", "sessions", "scheduled_sessions"]


def mysql_cmd(sql):
    return [
        "mysql", "--protocol=TCP",
        "-h", os.environ.get("MYSQL_HOST", "127.0.0.1"),
        "-P", os.environ.get("MYSQL_PORT", "3306"),
        "-u", os.environ.get("MYSQL_USER", "root"),
        "--default-character-set=utf8mb4", "--batch", "--raw", "--skip-column-names",
        os.environ.get("MYSQL_DATABASE", "blowball"),
        "-e", "SET time_zone = '+00:00'; " + sql,
    ]


def run_mysql(sql):
    env = dict(os.environ)
    env["MYSQL_PWD"] = os.environ.get("MYSQL_PASSWORD", "")
    out = subprocess.check_output(mysql_cmd(sql), env=env)
    return out.decode("utf-8")


def run_pg(sql):
    env = dict(os.environ)
    env["PGTZ"] = "UTC"
    cmd = ["psql", "-X", "-q", "-A", "-t", "-v", "ON_ERROR_STOP=1", "-F", "\t"]
    if os.environ.get("PG_DSN"):
        cmd.append(os.environ["PG_DSN"])
    cmd += ["-c", sql]
    return subprocess.check_output(cmd, env=env).decode("utf-8")


def fetch_pg_columns():
    cols = {}
    for line in run_pg(
        "SELECT table_name, column_name FROM information_schema.columns "
        "WHERE table_schema = 'public' ORDER BY table_name, ordinal_position"
    ).split("\n"):
        if not line:
            continue
        table, column = line.split("\t")
        cols.setdefault(table, []).append(column)
    return cols


def escape_copy(value):
    return (
        value.replace("\\", "\\\\")
        .replace("\t", "\\t")
        .replace("\n", "\\n")
        .replace("\r", "\\r")
    )


def copy_field(table, column, value):
    if value is None:
        return r"\N"
    if (table, column) in BOOL_COLS:
        return "t" if value else "f"
    if isinstance(value, (dict, list)):
        return escape_copy(json.dumps(value, ensure_ascii=False, sort_keys=True, separators=(",", ":")))
    if isinstance(value, bool):
        return "true" if value else "false"
    if isinstance(value, (int, float)):
        return str(value)
    return escape_copy(str(value))


def main():
    out_dir = sys.argv[1] if len(sys.argv) > 1 else "mysql-export"
    os.makedirs(out_dir, exist_ok=True)

    tables = [row[0] for row in (
        line.split("\t") for line in run_mysql(
            "SELECT TABLE_NAME FROM information_schema.TABLES "
            "WHERE TABLE_SCHEMA = DATABASE() AND TABLE_TYPE = 'BASE TABLE'"
        ).splitlines() if line
    )]
    cols_by_table = {}
    for line in run_mysql(
        "SELECT TABLE_NAME, COLUMN_NAME, DATA_TYPE FROM information_schema.COLUMNS "
        "WHERE TABLE_SCHEMA = DATABASE() ORDER BY TABLE_NAME, ORDINAL_POSITION"
    ).splitlines():
        if not line:
            continue
        table, column, dtype = line.split("\t")
        cols_by_table.setdefault(table, []).append({"name": column, "type": dtype})
    pks = {}
    for line in run_mysql(
        "SELECT TABLE_NAME, COLUMN_NAME FROM information_schema.STATISTICS "
        "WHERE TABLE_SCHEMA = DATABASE() AND INDEX_NAME = 'PRIMARY' "
        "ORDER BY TABLE_NAME, SEQ_IN_INDEX"
    ).splitlines():
        if not line:
            continue
        table, column = line.split("\t")
        pks.setdefault(table, []).append(column)

    ordered = [t for t in ORDERED_PREFIX if t in tables]
    ordered += [t for t in tables if t not in ordered]
    pg_cols = fetch_pg_columns()

    manifest = {"tables": []}
    for table in ordered:
        cols = cols_by_table[table]
        target = set(pg_cols.get(table, []))
        if not target:
            raise RuntimeError(f"{table}: table missing from PostgreSQL schema; apply migrations/postgres/ first")
        missing = [c for c in pg_cols[table] if c not in {col["name"] for col in cols}]
        if missing:
            raise RuntimeError(f"{table}: PostgreSQL columns missing from MySQL: {missing}")
        skipped = [c["name"] for c in cols if c["name"] not in target]
        if skipped:
            print(f"skipping source-only columns in {table}: {', '.join(skipped)}")
        cols = [c for c in cols if c["name"] in target]
        col_names = [c["name"] for c in cols]
        pk = pks.get(table, [])
        select_list = ", ".join("`" + c.replace("`", "``") + "`" for c in col_names)
        order_by = ", ".join("`" + c.replace("`", "``") + "`" for c in pk) if pk else "1"
        sql = f"SELECT JSON_ARRAY({select_list}) FROM `{table}` ORDER BY {order_by}"
        lines = [line for line in run_mysql(sql).split("\n") if line]
        path = os.path.join(out_dir, table + ".tsv")
        with open(path, "w", encoding="utf-8") as f:
            for line in lines:
                if not line:
                    continue
                row = json.loads(line)
                if len(row) != len(col_names):
                    raise RuntimeError(f"{table}: expected {len(col_names)} columns, got {len(row)}")
                f.write("\t".join(copy_field(table, col_names[i], row[i]) for i in range(len(col_names))) + "\n")
        manifest["tables"].append({
            "table": table,
            "columns": cols,
            "primary_key": pk,
            "file": table + ".tsv",
            "rows": len(lines),
        })
        print(f"exported {table}: {len(lines)} rows -> {path}")

    with open(os.path.join(out_dir, "manifest.json"), "w", encoding="utf-8") as f:
        json.dump(manifest, f, ensure_ascii=False, indent=2)
    print(f"wrote {out_dir}/manifest.json with {len(manifest['tables'])} tables")


if __name__ == "__main__":
    main()