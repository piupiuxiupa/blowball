package apiserver

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lush/blowball/pkg/configsource/configsourcetest"
	"github.com/lush/blowball/pkg/store/dialect"
	mysqlstore "github.com/lush/blowball/pkg/store/mysql"
	"github.com/lush/blowball/pkg/store/testsupport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRunSeedUsesNacosAPIConfiguration(t *testing.T) {
	t.Setenv("BLOWBALL_NACOS_ENABLED", "true")
	t.Setenv("BLOWBALL_NACOS_DATA_ID", "")
	t.Setenv("BLOWBALL_NACOS_GROUP", "")
	t.Setenv("BLOWBALL_NACOS_NAMESPACE_ID", "")
	server := configsourcetest.NewServer(t, "jwt:\n  secret: MAY_LEAK_SECRET_seed\n")
	t.Setenv("BLOWBALL_NACOS_SERVER_ADDR", server.Address())
	err := RunSeed("blowball-api", []string{"-f", "missing-local.yaml", "--username", "seed-test", "--password", "test-password", "--cost", "4"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "mysql.dsn must be non-empty")
	assert.Contains(t, err.Error(), "nacos:public/BLOWBALL/blowball-api.yaml")
	assert.NotContains(t, err.Error(), "MAY_LEAK")
	assert.NotContains(t, err.Error(), "missing-local.yaml")
	assert.Equal(t, []configsourcetest.Request{{DataID: "blowball-api.yaml", Group: "BLOWBALL"}}, server.Queries())
}

func TestRunSeedKeepsLocalFileSelection(t *testing.T) {
	t.Setenv("BLOWBALL_NACOS_ENABLED", "false")
	path := filepath.Join(t.TempDir(), "api.yaml")
	require.NoError(t, os.WriteFile(path, []byte("jwt:\n  secret: seed-test\n"), 0o600))
	err := RunSeed("blowball-api", []string{"-f", path, "--username", "seed-test", "--password", "test-password", "--cost", "4"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "mysql.dsn must be non-empty")
	assert.Contains(t, err.Error(), path)
}

func TestRunSeedNacosFailureDoesNotUseLocalConfig(t *testing.T) {
	t.Setenv("BLOWBALL_NACOS_ENABLED", "true")
	t.Setenv("BLOWBALL_NACOS_DATA_ID", "")
	t.Setenv("BLOWBALL_NACOS_GROUP", "")
	t.Setenv("BLOWBALL_NACOS_NAMESPACE_ID", "")
	server := configsourcetest.NewServer(t, "")
	t.Setenv("BLOWBALL_NACOS_SERVER_ADDR", server.Address())
	path := filepath.Join(t.TempDir(), "api.yaml")
	require.NoError(t, os.WriteFile(path, []byte("jwt:\n  secret: seed-test\n"), 0o600))
	err := RunSeed("blowball-api", []string{"-f", path, "--username", "seed-test", "--password", "test-password", "--cost", "4"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "empty content")
	assert.NotContains(t, err.Error(), path)
}

func TestRunSeedDryRunDoesNotLoadConfiguration(t *testing.T) {
	t.Setenv("BLOWBALL_NACOS_ENABLED", "not-a-boolean")
	err := RunSeed("blowball-api", []string{"-f", "missing-local.yaml", "--username", "seed-test", "--password", "test-password", "--cost", "4", "--dry-run"})
	require.NoError(t, err)
}

func TestRunSeedCreatesUserWithEmptyModelCatalog(t *testing.T) {
	dsn := testsupport.TestDSN("apiserver_seed")
	if dsn == "" {
		t.Skip("MYSQL_TEST_DSN/PG_TEST_DSN not set; skipping seed test")
	}
	backend := dialect.MySQLBackend
	if testsupport.IsPostgres() {
		backend = dialect.PostgresBackend
	}
	store, err := mysqlstore.NewForBackend(backend, dsn)
	require.NoError(t, err)
	ctx := t.Context()
	conn, err := store.DB().Connx(ctx)
	require.NoError(t, err)
	require.NoError(t, store.Dialect().AcquireNamedLock(ctx, conn, "blowball_test_store_schema", 60*time.Second))
	t.Cleanup(func() {
		releaseCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = store.Dialect().ReleaseNamedLock(releaseCtx, conn, "blowball_test_store_schema")
		_ = conn.Close()
		_ = store.Close()
	})
	if testsupport.IsPostgres() {
		testsupport.ResetPostgresSchema(t, dsn)
	} else {
		t.Cleanup(func() {
			for _, table := range []string{"users", "model_catalog_settings", "model_catalog_entries"} {
				_, _ = store.DB().ExecContext(context.Background(), "DROP TABLE IF EXISTS "+table)
			}
		})
		for _, table := range []string{"users", "model_catalog_settings", "model_catalog_entries"} {
			_, err = store.DB().ExecContext(ctx, "DROP TABLE IF EXISTS "+table)
			require.NoError(t, err)
		}
		_, err = store.DB().ExecContext(ctx, `CREATE TABLE users (
			user_id CHAR(36) NOT NULL,
			username VARCHAR(64) NOT NULL,
			password VARCHAR(255) NOT NULL,
			status VARCHAR(16) NOT NULL DEFAULT 'active',
			update_time TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
			create_time TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			PRIMARY KEY (user_id), UNIQUE KEY uk_users_username (username)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`)
		require.NoError(t, err)
		execSeedSQLFile(t, store, "../../migrations/mysql/033_model_catalog.sql")
	}

	path := filepath.Join(t.TempDir(), "api.yaml")
	var body string
	if testsupport.IsPostgres() {
		body = fmt.Sprintf("database:\n  backend: postgres\npostgres:\n  dsn: %q\njwt:\n  secret: seed-test\n", dsn)
	} else {
		body = fmt.Sprintf("mysql:\n  dsn: %q\njwt:\n  secret: seed-test\n", dsn)
	}
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	err = RunSeed("blowball-api", []string{"-f", path, "--username", "seed-empty-catalog", "--password", "test-password", "--cost", "4"})
	require.NoError(t, err)
	user, err := store.GetUserByUsername(ctx, "seed-empty-catalog")
	require.NoError(t, err)
	require.NotNil(t, user)
	assert.Equal(t, "active", user.Status)
}

func TestRunSeedRejectsMigratedModelKeys(t *testing.T) {
	t.Setenv("BLOWBALL_NACOS_ENABLED", "false")
	path := filepath.Join(t.TempDir(), "api.yaml")
	body := `mysql:
  dsn: "user:pass@tcp(127.0.0.1:1)/db"
jwt:
  secret: seed-test
openai:
  default_model: legacy-model
`
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	err := RunSeed("blowball-api", []string{"-f", path, "--username", "seed-test", "--password", "test-password", "--cost", "4"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "model_catalog_settings")
	assert.NotContains(t, err.Error(), "legacy-model")
}

func execSeedSQLFile(t *testing.T, store *mysqlstore.Store, path string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	var statement strings.Builder
	for line := range strings.SplitSeq(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "--") {
			continue
		}
		statement.WriteString(line)
		statement.WriteString("\n")
		if strings.HasSuffix(trimmed, ";") {
			_, err := store.DB().ExecContext(t.Context(), statement.String())
			require.NoError(t, err, path)
			statement.Reset()
		}
	}
	require.Empty(t, strings.TrimSpace(statement.String()), path)
}
