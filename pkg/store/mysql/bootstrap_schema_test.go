package mysql

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	gomysql "github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMySQLBootstrapSnapshotMatchesMigrationTrack(t *testing.T) {
	mysqlDSN := os.Getenv("MYSQL_TEST_DSN")
	if mysqlDSN == "" {
		t.Skip("MYSQL_TEST_DSN not set; skipping MySQL bootstrap parity test")
	}
	ctx := context.Background()
	cfg, err := gomysql.ParseDSN(mysqlDSN)
	require.NoError(t, err)
	adminCfg := *cfg
	adminCfg.DBName = ""
	adminCfg.MultiStatements = false
	adminDB, err := sql.Open("mysql", adminCfg.FormatDSN())
	require.NoError(t, err)

	root := findSchemaRepoRoot(t)
	bootstrapDB := uniqueBootstrapDBName("bb_boot_parity")
	trackDB := uniqueBootstrapDBName("bb_track_parity")
	t.Cleanup(func() {
		for _, name := range []string{bootstrapDB, trackDB} {
			_, err := adminDB.ExecContext(context.Background(), "DROP DATABASE IF EXISTS `"+name+"`")
			assert.NoError(t, err, "drop database %s", name)
		}
		_ = adminDB.Close()
	})
	for _, name := range []string{bootstrapDB, trackDB} {
		_, err := adminDB.ExecContext(ctx, "DROP DATABASE IF EXISTS `"+name+"`")
		require.NoError(t, err)
		_, err = adminDB.ExecContext(ctx, "CREATE DATABASE `"+name+"` DEFAULT CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci")
		require.NoError(t, err)
	}

	openDB := func(name string) *sql.DB {
		dbCfg := *cfg
		dbCfg.DBName = name
		dbCfg.MultiStatements = true
		db, err := sql.Open("mysql", dbCfg.FormatDSN())
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		return db
	}

	bootstrapRaw, err := os.ReadFile(filepath.Join(root, "migrations", "bootstrap", "mysql.sql"))
	require.NoError(t, err)
	bootstrapDBConn := openDB(bootstrapDB)
	_, err = bootstrapDBConn.ExecContext(ctx, string(bootstrapRaw))
	require.NoError(t, err, "apply bootstrap snapshot")

	files, err := filepath.Glob(filepath.Join(root, "migrations", "mysql", "*.sql"))
	require.NoError(t, err)
	sort.Strings(files)
	trackDBConn := openDB(trackDB)
	for _, file := range files {
		raw, err := os.ReadFile(file)
		require.NoError(t, err)
		if strings.TrimSpace(string(raw)) == "" {
			continue
		}
		_, err = trackDBConn.ExecContext(ctx, string(raw))
		require.NoError(t, err, "apply MySQL migration %s", filepath.Base(file))
	}

	want := describeMySQLSchema(t, trackDBConn, trackDB)
	got := describeMySQLSchema(t, bootstrapDBConn, bootstrapDB)
	assert.Equal(t, want, got, "bootstrap snapshot schema must match the ordered migration track")
}

func uniqueBootstrapDBName(prefix string) string {
	var suffix [6]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		panic(err)
	}
	return prefix + "_" + hex.EncodeToString(suffix[:])
}

