package mysql

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	gomysql "github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/store/dialect"
	"github.com/lush/blowball/pkg/store/testsupport"
)

// TestCrossBackendTimeAndOrderingComparison runs only when both MYSQL_TEST_DSN
// and PG_TEST_DSN are configured. It inserts the same rows into both backends
// and compares the timestamps read back and the ORDER BY results (sessions by
// update_time DESC/session_id DESC, model catalog by sort_order/name).
func TestCrossBackendTimeAndOrderingComparison(t *testing.T) {
	mysqlDSN := os.Getenv("MYSQL_TEST_DSN")
	pgDSN := testsupport.PostgresTestDSN("store_cross_backend")
	if mysqlDSN == "" || pgDSN == "" {
		t.Skip("both MYSQL_TEST_DSN and PG_TEST_DSN are required for the cross-backend comparison")
	}

	ctx := context.Background()
	cfg, err := gomysql.ParseDSN(mysqlDSN)
	require.NoError(t, err)
	adminCfg := *cfg
	adminCfg.DBName = ""
	adminDB, err := sql.Open("mysql", adminCfg.FormatDSN())
	require.NoError(t, err)
	defer func() { _ = adminDB.Close() }()
	const crossDB = "blowball_cross_backend"
	_, err = adminDB.ExecContext(ctx, "DROP DATABASE IF EXISTS `"+crossDB+"`")
	require.NoError(t, err)
	_, err = adminDB.ExecContext(ctx, "CREATE DATABASE `"+crossDB+"` DEFAULT CHARACTER SET utf8mb4")
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = adminDB.ExecContext(context.Background(), "DROP DATABASE IF EXISTS `"+crossDB+"`") })
	crossCfg := *cfg
	crossCfg.DBName = crossDB
	myStore, err := New(crossCfg.FormatDSN())
	require.NoError(t, err)
	defer func() { _ = myStore.Close() }()
	_, err = myStore.db.ExecContext(ctx, `CREATE TABLE users (
		user_id VARCHAR(64) PRIMARY KEY, username VARCHAR(64) NOT NULL, password VARCHAR(255) NOT NULL,
		status VARCHAR(16) NOT NULL DEFAULT 'active',
		update_time TIMESTAMP(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
		create_time TIMESTAMP(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3))`)
	require.NoError(t, err)
	_, err = myStore.db.ExecContext(ctx, `CREATE TABLE sessions (
		session_id CHAR(36) PRIMARY KEY, user_id CHAR(36) NOT NULL, trace_id CHAR(36) NOT NULL,
		context_compacted TINYINT(1) NOT NULL DEFAULT 0,
		update_time TIMESTAMP(3) NOT NULL, create_time TIMESTAMP(3) NOT NULL,
		KEY idx_sessions_user_update (user_id, update_time DESC, session_id DESC),
		KEY idx_sessions_user_create (user_id, create_time DESC, session_id DESC))`)
	require.NoError(t, err)
	_, err = myStore.db.ExecContext(ctx, `CREATE TABLE titles (
		session_id CHAR(36) PRIMARY KEY, title VARCHAR(128) NOT NULL, trace_id CHAR(36) NOT NULL,
		is_manual TINYINT(1) NOT NULL DEFAULT 0,
		update_time TIMESTAMP(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
		create_time TIMESTAMP(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3))`)
	require.NoError(t, err)
	_, err = myStore.db.ExecContext(ctx, `CREATE TABLE model_catalog_entries (
		name VARCHAR(128) PRIMARY KEY, display VARCHAR(128) NOT NULL DEFAULT '',
		max_context_tokens INT UNSIGNED NOT NULL, max_completion_tokens INT UNSIGNED NOT NULL,
		thinking TINYINT(1) NOT NULL, vision TINYINT(1) NOT NULL DEFAULT 0,
		sort_order INT NOT NULL DEFAULT 0)`)
	require.NoError(t, err)

	pgStore, err := NewForBackend(dialect.PostgresBackend, pgDSN)
	require.NoError(t, err)
	defer func() { _ = pgStore.Close() }()
	testsupport.ResetPostgresSchema(t, pgDSN)

	stores := map[string]*Store{"mysql": myStore, "postgres": pgStore}
	for name, st := range stores {
		_, err := st.db.ExecContext(ctx, "INSERT INTO users (user_id, username, password) VALUES (?, ?, ?)", "u1", "u1", "hash")
		require.NoError(t, err, name)
		for i, row := range []struct {
			id      string
			updated time.Time
		}{
			{"bbbbbbbb-0000-7000-8000-000000000001", time.Date(2026, 1, 2, 3, 4, 5, 123000000, time.UTC)},
			{"aaaaaaaa-0000-7000-8000-000000000001", time.Date(2026, 1, 2, 3, 4, 5, 123000000, time.UTC)},
			{"cccccccc-0000-7000-8000-000000000001", time.Date(2026, 1, 3, 3, 4, 5, 456000000, time.UTC)},
		} {
			_, err := st.db.ExecContext(ctx, `INSERT INTO sessions
				(session_id, user_id, trace_id, context_compacted, update_time, create_time)
				VALUES (?, 'u1', ?, FALSE, ?, ?)`, row.id, "trace-1", row.updated, row.updated.Add(-time.Hour))
			require.NoError(t, err, "%s session %d", name, i)
		}
		for i, nameRow := range []struct {
			name  string
			order int
		}{{"beta", 20}, {"alpha", 20}, {"zeta", -10}} {
			_, err := st.db.ExecContext(ctx, `INSERT INTO model_catalog_entries
				(name, display, max_context_tokens, max_completion_tokens, thinking, sort_order)
				VALUES (?, ?, 1000, 100, FALSE, ?)`, nameRow.name, nameRow.name, nameRow.order)
			require.NoError(t, err, "%s entry %d", name, i)
		}
	}

	myRows, _, err := myStore.ListSessionsWithTitle(ctx, "u1", modelHistoryFilter())
	require.NoError(t, err)
	pgRows, _, err := pgStore.ListSessionsWithTitle(ctx, "u1", modelHistoryFilter())
	require.NoError(t, err)
	mysqlSessions := myRows
	pgSessions := pgRows
	require.Len(t, mysqlSessions, 3)
	require.Len(t, pgSessions, 3)
	for i := range mysqlSessions {
		assert.Equal(t, mysqlSessions[i].SessionID, pgSessions[i].SessionID, "session ordering #%d", i)
		assert.True(t, mysqlSessions[i].UpdateTime.UTC().Equal(pgSessions[i].UpdateTime.UTC()),
			"update_time #%d mysql=%s pg=%s", i, mysqlSessions[i].UpdateTime.UTC(), pgSessions[i].UpdateTime.UTC())
		assert.True(t, mysqlSessions[i].CreateTime.UTC().Equal(pgSessions[i].CreateTime.UTC()),
			"create_time #%d mysql=%s pg=%s", i, mysqlSessions[i].CreateTime.UTC(), pgSessions[i].CreateTime.UTC())
	}
	assert.Equal(t, []string{"cccccccc-0000-7000-8000-000000000001", "bbbbbbbb-0000-7000-8000-000000000001", "aaaaaaaa-0000-7000-8000-000000000001"},
		[]string{mysqlSessions[0].SessionID, mysqlSessions[1].SessionID, mysqlSessions[2].SessionID})

	var mysqlNames, pgNames []string
	require.NoError(t, myStore.db.SelectContext(ctx, &mysqlNames, "SELECT name FROM model_catalog_entries ORDER BY sort_order, name"))
	require.NoError(t, pgStore.db.SelectContext(ctx, &pgNames, "SELECT name FROM model_catalog_entries ORDER BY sort_order, name"))
	assert.Equal(t, mysqlNames, pgNames)
	assert.Equal(t, []string{"zeta", "alpha", "beta"}, pgNames)
}

func modelHistoryFilter() model.HistoryListFilter {
	return model.HistoryListFilter{Limit: 20}
}
