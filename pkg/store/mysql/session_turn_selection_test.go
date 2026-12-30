package mysql

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/model"
)

const turnSelectionMigration = "../../../migrations/mysql/038_session_turn_selection.sql"
const citeSourcesMigration = "../../../migrations/mysql/040_session_cite_sources.sql"

// TestSessionTurnSelectionMigration applies 038 and 040 to fresh and populated
// pre-038 schemas: both tables gain the nullable string columns plus a
// non-nullable cite_sources flag, and pre-existing rows keep their defaults.
func TestSessionTurnSelectionMigration(t *testing.T) {
	if testBackendIsPostgres() {
		t.Skip("MySQL migration file test; PostgreSQL migration track is applied by testsupport")
	}
	if _, err := os.Stat(turnSelectionMigration); err != nil {
		t.Fatalf("turn-selection migration is missing: %v", err)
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

			execSQLFile(t, store, turnSelectionMigration)
			execSQLFile(t, store, citeSourcesMigration)

			for _, table := range []string{"sessions", "sessions_deleted"} {
				for _, column := range []string{"last_model", "last_reasoning_effort", "last_output_format"} {
					var nullable int
					require.NoError(t, store.db.GetContext(ctx, &nullable, `SELECT COUNT(*) FROM information_schema.COLUMNS
						WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? AND COLUMN_NAME = ? AND IS_NULLABLE = 'YES'`, table, column))
					assert.Equal(t, 1, nullable, "%s.%s must exist and stay nullable", table, column)
				}
				var citeDefault int
				require.NoError(t, store.db.GetContext(ctx, &citeDefault, `SELECT COUNT(*) FROM information_schema.COLUMNS
					WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? AND COLUMN_NAME = 'last_cite_sources'
					AND IS_NULLABLE = 'NO' AND COLUMN_DEFAULT = '0'`, table))
				assert.Equal(t, 1, citeDefault, "%s.last_cite_sources must be non-nullable and default to false", table)
			}

			if tc.existing {
				for _, row := range []struct{ table, id string }{{"sessions", "existing-live"}, {"sessions_deleted", "existing-archive"}} {
					var selection struct {
						Model           sql.NullString `db:"last_model"`
						ReasoningEffort sql.NullString `db:"last_reasoning_effort"`
						OutputFormat    sql.NullString `db:"last_output_format"`
						CiteSources     bool           `db:"last_cite_sources"`
					}
					require.NoError(t, store.db.GetContext(ctx, &selection,
						"SELECT last_model, last_reasoning_effort, last_output_format, last_cite_sources FROM "+row.table+" WHERE session_id = ?", row.id))
					assert.False(t, selection.Model.Valid, row.table)
					assert.False(t, selection.ReasoningEffort.Valid, row.table)
					assert.False(t, selection.OutputFormat.Valid, row.table)
					assert.False(t, selection.CiteSources, row.table)
				}
			}
		})
	}
}