func describeMySQLSchema(t *testing.T, db *sql.DB, schemaName string) map[string]string {
	t.Helper()
	ctx := context.Background()
	out := map[string]string{}

	rows, err := db.QueryContext(ctx, `SELECT TABLE_NAME, COLUMN_NAME, COLUMN_TYPE, IS_NULLABLE,
		IFNULL(COLUMN_DEFAULT, '<NULL>'), EXTRA
		FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = ? ORDER BY TABLE_NAME, ORDINAL_POSITION`, schemaName)
	require.NoError(t, err)
	for rows.Next() {
		var table, col, typ, nullable, def, extra string
		require.NoError(t, rows.Scan(&table, &col, &typ, &nullable, &def, &extra))
		boolCol := schemaBoolColumn(table, col)
		out["column:"+table+"."+col] = typ + "|" + nullable + "|" + normalizeDefault(table, col, typ, def, boolCol) + "|" + extra
	}
	require.NoError(t, rows.Err())
	rows.Close()

	rows, err = db.QueryContext(ctx, `SELECT TABLE_NAME, INDEX_NAME, NON_UNIQUE, INDEX_TYPE,
		GROUP_CONCAT(COLUMN_NAME ORDER BY SEQ_IN_INDEX)
		FROM information_schema.STATISTICS WHERE TABLE_SCHEMA = ?
		GROUP BY TABLE_NAME, INDEX_NAME, NON_UNIQUE, INDEX_TYPE`, schemaName)
	require.NoError(t, err)
	for rows.Next() {
		var table, index, indexType, columns string
		var nonUnique int
		require.NoError(t, rows.Scan(&table, &index, &nonUnique, &indexType, &columns))
		out["index:"+table+"."+index] = indexType + "|" + boolString(nonUnique == 0) + "|" + columns
	}
	require.NoError(t, rows.Err())
	rows.Close()

	rows, err = db.QueryContext(ctx, `SELECT kcu.TABLE_NAME, kcu.CONSTRAINT_NAME, kcu.REFERENCED_TABLE_NAME, rc.DELETE_RULE,
		GROUP_CONCAT(kcu.COLUMN_NAME ORDER BY kcu.ORDINAL_POSITION)
		FROM information_schema.KEY_COLUMN_USAGE kcu
		JOIN information_schema.REFERENTIAL_CONSTRAINTS rc
		  ON rc.CONSTRAINT_SCHEMA = kcu.CONSTRAINT_SCHEMA AND rc.CONSTRAINT_NAME = kcu.CONSTRAINT_NAME
		WHERE kcu.TABLE_SCHEMA = ? AND kcu.REFERENCED_TABLE_NAME IS NOT NULL
		GROUP BY kcu.TABLE_NAME, kcu.CONSTRAINT_NAME, kcu.REFERENCED_TABLE_NAME, rc.DELETE_RULE`, schemaName)
	require.NoError(t, err)
	for rows.Next() {
		var table, name, ref, rule, columns string
		require.NoError(t, rows.Scan(&table, &name, &ref, &rule, &columns))
		out["fk:"+table+"."+name] = ref + "|" + rule + "|" + columns
	}
	require.NoError(t, rows.Err())
	rows.Close()
	return out
}

func boolString(v bool) string {
	if v {
		return "true"
	}
	return "false"
}

func TestPostgresBootstrapSnapshotMatchesMigrationTrack(t *testing.T) {
	pgDSN := os.Getenv("PG_TEST_DSN")
	if pgDSN == "" {
		t.Skip("PG_TEST_DSN not set; skipping PostgreSQL bootstrap parity test")
	}
	ctx := context.Background()
	adminCfg, err := pgx.ParseConfig(pgDSN)
	require.NoError(t, err)
	admin, err := pgx.ConnectConfig(ctx, adminCfg)
	if err != nil {
		fallback := adminCfg.Copy()
		fallback.Database = "postgres"
		admin, err = pgx.ConnectConfig(ctx, fallback)
	}
	require.NoError(t, err)

	bootstrapDB := uniqueBootstrapDBName("bb_pg_boot_parity")
	trackDB := uniqueBootstrapDBName("bb_pg_track_parity")
	t.Cleanup(func() {
		for _, name := range []string{bootstrapDB, trackDB} {
			quoted := pgx.Identifier{name}.Sanitize()
			_, err := admin.Exec(context.Background(), "DROP DATABASE IF EXISTS "+quoted+" WITH (FORCE)")
			assert.NoError(t, err, "drop database %s", name)
		}
		_ = admin.Close(context.Background())
	})
	for _, name := range []string{bootstrapDB, trackDB} {
		quoted := pgx.Identifier{name}.Sanitize()
		_, err := admin.Exec(ctx, "DROP DATABASE IF EXISTS "+quoted+" WITH (FORCE)")
		require.NoError(t, err)
		_, err = admin.Exec(ctx, "CREATE DATABASE "+quoted+" TEMPLATE template0")
		require.NoError(t, err)
	}

	connect := func(name string) *pgx.Conn {
		dbCfg := adminCfg.Copy()
		dbCfg.Database = name
		conn, err := pgx.ConnectConfig(ctx, dbCfg)
		require.NoError(t, err)
		t.Cleanup(func() { _ = conn.Close(context.Background()) })
		return conn
	}

	root := findSchemaRepoRoot(t)
	bootstrapRaw, err := os.ReadFile(filepath.Join(root, "migrations", "bootstrap", "postgres.sql"))
	require.NoError(t, err)
	bootstrapConn := connect(bootstrapDB)
	_, err = bootstrapConn.PgConn().Exec(ctx, string(bootstrapRaw)).ReadAll()
	require.NoError(t, err, "apply PostgreSQL bootstrap snapshot")

	files, err := filepath.Glob(filepath.Join(root, "migrations", "postgres", "*.sql"))
	require.NoError(t, err)
	sort.Strings(files)
	trackConn := connect(trackDB)
	for _, file := range files {
		raw, err := os.ReadFile(file)
		require.NoError(t, err)
		_, err = trackConn.PgConn().Exec(ctx, string(raw)).ReadAll()
		require.NoError(t, err, "apply PostgreSQL migration %s", filepath.Base(file))
	}

	want := describePostgresSchema(t, trackConn)
	got := describePostgresSchema(t, bootstrapConn)
	assert.Equal(t, want, got, "bootstrap snapshot schema must match the ordered migration track")
}

