package mysql

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	gomysql "github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/store/testsupport"
)

var pgCastSuffix = regexp.MustCompile(`::[a-zA-Z0-9_ .\[\]"]+$`)

func schemaBoolColumn(table, col string) bool {
	switch table + "." + col {
	case "context_compactions.anchor_truncated",
		"scheduled_context_compactions.anchor_truncated",
		"model_catalog_entries.thinking", "model_catalog_entries.vision",
		"scheduled_execution_receipts.stop_proof_present",
		"scheduled_sessions.context_compacted", "scheduled_sessions_deleted.context_compacted",
		"scheduled_sessions.result_viewed", "scheduled_sessions_deleted.result_viewed",
		"scheduled_subagent_runs.resume_eligible", "scheduled_tasks.enabled",
		"scheduled_titles.is_manual", "sessions.context_compacted",
		"sessions.last_cite_sources", "sessions_deleted.last_cite_sources",
		"subagent_runs.resume_eligible", "titles.is_manual":
		return true
	}
	return false
}

func expectedPGType(table, col, mysqlType string) string {
	t := strings.ToLower(mysqlType)
	if schemaBoolColumn(table, col) {
		return "boolean"
	}
	if table == "users" && col == "username" {
		return "citext"
	}
	switch {
	case t == "tinyint unsigned":
		return "smallint"
	case strings.HasPrefix(t, "bigint"):
		return "bigint"
	case strings.HasPrefix(t, "int"):
		return "integer"
	case strings.HasPrefix(t, "smallint"):
		return "smallint"
	case strings.HasPrefix(t, "char("):
		return "character varying" + strings.TrimPrefix(t, "char")
	case strings.HasPrefix(t, "varchar("):
		return "character varying" + strings.TrimPrefix(t, "varchar")
	case t == "mediumtext" || t == "longtext" || t == "text":
		return "text"
	case t == "json":
		return "jsonb"
	case t == "timestamp(3)":
		return "timestamp(3) with time zone"
	case t == "timestamp":
		return "timestamp with time zone"
	case t == "datetime(3)":
		return "timestamp(3) without time zone"
	default:
		return t
	}
}

func normalizeDefault(table, col, mysqlType, value string, boolCol bool) string {
	if value == "<NULL>" {
		return "<NULL>"
	}
	v := strings.TrimSpace(value)
	if strings.EqualFold(v, "NULL") {
		return "<NULL>"
	}
	// strip PostgreSQL cast suffix and repeated outer parentheses
	for {
		next := pgCastSuffix.ReplaceAllString(v, "")
		next = strings.TrimSpace(next)
		if strings.HasPrefix(next, "(") && strings.HasSuffix(next, ")") {
			next = strings.TrimSpace(next[1 : len(next)-1])
		}
		if next == v {
			break
		}
		v = next
	}
	lower := strings.ToLower(v)
	if boolCol {
		switch lower {
		case "0", "false", "f":
			return "false"
		case "1", "true", "t":
			return "true"
		}
	}
	if strings.HasPrefix(v, "'") && strings.HasSuffix(v, "'") && len(v) >= 2 {
		v = strings.ReplaceAll(v[1:len(v)-1], "''", "'")
	}
	if lower == "current_timestamp" || lower == "current_timestamp(3)" {
		if boolCol {
			return strings.ToLower(v)
		}
		if strings.EqualFold(v, "current_timestamp(3)") {
			return "CURRENT_TIMESTAMP(3)"
		}
		return "CURRENT_TIMESTAMP"
	}
	return v
}