// TestUpdateSessionTurnSelection exercises the mirror against the real
// schema: values round-trip through GetSessionByID, empty values clear to
// NULL, the write never refreshes update_time, the scheduled view rejects it,
// and the deletion archive carries it.
func TestUpdateSessionTurnSelection(t *testing.T) {
	store, cleanup := setupArchiveTestStore(t)
	defer cleanup()
	ctx := context.Background()

	const sessionID = "dddddddd-0000-7000-8000-000000000001"
	require.NoError(t, store.CreateSession(ctx, model.Session{
		SessionID: sessionID,
		UserID:    "dddddddd-0000-7000-8000-000000000098",
		TraceID:   "dddddddd-0000-7000-8000-000000000099",
	}))
	read := func() *model.Session {
		t.Helper()
		got, err := store.GetSessionByID(ctx, sessionID)
		require.NoError(t, err)
		require.NotNil(t, got)
		return got
	}

	// A row with no recorded turn reads back as unspecified.
	assertTurnSelection(t, read(), nil, nil, nil, false)

	// Park update_time in the past so a mirror-induced refresh would be visible.
	_, err := store.db.ExecContext(ctx, "UPDATE sessions SET update_time = '2020-01-01 00:00:00' WHERE session_id = ?", sessionID)
	require.NoError(t, err)
	before := read()
	require.True(t, before.UpdateTime.Before(time.Now().Add(-24*time.Hour)), "update_time fixture did not take: %s", before.UpdateTime)

	require.NoError(t, store.UpdateSessionTurnSelection(ctx, sessionID, model.TurnSelection{
		Model: "glm-5.3", ReasoningEffort: "high", OutputFormat: "docx", CiteSources: true,
	}))
	after := read()
	assertTurnSelection(t, after, new("glm-5.3"), new("high"), new("docx"), true)
	assert.Equal(t, before.UpdateTime, after.UpdateTime, "the mirror write must not refresh update_time")

	// The scheduled view rejects the write without touching the ordinary row.
	err = store.ForSource(model.SessionSourceScheduled).UpdateSessionTurnSelection(ctx, sessionID, model.TurnSelection{Model: "other-model"})
	require.Error(t, err)
	assertTurnSelection(t, read(), new("glm-5.3"), new("high"), new("docx"), true)

	// The ordinary path does refresh update_time, and the mirror then leaves that value alone.
	require.NoError(t, store.UpdateSessionTime(ctx, sessionID))
	touched := read()
	require.True(t, touched.UpdateTime.After(before.UpdateTime), "UpdateSessionTime must move update_time")

	require.NoError(t, store.UpdateSessionTurnSelection(ctx, sessionID, model.TurnSelection{OutputFormat: "pptx"}))
	cleared := read()
	assertTurnSelection(t, cleared, nil, nil, new("pptx"), false)
	assert.Equal(t, touched.UpdateTime, cleared.UpdateTime, "clearing axes must not refresh update_time either")

	// A vanished session is not an error: there is simply nothing to mirror.
	require.NoError(t, store.UpdateSessionTurnSelection(ctx, "dddddddd-0000-7000-8000-0000000000ff", model.TurnSelection{Model: "glm-5.3"}))

	// Re-enable before deletion so the archive proves true survives, not only false.
	require.NoError(t, store.UpdateSessionTurnSelection(ctx, sessionID, model.TurnSelection{OutputFormat: "pptx", CiteSources: true}))
	assertTurnSelection(t, read(), nil, nil, new("pptx"), true)

	// The deletion archive carries the mirror.
	require.NoError(t, store.DeleteSession(ctx, sessionID))
	var archived struct {
		Model           sql.NullString `db:"last_model"`
		ReasoningEffort sql.NullString `db:"last_reasoning_effort"`
		OutputFormat    sql.NullString `db:"last_output_format"`
		CiteSources     bool           `db:"last_cite_sources"`
	}
	require.NoError(t, store.db.GetContext(ctx, &archived,
		`SELECT last_model, last_reasoning_effort, last_output_format, last_cite_sources FROM sessions_deleted WHERE session_id = ?`, sessionID))
	assert.False(t, archived.Model.Valid)
	assert.False(t, archived.ReasoningEffort.Valid)
	require.True(t, archived.OutputFormat.Valid)
	assert.Equal(t, "pptx", archived.OutputFormat.String)
	assert.True(t, archived.CiteSources)
}

func assertTurnSelection(t *testing.T, sess *model.Session, wantModel, wantEffort, wantFormat *string, wantCite bool) {
	t.Helper()
	assert.Equal(t, wantModel, sess.LastModel)
	assert.Equal(t, wantEffort, sess.LastReasoningEffort)
	assert.Equal(t, wantFormat, sess.LastOutputFormat)
	assert.Equal(t, wantCite, sess.LastCiteSources)
}
