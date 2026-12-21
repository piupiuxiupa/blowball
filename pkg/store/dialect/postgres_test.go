package dialect

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPostgresRebind(t *testing.T) {
	d := Postgres()
	assert.Equal(t, PostgresBackend, d.Backend())
	assert.Equal(t, "pgx", d.DriverName())
	assert.Equal(t, "SELECT $1, $2 WHERE x = $3", d.Rebind("SELECT ?, ? WHERE x = ?"))
	assert.Equal(t, "SELECT '?' AS q, $1", d.Rebind("SELECT '?' AS q, ?"))
	assert.Equal(t, "SELECT 'it''s ?' AS q, $1", d.Rebind("SELECT 'it''s ?' AS q, ?"))
	assert.Equal(t, "SELECT \"?\" FROM t WHERE a = $1 -- ? comment", d.Rebind("SELECT \"?\" FROM t WHERE a = ? -- ? comment"))
	assert.Equal(t, "SELECT $1 /* ? */", d.Rebind("SELECT ? /* ? */"))
}

func TestPostgresHintsAndClauses(t *testing.T) {
	d := Postgres()
	assert.Equal(t, "sessions s", d.UseIndex("sessions", "s", "idx_sessions_user_update"))
	assert.Equal(t, "scheduled_tasks", d.UseIndex("scheduled_tasks", "", "idx_scheduled_tasks_owner_history"))
	assert.Equal(t, "JOIN", d.StraightJoin())

	assert.Equal(t, "INSERT INTO messages (session_id, content) VALUES ($1, $2) ON CONFLICT (client_msg_id) DO NOTHING",
		d.InsertIgnoreInto("messages", "(session_id, content)", "($1, $2)", []string{"client_msg_id"}))
	assert.Equal(t, " ON CONFLICT (task_id, scheduled_for) DO NOTHING",
		d.NoOpUpsertClause([]string{"task_id", "scheduled_for"}, "ON DUPLICATE KEY UPDATE occurrence_id = occurrence_id"))
	assert.Equal(t, " ON CONFLICT DO NOTHING",
		d.NoOpUpsertClause(nil, "ON DUPLICATE KEY UPDATE session_id = session_id"))
	assert.Equal(t, " ON CONFLICT (session_id) DO UPDATE SET title = EXCLUDED.title, trace_id = EXCLUDED.trace_id",
		d.UpsertUpdateClause([]string{"session_id"},
			[]string{"title = " + d.Excluded("title"), "trace_id = " + d.Excluded("trace_id")}))
	assert.Equal(t, "EXCLUDED.title", d.Excluded("title"))
	assert.Equal(t, "titles.is_manual", d.TargetColumn("titles", "is_manual"))
	assert.Equal(t, " RETURNING id", d.ReturningIDClause())
}

func TestPostgresJSONAndDuplicateKey(t *testing.T) {
	d := Postgres()
	assert.Equal(t, "'[]'::jsonb", d.EmptyJSONArray())
	assert.Equal(t, "(messages.content IS JSON)", d.JSONValid("messages.content"))
	assert.Equal(t,
		"(CASE WHEN messages.content IS JSON THEN (messages.content::jsonb ->> 'tool_call_id') END)",
		d.JSONExtractText("messages.content", "tool_call_id"))

	dup := &pgconn.PgError{Code: "23505", ConstraintName: "uk_sessions_converted_from_scheduled"}
	assert.True(t, d.IsDuplicateKey(dup))
	assert.True(t, d.IsDuplicateKeyForConstraint(dup, "uk_sessions_converted_from_scheduled"))
	assert.False(t, d.IsDuplicateKeyForConstraint(dup, "other"))
	assert.False(t, d.IsDuplicateKey(errors.New("other")))
	assert.False(t, d.IsDuplicateKey(&pgconn.PgError{Code: "23503"}))
}

type fakePGConn struct {
	queries []string
	args    [][]any
	results []error
}

func (f *fakePGConn) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	f.queries = append(f.queries, query)
	f.args = append(f.args, append([]any(nil), args...))
	var err error
	if len(f.results) > 0 {
		err = f.results[0]
		f.results = f.results[1:]
	}
	return nil, err
}

func (f *fakePGConn) GetContext(context.Context, any, string, ...any) error {
	return errors.New("not used")
}

func TestPostgresNamedLocks(t *testing.T) {
	d := Postgres()
	conn := &fakePGConn{}
	require.NoError(t, d.AcquireNamedLock(context.Background(), conn, "lock-a", 5*time.Second))
	require.Len(t, conn.queries, 3)
	assert.Equal(t, "SET lock_timeout = '5000ms'", conn.queries[0])
	assert.Equal(t, "SELECT pg_advisory_lock($1)", conn.queries[1])
	assert.Equal(t, []any{namedLockKey("lock-a")}, conn.args[1])
	assert.Equal(t, "RESET lock_timeout", conn.queries[2])

	require.NoError(t, d.ReleaseNamedLock(context.Background(), conn, "lock-a"))
	require.Len(t, conn.queries, 4)
	assert.Equal(t, "SELECT pg_advisory_unlock($1)", conn.queries[3])
	assert.Equal(t, []any{namedLockKey("lock-a")}, conn.args[3])

	timeout := &fakePGConn{results: []error{nil, &pgconn.PgError{Code: "55P03"}, nil}}
	assert.ErrorIs(t, d.AcquireNamedLock(context.Background(), timeout, "lock-b", time.Second), ErrLockTimeout)
	require.Len(t, timeout.queries, 3)
	assert.Equal(t, "RESET lock_timeout", timeout.queries[2])

	other := &fakePGConn{results: []error{nil, errors.New("boom"), nil}}
	assert.ErrorContains(t, d.AcquireNamedLock(context.Background(), other, "lock-c", time.Second), "boom")
}

type fakeSuppressTx struct {
	queries []string
}

func (f *fakeSuppressTx) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	f.queries = append(f.queries, query)
	return nil, nil
}

func TestPostgresSuppressUpdateTime(t *testing.T) {
	tx := &fakeSuppressTx{}
	require.NoError(t, Postgres().SuppressUpdateTime(context.Background(), tx))
	assert.Equal(t, []string{"SELECT set_config('blowball.suppress_update_time', 'on', true)"}, tx.queries)
}
