// Package testsupport contains helpers shared by real-database store tests.
// It is only imported from *_test.go files.
package testsupport

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

var (
	mu    sync.Mutex
	cache = map[string]string{}
)

// IsPostgres reports whether tests are running against PostgreSQL. MySQL is
// preferred when both MYSQL_TEST_DSN and PG_TEST_DSN are set so existing
// single-DSN runs keep their historical backend.
func IsPostgres() bool {
	return os.Getenv("MYSQL_TEST_DSN") == "" && os.Getenv("PG_TEST_DSN") != ""
}

// PostgresTestDSN returns a disposable PostgreSQL test database DSN whenever
// PG_TEST_DSN is configured, regardless of MYSQL_TEST_DSN (used by tests that
// compare both backends in one run).
func PostgresTestDSN(key string) string {
	raw := os.Getenv("PG_TEST_DSN")
	if raw == "" {
		return ""
	}
	mu.Lock()
	defer mu.Unlock()
	if dsn, ok := cache[key]; ok {
		return dsn
	}
	dsn, err := provisionPostgres(raw, key)
	if err != nil {
		panic(fmt.Sprintf("testsupport: provision PostgreSQL test database %q: %v", key, err))
	}
	cache[key] = dsn
	return dsn
}

// TestDSN returns the configured test DSN for this test package. For
// PostgreSQL it lazily creates a disposable database, applies the PostgreSQL
// migration track, and returns the DSN for that database. An empty string means
// no test database is configured and callers should skip the test.
func TestDSN(key string) string {
	if dsn := os.Getenv("MYSQL_TEST_DSN"); dsn != "" {
		return dsn
	}
	raw := os.Getenv("PG_TEST_DSN")
	if raw == "" {
		return ""
	}
	mu.Lock()
	defer mu.Unlock()
	if dsn, ok := cache[key]; ok {
		return dsn
	}
	dsn, err := provisionPostgres(raw, key)
	if err != nil {
		panic(fmt.Sprintf("testsupport: provision PostgreSQL test database %q: %v", key, err))
	}
	cache[key] = dsn
	return dsn
}

var dbNameRe = regexp.MustCompile(`(?i)(^|\s)(dbname|database)\s*=\s*[^\s]+`)

func replaceDatabase(raw, dbName string) (string, error) {
	if strings.HasPrefix(raw, "postgres://") || strings.HasPrefix(raw, "postgresql://") {
		u, err := url.Parse(raw)
		if err != nil {
			return "", err
		}
		u.Path = "/" + dbName
		return u.String(), nil
	}
	if dbNameRe.MatchString(raw) {
		return dbNameRe.ReplaceAllString(raw, "${1}dbname="+dbName), nil
	}
	return raw + " dbname=" + dbName, nil
}

func provisionPostgres(raw, key string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	adminCfg, err := pgx.ParseConfig(raw)
	if err != nil {
		return "", fmt.Errorf("parse PG_TEST_DSN: %w", err)
	}
	admin, err := pgx.ConnectConfig(ctx, adminCfg)
	if err != nil {
		// The target database may not exist yet; fall back to the maintenance db.
		fallback := adminCfg.Copy()
		fallback.Database = "postgres"
		admin, err = pgx.ConnectConfig(ctx, fallback)
		if err != nil {
			return "", fmt.Errorf("connect admin: %w", err)
		}
	}
	defer admin.Close(ctx)

	dbName := "blowball_test_" + sanitizeKey(key)
	quoted := pgx.Identifier{dbName}.Sanitize()
	if _, err := admin.Exec(ctx, "DROP DATABASE IF EXISTS "+quoted+" WITH (FORCE)"); err != nil {
		return "", fmt.Errorf("drop old test database: %w", err)
	}
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+quoted+" TEMPLATE template0"); err != nil {
		return "", fmt.Errorf("create test database: %w", err)
	}
	dsn, err := replaceDatabase(raw, dbName)
	if err != nil {
		return "", err
	}

	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return "", fmt.Errorf("parse test dsn: %w", err)
	}
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return "", fmt.Errorf("connect test database: %w", err)
	}
	defer conn.Close(ctx)

	if err := applyMigrations(ctx, conn); err != nil {
		return "", err
	}
	return dsn, nil
}

func migrationFiles() ([]string, error) {
	root, err := findRepoRoot()
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(root, "migrations", "postgres")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", dir, err)
	}
	var files []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
			files = append(files, filepath.Join(dir, e.Name()))
		}
	}
	sort.Strings(files)
	if len(files) == 0 {
		return nil, fmt.Errorf("no migrations found in %s", dir)
	}
	return files, nil
}

func applyMigrations(ctx context.Context, conn *pgx.Conn) error {
	files, err := migrationFiles()
	if err != nil {
		return err
	}
	for _, path := range files {
		rawSQL, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read migration %s: %w", path, err)
		}
		if _, err := conn.PgConn().Exec(ctx, string(rawSQL)).ReadAll(); err != nil {
			return fmt.Errorf("apply %s: %w", filepath.Base(path), err)
		}
	}
	return nil
}

// ResetPostgresSchema restores a clean full migration schema in the disposable
// PostgreSQL test database. Used by tests that exercise the production schema
// rather than an isolated handwritten fixture.
func ResetPostgresSchema(t interface{ Helper() }, dsn string) {
	if !IsPostgres() || dsn == "" {
		return
	}
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		panic(fmt.Sprintf("testsupport: parse test dsn: %v", err))
	}
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		panic(fmt.Sprintf("testsupport: connect test database: %v", err))
	}
	defer conn.Close(ctx)
	rows, err := conn.Query(ctx, "SELECT tablename FROM pg_tables WHERE schemaname = 'public'")
	if err != nil {
		panic(fmt.Sprintf("testsupport: list public tables: %v", err))
	}
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			panic(fmt.Sprintf("testsupport: scan table: %v", err))
		}
		tables = append(tables, name)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		panic(fmt.Sprintf("testsupport: read tables: %v", err))
	}
	if len(tables) > 0 {
		var b strings.Builder
		b.WriteString("DROP TABLE IF EXISTS ")
		for i, name := range tables {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(pgx.Identifier{name}.Sanitize())
		}
		b.WriteString(" CASCADE")
		if _, err := conn.PgConn().Exec(ctx, b.String()).ReadAll(); err != nil {
			panic(fmt.Sprintf("testsupport: drop tables: %v", err))
		}
	}
	if err := applyMigrations(ctx, conn); err != nil {
		panic(fmt.Sprintf("testsupport: reset schema: %v", err))
	}
}

func sanitizeKey(key string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(key) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "default"
	}
	return b.String()
}

func findRepoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for i := 0; i < 12; i++ {
		if _, err := os.Stat(filepath.Join(dir, "migrations", "postgres", "040_baseline.sql")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", fmt.Errorf("could not find repository root from working directory")
}
