package mysql

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/store/dialect"
	"github.com/lush/blowball/pkg/store/testsupport"
)

// openTestStore opens the store using the backend selected by MYSQL_TEST_DSN /
// PG_TEST_DSN (MySQL takes precedence when both are set).
func openTestStore(t *testing.T, dsn string) (*Store, error) {
	t.Helper()
	backend := dialect.MySQLBackend
	if testsupport.IsPostgres() {
		backend = dialect.PostgresBackend
	}
	return NewForBackend(backend, dsn)
}

func testBackendIsPostgres() bool { return testsupport.IsPostgres() }

// pgTruncate clears a disposable-PG fixture set (full migration schema is
// already installed in the disposable test database).
func pgTruncate(t *testing.T, store *Store, tables ...string) {
	t.Helper()
	if !testBackendIsPostgres() || len(tables) == 0 {
		return
	}
	_, err := store.db.ExecContext(context.Background(),
		"TRUNCATE TABLE "+strings.Join(tables, ", ")+" RESTART IDENTITY CASCADE")
	require.NoError(t, err)
}