func TestSchemaTrackComparisonMySQLAndPostgres(t *testing.T) {
	mysqlDSN := os.Getenv("MYSQL_TEST_DSN")
	pgDSN := testsupport.PostgresTestDSN("schema_compare")
	if mysqlDSN == "" || pgDSN == "" {
		t.Skip("both MYSQL_TEST_DSN and PG_TEST_DSN are required for the schema comparison test")
	}
	ctx := context.Background()

	// Build a fresh MySQL database and apply the full MySQL migration track.
	cfg, err := gomysql.ParseDSN(mysqlDSN)
	require.NoError(t, err)
	adminCfg := *cfg
	adminCfg.DBName = ""
	adminDB, err := sql.Open("mysql", adminCfg.FormatDSN())
	require.NoError(t, err)
	defer func() { _ = adminDB.Close() }()
	const schemaDB = "blowball_schema_compare"
	_, err = adminDB.ExecContext(ctx, "DROP DATABASE IF EXISTS `"+schemaDB+"`")
	require.NoError(t, err)
	_, err = adminDB.ExecContext(ctx, "CREATE DATABASE `"+schemaDB+"` DEFAULT CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci")
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = adminDB.ExecContext(context.Background(), "DROP DATABASE IF EXISTS `"+schemaDB+"`") })

	trackCfg := *cfg
	trackCfg.DBName = schemaDB
	trackCfg.MultiStatements = true
	myDB, err := sql.Open("mysql", trackCfg.FormatDSN())
	require.NoError(t, err)
	defer func() { _ = myDB.Close() }()

	root := findSchemaRepoRoot(t)
	files, err := filepath.Glob(filepath.Join(root, "migrations", "mysql", "*.sql"))
	require.NoError(t, err)
	sort.Strings(files)
	for _, file := range files {
		raw, err := os.ReadFile(file)
		require.NoError(t, err)
		if strings.TrimSpace(string(raw)) == "" {
			continue
		}
		_, err = myDB.ExecContext(ctx, string(raw))
		require.NoError(t, err, "apply MySQL migration %s", filepath.Base(file))
	}

	pgDB, err := sql.Open("pgx", pgDSN)
	require.NoError(t, err)
	defer func() { _ = pgDB.Close() }()

	type colInfo struct {
		mysqlType string
		nullable  bool
		def       string
		identity  bool
	}
	myCols := map[string]map[string]colInfo{}
	rows, err := myDB.QueryContext(ctx, `SELECT TABLE_NAME, COLUMN_NAME, COLUMN_TYPE, IS_NULLABLE,
		IFNULL(COLUMN_DEFAULT, '<NULL>'), EXTRA
		FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = ? ORDER BY TABLE_NAME, ORDINAL_POSITION`, schemaDB)
	require.NoError(t, err)
	for rows.Next() {
		var table, col, typ, nullable, def, extra string
		require.NoError(t, rows.Scan(&table, &col, &typ, &nullable, &def, &extra))
		if myCols[table] == nil {
			myCols[table] = map[string]colInfo{}
		}
		identity := strings.Contains(strings.ToLower(extra), "auto_increment")
		boolCol := schemaBoolColumn(table, col)
		myCols[table][col] = colInfo{
			mysqlType: typ,
			nullable:  nullable == "YES",
			def:       normalizeDefault(table, col, typ, def, boolCol),
			identity:  identity,
		}
	}
	require.NoError(t, rows.Err())
	rows.Close()

	pgCols := map[string]map[string]colInfo{}
	rows, err = pgDB.QueryContext(ctx, `SELECT c.relname, a.attname, format_type(a.atttypid, a.atttypmod),
		CASE WHEN a.attnotnull THEN 'NO' ELSE 'YES' END,
		COALESCE(pg_get_expr(d.adbin, d.adrelid), '<NULL>'), a.attidentity
		FROM pg_attribute a
		JOIN pg_class c ON c.oid = a.attrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		LEFT JOIN pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
		WHERE n.nspname = 'public' AND c.relkind = 'r' AND a.attnum > 0 AND NOT a.attisdropped
		ORDER BY c.relname, a.attnum`)
	require.NoError(t, err)
	for rows.Next() {
		var table, col, typ, nullable, def, identity string
		require.NoError(t, rows.Scan(&table, &col, &typ, &nullable, &def, &identity))
		if pgCols[table] == nil {
			pgCols[table] = map[string]colInfo{}
		}
		myType := ""
		if tcols := myCols[table]; tcols != nil {
			myType = tcols[col].mysqlType
		}
		boolCol := schemaBoolColumn(table, col)
		pgCols[table][col] = colInfo{
			mysqlType: typ,
			nullable:  nullable == "YES",
			def:       normalizeDefault(table, col, myType, def, boolCol),
			identity:  identity != "",
		}
	}
	require.NoError(t, rows.Err())
	rows.Close()

	for table, mcols := range myCols {
		pcols, ok := pgCols[table]
		require.True(t, ok, "PostgreSQL is missing table %s", table)
		require.Len(t, pcols, len(mcols), "column count differs for %s", table)
		for col, m := range mcols {
			p, ok := pcols[col]
			require.True(t, ok, "PostgreSQL table %s is missing column %s", table, col)
			wantType := expectedPGType(table, col, m.mysqlType)
			assert.Equal(t, wantType, p.mysqlType, "%s.%s type", table, col)
			assert.Equal(t, m.nullable, p.nullable, "%s.%s nullability", table, col)
			assert.Equal(t, m.identity, p.identity, "%s.%s identity", table, col)
			if !m.identity {
				assert.Equal(t, m.def, p.def, "%s.%s default (mysql=%q pg=%q)", table, col, m.def, p.def)
			}
		}
	}

	// Compare index/unique names and uniqueness (excluding FULLTEXT ngram and
	// the PostgreSQL-only projection table/indexes, whose names differ by design).
	myIndexes := map[string]bool{}
	rows, err = myDB.QueryContext(ctx, `SELECT TABLE_NAME, INDEX_NAME, NON_UNIQUE
		FROM information_schema.STATISTICS
		WHERE TABLE_SCHEMA = ? AND INDEX_TYPE <> 'FULLTEXT'
		GROUP BY TABLE_NAME, INDEX_NAME, NON_UNIQUE`, schemaDB)
	require.NoError(t, err)
	for rows.Next() {
		var table, idx string
		var nonUnique int
		require.NoError(t, rows.Scan(&table, &idx, &nonUnique))
		if idx == "PRIMARY" {
			continue
		}
		myIndexes[table+"|"+idx] = nonUnique == 0
	}
	require.NoError(t, rows.Err())
	rows.Close()
	pgIndexes := map[string]bool{}
	rows, err = pgDB.QueryContext(ctx, `SELECT c.relname, i.relname, x.indisunique
		FROM pg_index x
		JOIN pg_class c ON c.oid = x.indrelid
		JOIN pg_class i ON i.oid = x.indexrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'public' AND c.relname <> 'message_search_projection'`)
	require.NoError(t, err)
	for rows.Next() {
		var table, idx string
		var unique bool
		require.NoError(t, rows.Scan(&table, &idx, &unique))
		if strings.HasSuffix(idx, "_pkey") {
			continue
		}
		pgIndexes[table+"|"+idx] = unique
	}
	require.NoError(t, rows.Err())
	rows.Close()
	for k, unique := range myIndexes {
		v, ok := pgIndexes[k]
		require.True(t, ok, "PostgreSQL is missing index %s", k)
		assert.Equal(t, unique, v, "index uniqueness differs for %s", k)
	}

	// Compare foreign keys (name, table, referenced table, delete action).
	type fkKey struct{ table, name, ref, deleteRule string }
	myFKs := map[fkKey]bool{}
	rows, err = myDB.QueryContext(ctx, `SELECT kcu.TABLE_NAME, kcu.CONSTRAINT_NAME, kcu.REFERENCED_TABLE_NAME, rc.DELETE_RULE
		FROM information_schema.KEY_COLUMN_USAGE kcu
		JOIN information_schema.REFERENTIAL_CONSTRAINTS rc
		  ON rc.CONSTRAINT_SCHEMA = kcu.CONSTRAINT_SCHEMA AND rc.CONSTRAINT_NAME = kcu.CONSTRAINT_NAME
		WHERE kcu.TABLE_SCHEMA = ? AND kcu.REFERENCED_TABLE_NAME IS NOT NULL
		GROUP BY kcu.TABLE_NAME, kcu.CONSTRAINT_NAME, kcu.REFERENCED_TABLE_NAME, rc.DELETE_RULE`, schemaDB)
	require.NoError(t, err)
	for rows.Next() {
		var k fkKey
		require.NoError(t, rows.Scan(&k.table, &k.name, &k.ref, &k.deleteRule))
		myFKs[k] = true
	}
	require.NoError(t, rows.Err())
	rows.Close()
	pgFKs := map[fkKey]bool{}
	rows, err = pgDB.QueryContext(ctx, `SELECT child.relname, con.conname, parent.relname,
		CASE con.confdeltype WHEN 'c' THEN 'CASCADE' WHEN 'r' THEN 'RESTRICT' WHEN 'n' THEN 'SET NULL' WHEN 'd' THEN 'SET DEFAULT' ELSE 'NO ACTION' END
		FROM pg_constraint con
		JOIN pg_class child ON child.oid = con.conrelid
		JOIN pg_class parent ON parent.oid = con.confrelid
		JOIN pg_namespace n ON n.oid = child.relnamespace
		WHERE con.contype = 'f' AND n.nspname = 'public'`)
	require.NoError(t, err)
	for rows.Next() {
		var k fkKey
		require.NoError(t, rows.Scan(&k.table, &k.name, &k.ref, &k.deleteRule))
		pgFKs[k] = true
	}
	require.NoError(t, rows.Err())
	rows.Close()
	assert.Equal(t, myFKs, pgFKs, "foreign key sets differ")
}

func findSchemaRepoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	require.NoError(t, err)
	for i := 0; i < 12; i++ {
		if _, err := os.Stat(filepath.Join(dir, "migrations", "postgres", "040_baseline.sql")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	t.Fatal("could not find repository root")
	return ""
}