func describePostgresSchema(t *testing.T, conn *pgx.Conn) map[string]string {
	t.Helper()
	ctx := context.Background()
	_, err := conn.Exec(ctx, "SET search_path = public")
	require.NoError(t, err)
	out := map[string]string{}
	query := func(name, sqlText string) {
		t.Helper()
		rows, err := conn.Query(ctx, sqlText)
		require.NoError(t, err, name)
		defer rows.Close()
		for rows.Next() {
			var key, value string
			require.NoError(t, rows.Scan(&key, &value), name)
			out[name+":"+key] = value
		}
		require.NoError(t, rows.Err(), name)
	}

	query("column", `SELECT c.relname::text || '.' || a.attname::text,
		format_type(a.atttypid, a.atttypmod) || '|' ||
		CASE WHEN a.attnotnull THEN 'NO' ELSE 'YES' END || '|' ||
		COALESCE(pg_get_expr(d.adbin, d.adrelid), '<NULL>') || '|' ||
		a.attidentity::text || '|' || a.attgenerated::text
		FROM pg_attribute a
		JOIN pg_class c ON c.oid = a.attrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		LEFT JOIN pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
		WHERE n.nspname = 'public' AND c.relkind = 'r' AND a.attnum > 0 AND NOT a.attisdropped`)

	query("index", `SELECT c.relname::text || '.' || i.relname::text, pg_get_indexdef(x.indexrelid)
		FROM pg_index x
		JOIN pg_class c ON c.oid = x.indrelid
		JOIN pg_class i ON i.oid = x.indexrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'public'`)

	query("constraint", `SELECT c.relname::text || '.' || con.conname::text,
		con.contype::text || '|' || pg_get_constraintdef(con.oid)
		FROM pg_constraint con
		JOIN pg_class c ON c.oid = con.conrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'public'`)

	query("trigger", `SELECT c.relname::text || '.' || t.tgname::text, pg_get_triggerdef(t.oid)
		FROM pg_trigger t
		JOIN pg_class c ON c.oid = t.tgrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'public' AND NOT t.tgisinternal`)

	query("function", `SELECT p.proname::text || '(' || pg_get_function_identity_arguments(p.oid) || ')',
		pg_get_functiondef(p.oid)
		FROM pg_proc p
		JOIN pg_namespace n ON n.oid = p.pronamespace
		WHERE n.nspname = 'public' AND p.prokind = 'f'
		  AND NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.objid = p.oid AND d.deptype = 'e')`)

	return out
}
