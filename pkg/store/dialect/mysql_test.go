package dialect

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	gomysql "github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMySQLDialectHintsAndPlaceholders(t *testing.T) {
	d := MySQL()
	assert.Equal(t, MySQLBackend, d.Backend())
	assert.Equal(t, "mysql", d.DriverName())
	assert.Equal(t, "SELECT ? WHERE x = ?", d.Rebind("SELECT ? WHERE x = ?"))
	assert.Equal(t, "sessions s USE INDEX (idx_sessions_user_update)",
		d.UseIndex("sessions", "s", "idx_sessions_user_update"))
	assert.Equal(t, "scheduled_tasks USE INDEX (idx_scheduled_tasks_owner_history)",
		d.UseIndex("scheduled_tasks", "", "idx_scheduled_tasks_owner_history"))
	assert.Equal(t, "STRAIGHT_JOIN", d.StraightJoin())
}

func TestMySQLDialectConflictClauses(t *testing.T) {
	d := MySQL()
	assert.Equal(t,
		"INSERT IGNORE INTO messages (session_id, content) VALUES (?, ?)",
		d.InsertIgnoreInto("messages", "(session_id, content)", "(?, ?)", []string{"client_msg_id"}))
	assert.Equal(t, " ON DUPLICATE KEY UPDATE session_id = session_id",
		d.NoOpUpsertClause([]string{"session_id"}, "ON DUPLICATE KEY UPDATE session_id = session_id"))
	assert.Equal(t, " ON DUPLICATE KEY UPDATE title = VALUES(title), trace_id = VALUES(trace_id)",
		d.UpsertUpdateClause([]string{"session_id"},
			[]string{"title = " + d.Excluded("title"), "trace_id = " + d.Excluded("trace_id")}))
	assert.Equal(t, "VALUES(title)", d.Excluded("title"))
	assert.Equal(t, "is_manual", d.TargetColumn("titles", "is_manual"))
}

func TestMySQLDialectDuplicateKeyDetection(t *testing.T) {
	d := MySQL()
	dup := &gomysql.MySQLError{Number: 1062, Message: "Duplicate entry 'x' for key 'sessions.uk_sessions_converted_from_scheduled'"}
	assert.True(t, d.IsDuplicateKey(dup))
	assert.True(t, d.IsDuplicateKeyForConstraint(dup, "uk_sessions_converted_from_scheduled"))
	assert.False(t, d.IsDuplicateKeyForConstraint(dup, "another_constraint"))
	assert.False(t, d.IsDuplicateKey(errors.New("other")))
	assert.False(t, d.IsDuplicateKey(&gomysql.MySQLError{Number: 1064, Message: "syntax"}))
}

func TestMySQLDialectJSONAndReturning(t *testing.T) {
	d := MySQL()
	assert.Equal(t, "", d.ReturningIDClause())
	assert.Equal(t, "JSON_ARRAY()", d.EmptyJSONArray())
	assert.Equal(t, "JSON_VALID(messages.content)", d.JSONValid("messages.content"))
	assert.Equal(t, "JSON_UNQUOTE(JSON_EXTRACT(messages.content, '$.tool_call_id'))",
		d.JSONExtractText("messages.content", "tool_call_id"))
}

type fakeLockConn struct {
	queries []string
	args    [][]any
	result  sql.NullInt64
}

func (f *fakeLockConn) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("not used")
}

func (f *fakeLockConn) GetContext(_ context.Context, dest any, query string, args ...any) error {
	f.queries = append(f.queries, query)
	f.args = append(f.args, append([]any(nil), args...))
	out, ok := dest.(*sql.NullInt64)
	if !ok {
		return errors.New("unexpected dest")
	}
	*out = f.result
	return nil
}

func TestMySQLDialectNamedLocks(t *testing.T) {
	d := MySQL()
	conn := &fakeLockConn{result: sql.NullInt64{Int64: 1, Valid: true}}
	require.NoError(t, d.AcquireNamedLock(context.Background(), conn, "lock-a", 5*time.Second))
	require.Len(t, conn.queries, 1)
	assert.Equal(t, "SELECT GET_LOCK(?, ?)", conn.queries[0])
	assert.Equal(t, []any{"lock-a", 5}, conn.args[0])

	require.NoError(t, d.ReleaseNamedLock(context.Background(), conn, "lock-a"))
	require.Len(t, conn.queries, 2)
	assert.Equal(t, "SELECT RELEASE_LOCK(?)", conn.queries[1])
	assert.Equal(t, []any{"lock-a"}, conn.args[1])

	timeout := &fakeLockConn{result: sql.NullInt64{}}
	assert.ErrorIs(t, d.AcquireNamedLock(context.Background(), timeout, "lock-b", time.Second), ErrLockTimeout)

	granted := &fakeLockConn{result: sql.NullInt64{Int64: 0, Valid: true}}
	assert.ErrorIs(t, d.AcquireNamedLock(context.Background(), granted, "lock-c", time.Second), ErrLockTimeout)
}

type failingTxExecer struct{}

func (failingTxExecer) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("mysql SuppressUpdateTime must not execute SQL")
}

func TestMySQLSuppressUpdateTimeIsNoOp(t *testing.T) {
	require.NoError(t, MySQL().SuppressUpdateTime(context.Background(), failingTxExecer{}))
}
