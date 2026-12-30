package mysql

import (
	"context"
	"database/sql"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const conversionMigration = "../../../migrations/mysql/032_scheduled_session_conversion.sql"

func TestScheduledSessionConversionMigration(t *testing.T) {
	if testBackendIsPostgres() {
		t.Skip("MySQL migration file test; PostgreSQL migration track is applied by testsupport")
	}
	if _, err := os.Stat(conversionMigration); err != nil {
		t.Fatalf("conversion migration is missing: %v", err)
	}
	dsn := testDSN()
	if dsn == "" {
		t.Skip("MYSQL_TEST_DSN not set; skipping MySQL-backed migration test")
	}

	for _, tc := range []struct {
		name     string
		existing bool
	}{
		{name: "fresh schema"},
		{name: "existing schema", existing: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, err := openTestStore(t, dsn)
			require.NoError(t, err)
			lockTestSchema(t, store)
			ctx := context.Background()
			defer func() {
				_, _ = store.db.ExecContext(ctx, "DROP TABLE IF EXISTS sessions_deleted")
				_, _ = store.db.ExecContext(ctx, "DROP TABLE IF EXISTS sessions")
				_ = store.Close()
			}()
			_, _ = store.db.ExecContext(ctx, "DROP TABLE IF EXISTS sessions_deleted")
			_, _ = store.db.ExecContext(ctx, "DROP TABLE IF EXISTS sessions")

			for _, query := range []string{
				`CREATE TABLE sessions (
					session_id CHAR(36) NOT NULL PRIMARY KEY,
					user_id CHAR(36) NOT NULL,
					trace_id CHAR(36) NOT NULL,
					context_compacted TINYINT(1) NOT NULL DEFAULT 0,
					update_time TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
					create_time TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
				) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
				`CREATE TABLE sessions_deleted (
					session_id CHAR(36) NOT NULL PRIMARY KEY,
					user_id CHAR(36) NOT NULL,
					trace_id CHAR(36) NOT NULL,
					update_time TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
					create_time TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
					deleted_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
					deletion_id CHAR(36) NOT NULL
				) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
			} {
				_, err = store.db.ExecContext(ctx, query)
				require.NoError(t, err)
			}
			if tc.existing {
				_, err = store.db.ExecContext(ctx, `INSERT INTO sessions (session_id, user_id, trace_id) VALUES ('existing-live', 'user-1', 'trace-1')`)
				require.NoError(t, err)
				_, err = store.db.ExecContext(ctx, `INSERT INTO sessions_deleted (session_id, user_id, trace_id, deletion_id) VALUES ('existing-archive', 'user-1', 'trace-1', 'deletion-1')`)
				require.NoError(t, err)
			}

			execSQLFile(t, store, conversionMigration)

			for _, table := range []string{"sessions", "sessions_deleted"} {
				var columnCount int
				require.NoError(t, store.db.GetContext(ctx, &columnCount, `SELECT COUNT(*) FROM information_schema.COLUMNS
					WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? AND COLUMN_NAME = 'converted_from_scheduled_session_id'`, table))
				assert.Equal(t, 1, columnCount, table)
			}
			for _, tc := range []struct {
				table      string
				uniqueKeys int
			}{
				{table: "sessions", uniqueKeys: 1},
				{table: "sessions_deleted", uniqueKeys: 0},
			} {
				var uniqueKeys int
				require.NoError(t, store.db.GetContext(ctx, &uniqueKeys, `SELECT COUNT(DISTINCT INDEX_NAME) FROM information_schema.STATISTICS
					WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? AND COLUMN_NAME = 'converted_from_scheduled_session_id' AND NON_UNIQUE = 0`, tc.table))
				assert.Equal(t, tc.uniqueKeys, uniqueKeys, tc.table)
			}

			if tc.existing {
				for _, row := range []struct{ table, id string }{{"sessions", "existing-live"}, {"sessions_deleted", "existing-archive"}} {
					var source sql.NullString
					require.NoError(t, store.db.GetContext(ctx, &source, "SELECT converted_from_scheduled_session_id FROM "+row.table+" WHERE session_id = ?", row.id))
					assert.False(t, source.Valid, row.table)
				}
			}

			_, err = store.db.ExecContext(ctx, `INSERT INTO sessions (session_id, user_id, trace_id) VALUES
				('ordinary-1', 'user-1', 'trace-1'), ('ordinary-2', 'user-1', 'trace-1')`)
			require.NoError(t, err, "multiple ordinary NULL mappings must be allowed")
			_, err = store.db.ExecContext(ctx, `INSERT INTO sessions (session_id, user_id, trace_id, converted_from_scheduled_session_id) VALUES
				('converted-1', 'user-1', 'trace-1', 'scheduled-source')`)
			require.NoError(t, err)
			_, err = store.db.ExecContext(ctx, `INSERT INTO sessions (session_id, user_id, trace_id, converted_from_scheduled_session_id) VALUES
				('converted-2', 'user-1', 'trace-1', 'scheduled-source')`)
			require.Error(t, err, "live conversion mappings must be unique")
			_, err = store.db.ExecContext(ctx, `INSERT INTO sessions_deleted (session_id, user_id, trace_id, deletion_id, converted_from_scheduled_session_id) VALUES
				('archived-1', 'user-1', 'trace-1', 'deletion-1', 'scheduled-source'),
				('archived-2', 'user-1', 'trace-1', 'deletion-2', 'scheduled-source')`)
			require.NoError(t, err, "archives must not retain the live unique constraint")
		})
	}
}
