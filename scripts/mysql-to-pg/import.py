#!/usr/bin/env python3
"""Import MySQL-exported COPY files into a PostgreSQL schema.

Usage: import.py EXPORT_DIR

The PostgreSQL schema must already exist (apply migrations/postgres/ first;
this script never creates tables). Environment: standard libpq variables
(PGHOST/PGPORT/PGUSER/PGPASSWORD/PGDATABASE) or nothing for defaults.
Tables are imported in manifest order: users, sessions, scheduled_sessions,
then the remaining tables.
"""

import json
import os
import subprocess
import sys


def psql_cmd():
    return ["psql", "-X", "-q", "-v", "ON_ERROR_STOP=1"]


def main():
    if len(sys.argv) != 2:
        print(__doc__, file=sys.stderr)
        sys.exit(2)
    export_dir = sys.argv[1]
    with open(os.path.join(export_dir, "manifest.json"), encoding="utf-8") as f:
        manifest = json.load(f)
    env = dict(os.environ)
    env["PGTZ"] = "UTC"

    for entry in manifest["tables"]:
        table = entry["table"]
        columns = ", ".join('"' + c["name"].replace('"', '""') + '"' for c in entry["columns"])
        path = os.path.abspath(os.path.join(export_dir, entry["file"]))
        escaped_path = path.replace("'", "''")
        copy_cmd = (
            f'\\copy "{table}" ({columns}) FROM \'{escaped_path}\' '
            "WITH (FORMAT text, NULL '\\N')"
        )
        subprocess.run(psql_cmd() + ["-c", copy_cmd], env=env, check=True)
        print(f"imported {table}: {entry.get('rows', '?')} rows")


if __name__ == "__main__":
    main()