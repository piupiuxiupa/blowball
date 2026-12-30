package mysql

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"testing"
	"time"

	gomysql "github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/model"
)

func boolValue(v bool) *bool { return &v }

func sessionResultViewed(t *testing.T, store *Store, sessionID string) *bool {
	t.Helper()
	var v sql.NullBool
	require.NoError(t, store.db.GetContext(context.Background(), &v,
		`SELECT result_viewed FROM scheduled_sessions WHERE session_id = ?`, sessionID))
	if !v.Valid {
		return nil
	}
	return boolValue(v.Bool)
}

func archivedResultViewed(t *testing.T, store *Store, sessionID string) *bool {
	t.Helper()
	var v sql.NullBool
	require.NoError(t, store.db.GetContext(context.Background(), &v,
		`SELECT result_viewed FROM scheduled_sessions_deleted WHERE session_id = ?`, sessionID))
	if !v.Valid {
		return nil
	}
	return boolValue(v.Bool)
}

func scheduledSessionUpdateTime(t *testing.T, store *Store, sessionID string) time.Time {
	t.Helper()
	var got time.Time
	require.NoError(t, store.db.GetContext(context.Background(), &got,
		`SELECT update_time FROM scheduled_sessions WHERE session_id = ?`, sessionID))
	return got.UTC()
}

func seedScheduledSessionWithResultViewed(t *testing.T, store *Store, scheduled *SessionStore, sessionID, occurrenceID, runID, userID string, viewed *bool, updated time.Time) {
	t.Helper()
	ctx := context.Background()
	sess := scheduledTestSession(sessionID, occurrenceID, runID)
	sess.UserID = userID
	_, err := scheduled.CreateScheduledSession(ctx, sess)
	require.NoError(t, err)
	if viewed == nil {
		_, err = store.db.ExecContext(ctx, `UPDATE scheduled_sessions SET update_time = ? WHERE session_id = ?`,
			updated.UTC(), sessionID)
	} else {
		_, err = store.db.ExecContext(ctx, `UPDATE scheduled_sessions SET result_viewed = ?, update_time = ? WHERE session_id = ?`,
			*viewed, updated.UTC(), sessionID)
	}
	require.NoError(t, err)
}

func TestScheduledSessionResultViewedReadAndAcknowledge(t *testing.T) {
	store, scheduled, cleanup := setupScheduledStore(t)
	defer cleanup()
	ctx := context.Background()
	base := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)

	seedScheduledSessionWithResultViewed(t, store, scheduled, "ss-null", "occ-null", "run-null", "user-1", nil, base)
	seedScheduledSessionWithResultViewed(t, store, scheduled, "ss-false", "occ-false", "run-false", "user-1", boolValue(false), base.Add(time.Hour))
	seedScheduledSessionWithResultViewed(t, store, scheduled, "ss-true", "occ-true", "run-true", "user-1", boolValue(true), base.Add(2*time.Hour))

	wantStates := map[string]*bool{
		"ss-null":  nil,
		"ss-false": boolValue(false),
		"ss-true":  boolValue(true),
	}
	for id, want := range wantStates {
		got, err := scheduled.GetScheduledSessionByID(ctx, id)
		require.NoError(t, err)
		require.NotNil(t, got)
		if want == nil {
			assert.Nil(t, got.ResultViewed, id)
		} else {
			require.NotNil(t, got.ResultViewed, id)
			assert.Equal(t, *want, *got.ResultViewed, id)
		}
	}

	rows, count, err := scheduled.ListScheduledSessions(ctx, "user-1", "task-1", model.HistoryListFilter{Limit: 20})
	require.NoError(t, err)
	require.Equal(t, int64(3), count)
	require.Len(t, rows, 3)
	assert.Equal(t, []string{"ss-true", "ss-false", "ss-null"}, []string{rows[0].SessionID, rows[1].SessionID, rows[2].SessionID})
	require.NotNil(t, rows[0].ResultViewed)
	assert.True(t, *rows[0].ResultViewed)
	require.NotNil(t, rows[1].ResultViewed)
	assert.False(t, *rows[1].ResultViewed)
	assert.Nil(t, rows[2].ResultViewed)

	// NULL is not applicable and never written.
	ack, err := scheduled.MarkScheduledSessionResultViewed(ctx, "user-1", "ss-null")
	assert.False(t, ack)
	assert.ErrorIs(t, err, ErrScheduledResultViewNotApplicable)
	assert.Nil(t, sessionResultViewed(t, store, "ss-null"))
	assert.True(t, scheduledSessionUpdateTime(t, store, "ss-null").Equal(base))

	// FALSE -> TRUE preserves update_time.
	ack, err = scheduled.MarkScheduledSessionResultViewed(ctx, "user-1", "ss-false")
	require.NoError(t, err)
	require.True(t, ack)
	assert.True(t, *sessionResultViewed(t, store, "ss-false"))
	assert.True(t, scheduledSessionUpdateTime(t, store, "ss-false").Equal(base.Add(time.Hour)))

	// TRUE is idempotent and preserves update_time.
	for range 2 {
		ack, err = scheduled.MarkScheduledSessionResultViewed(ctx, "user-1", "ss-false")
		require.NoError(t, err)
		require.True(t, ack)
	}
	ack, err = scheduled.MarkScheduledSessionResultViewed(ctx, "user-1", "ss-true")
	require.NoError(t, err)
	require.True(t, ack)
	assert.True(t, scheduledSessionUpdateTime(t, store, "ss-true").Equal(base.Add(2*time.Hour)))

	// Another owner, a missing ID, and an ordinary-table ID are all not found.
	for _, tc := range []struct {
		userID, sessionID string
	}{
		{"user-2", "ss-null"},
		{"user-2", "ss-false"},
		{"user-1", "missing-session"},
	} {
		ack, err = scheduled.MarkScheduledSessionResultViewed(ctx, tc.userID, tc.sessionID)
		require.NoError(t, err, tc.sessionID)
		assert.False(t, ack, tc.sessionID)
	}
	assert.Nil(t, sessionResultViewed(t, store, "ss-null"), "foreign owner must not mutate NULL")
	_, err = store.db.ExecContext(ctx, `INSERT INTO sessions (session_id, user_id, trace_id) VALUES ('ordinary-1', 'user-1', 'trace-1')`)
	require.NoError(t, err)
	ack, err = scheduled.MarkScheduledSessionResultViewed(ctx, "user-1", "ordinary-1")
	require.NoError(t, err)
	assert.False(t, ack, "ordinary sessions are never looked up")

	// Acknowledgement leaves list ordering and time-range membership intact.
	rows, count, err = scheduled.ListScheduledSessions(ctx, "user-1", "task-1", model.HistoryListFilter{Limit: 20})
	require.NoError(t, err)
	require.Equal(t, int64(3), count)
	require.Len(t, rows, 3)
	assert.Equal(t, []string{"ss-true", "ss-false", "ss-null"}, []string{rows[0].SessionID, rows[1].SessionID, rows[2].SessionID})

	start, end := base.Add(30*time.Minute), base.Add(90*time.Minute)
	rows, count, err = scheduled.ListScheduledSessions(ctx, "user-1", "task-1", model.HistoryListFilter{
		TimeField: "update_time", StartTime: &start, EndTime: &end, Limit: 20,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(1), count)
	require.Len(t, rows, 1)
	assert.Equal(t, "ss-false", rows[0].SessionID)
}

func TestScheduledSessionResultViewedArchiveAndIsolation(t *testing.T) {
	store, scheduled, cleanup := setupScheduledStore(t)
	defer cleanup()
	ctx := context.Background()
	base := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)

	seedScheduledSessionWithResultViewed(t, store, scheduled, "ss-a", "occ-a", "run-a", "user-1", boolValue(false), base)
	seedScheduledSessionWithResultViewed(t, store, scheduled, "ss-b", "occ-b", "run-b", "user-1", boolValue(false), base.Add(time.Minute))
	seedScheduledSessionWithResultViewed(t, store, scheduled, "ss-null", "occ-null", "run-null", "user-1", nil, base.Add(2*time.Minute))
	seedScheduledSessionWithResultViewed(t, store, scheduled, "ss-true", "occ-true", "run-true", "user-1", boolValue(true), base.Add(3*time.Minute))

	// Acknowledging one session never touches another session in the same task.
	ack, err := scheduled.MarkScheduledSessionResultViewed(ctx, "user-1", "ss-a")
	require.NoError(t, err)
	require.True(t, ack)
	assert.True(t, *sessionResultViewed(t, store, "ss-a"))
	assert.False(t, *sessionResultViewed(t, store, "ss-b"))

	require.NoError(t, scheduled.DeleteSession(ctx, "ss-b"))
	require.NoError(t, scheduled.DeleteSession(ctx, "ss-null"))
	require.NoError(t, scheduled.DeleteSession(ctx, "ss-true"))

	require.NotNil(t, archivedResultViewed(t, store, "ss-b"))
	assert.False(t, *archivedResultViewed(t, store, "ss-b"))
	assert.Nil(t, archivedResultViewed(t, store, "ss-null"))
	require.NotNil(t, archivedResultViewed(t, store, "ss-true"))
	assert.True(t, *archivedResultViewed(t, store, "ss-true"))

	require.NotNil(t, sessionResultViewed(t, store, "ss-a"))
	assert.True(t, *sessionResultViewed(t, store, "ss-a"))
}

func TestScheduledSessionResultViewedMigration_ExistingRowsStayNull(t *testing.T) {
	store, scheduled, cleanup := setupScheduledStore(t)
	defer cleanup()
	ctx := context.Background()

	// Simulate the pre-043 schema and seed historical live/archive rows.
	for _, table := range []string{"scheduled_sessions", "scheduled_sessions_deleted"} {
		_, err := store.db.ExecContext(ctx, "ALTER TABLE "+table+" DROP COLUMN result_viewed")
		require.NoError(t, err)
	}
	_, err := store.db.ExecContext(ctx, `INSERT INTO scheduled_sessions
		(session_id, user_id, task_id, occurrence_id, run_id, trace_id)
		VALUES ('ss-legacy-upgrade', 'user-1', 'task-1', 'occ-legacy-upgrade', 'run-legacy-upgrade', 'trace-1')`)
	require.NoError(t, err)
	_, err = store.db.ExecContext(ctx, `INSERT INTO scheduled_sessions_deleted
		(session_id, user_id, task_id, occurrence_id, run_id, trace_id, deletion_id)
		VALUES ('ss-legacy-archived', 'user-1', 'task-1', 'occ-legacy-archived', 'run-legacy-archived', 'trace-1', 'del-legacy')`)
	require.NoError(t, err)

	migration := "../../../migrations/mysql/043_scheduled_session_result_viewed.sql"
	if testBackendIsPostgres() {
		migration = "../../../migrations/postgres/043_scheduled_session_result_viewed.sql"
	}
	execSQLFile(t, store, migration)

	assert.Nil(t, sessionResultViewed(t, store, "ss-legacy-upgrade"), "history must stay NULL after upgrade")
	assert.Nil(t, archivedResultViewed(t, store, "ss-legacy-archived"), "archive history must stay NULL after upgrade")

	got, err := scheduled.GetScheduledSessionByID(ctx, "ss-legacy-upgrade")
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Nil(t, got.ResultViewed)
	rows, count, err := scheduled.ListScheduledSessions(ctx, "user-1", "task-1", model.HistoryListFilter{Limit: 20})
	require.NoError(t, err)
	assert.Equal(t, int64(1), count)
	require.Len(t, rows, 1)
	assert.Nil(t, rows[0].ResultViewed)
}

func installArchiveBarrierTrigger(t *testing.T, store *Store) func() {
	t.Helper()
	ctx := context.Background()
	if testBackendIsPostgres() {
		_, err := store.db.ExecContext(ctx, `DROP TABLE IF EXISTS rv_archive_barrier`)
		require.NoError(t, err)
		_, err = store.db.ExecContext(ctx, `CREATE TABLE rv_archive_barrier (id integer NOT NULL PRIMARY KEY)`)
		require.NoError(t, err)
		_, err = store.db.ExecContext(ctx, `INSERT INTO rv_archive_barrier (id) VALUES (1)`)
		require.NoError(t, err)
		_, err = store.db.ExecContext(ctx, `CREATE OR REPLACE FUNCTION test_block_scheduled_session_archive() RETURNS trigger AS $$
BEGIN
    PERFORM id FROM rv_archive_barrier WHERE id = 1 FOR UPDATE;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql`)
		require.NoError(t, err)
		_, err = store.db.ExecContext(ctx, `CREATE TRIGGER trg_test_block_scheduled_session_archive
BEFORE INSERT ON scheduled_sessions_deleted FOR EACH ROW EXECUTE FUNCTION test_block_scheduled_session_archive()`)
		require.NoError(t, err)
		drop := func() {
			_, _ = store.db.ExecContext(context.Background(), "DROP TRIGGER IF EXISTS trg_test_block_scheduled_session_archive ON scheduled_sessions_deleted")
			_, _ = store.db.ExecContext(context.Background(), "DROP FUNCTION IF EXISTS test_block_scheduled_session_archive()")
			_, _ = store.db.ExecContext(context.Background(), "DROP TABLE IF EXISTS rv_archive_barrier")
		}
		t.Cleanup(drop)
		return drop
	}
	_, err := store.db.ExecContext(ctx, `DROP TABLE IF EXISTS rv_archive_barrier`)
	require.NoError(t, err)
	_, err = store.db.ExecContext(ctx, `CREATE TABLE rv_archive_barrier (id INT NOT NULL PRIMARY KEY) ENGINE=InnoDB`)
	require.NoError(t, err)
	_, err = store.db.ExecContext(ctx, `INSERT INTO rv_archive_barrier (id) VALUES (1)`)
	require.NoError(t, err)
	_, err = store.db.ExecContext(ctx, `CREATE TRIGGER trg_test_block_scheduled_session_archive
BEFORE INSERT ON scheduled_sessions_deleted FOR EACH ROW
SELECT id INTO @rv_archive_barrier FROM rv_archive_barrier WHERE id = 1 FOR UPDATE`)
	require.NoError(t, err)
	drop := func() {
		_, _ = store.db.ExecContext(context.Background(), "DROP TRIGGER IF EXISTS trg_test_block_scheduled_session_archive")
		_, _ = store.db.ExecContext(context.Background(), "DROP TABLE IF EXISTS rv_archive_barrier")
	}
	t.Cleanup(drop)
	return drop
}

// holdArchiveBarrier holds a row lock on rv_archive_barrier until the returned
// release function is called, pausing the archive trigger indefinitely.
func holdArchiveBarrier(t *testing.T, store *Store) func() {
	t.Helper()
	ctx := context.Background()
	conn, err := store.db.Connx(ctx)
	require.NoError(t, err)
	tx, err := conn.BeginTxx(ctx, nil)
	require.NoError(t, err)
	var id int
	require.NoError(t, tx.GetContext(ctx, &id, `SELECT id FROM rv_archive_barrier WHERE id = 1 FOR UPDATE`))
	var once sync.Once
	release := func() {
		once.Do(func() {
			_ = tx.Rollback()
			_ = conn.Close()
		})
	}
	t.Cleanup(release)
	return release
}

func isRowLockConflict(err error) bool {
	var myErr *gomysql.MySQLError
	if errors.As(err, &myErr) {
		return myErr.Number == 3572 // ER_LOCK_NOWAIT
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code == "55P03" // lock_not_available
	}
	return false
}

// waitForScheduledSessionLock blocks until another transaction holds an
// exclusive lock on the live session row (the delete transaction's first step)
// or fails when it never does.
func waitForScheduledSessionLock(t *testing.T, store *Store, sessionID string, timeout time.Duration) {
	t.Helper()
	ctx := context.Background()
	conn, err := store.db.Connx(ctx)
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()

	deadline := time.Now().Add(timeout)
	for {
		tx, err := conn.BeginTxx(ctx, nil)
		require.NoError(t, err)
		var id string
		lockErr := tx.GetContext(ctx, &id,
			`SELECT session_id FROM scheduled_sessions WHERE session_id = ? FOR UPDATE NOWAIT`, sessionID)
		_ = tx.Rollback()
		switch {
		case lockErr == nil:
			// The delete transaction has not taken its source-row lock yet.
		case isRowLockConflict(lockErr):
			return
		case errors.Is(lockErr, sql.ErrNoRows):
			t.Fatalf("session %s was deleted before its source row lock was observed", sessionID)
		default:
			require.NoError(t, lockErr, "unexpected lock probe error")
		}
		if time.Now().After(deadline) {
			t.Fatalf("delete did not lock scheduled session %s within %s", sessionID, timeout)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestScheduledSessionDeleteLocksSourceAgainstConcurrentAcknowledge(t *testing.T) {
	store, scheduled, cleanup := setupScheduledStore(t)
	defer cleanup()
	ctx := context.Background()
	base := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	seedScheduledSessionWithResultViewed(t, store, scheduled, "ss-race", "occ-race", "run-race", "user-1", boolValue(false), base)
	dropTrigger := installArchiveBarrierTrigger(t, store)
	defer dropTrigger()
	releaseBarrier := holdArchiveBarrier(t, store)

	var wg sync.WaitGroup
	var deleteErr error
	wg.Add(1)
	go func() {
		defer wg.Done()
		deleteErr = scheduled.DeleteSession(ctx, "ss-race")
	}()
	defer func() {
		releaseBarrier()
		wg.Wait()
	}()

	// The archive trigger is blocked by the test-held barrier, so the delete
	// transaction cannot commit while we confirm that it holds the source-row
	// lock and then request acknowledgement.
	waitForScheduledSessionLock(t, store, "ss-race", 10*time.Second)

	var ack bool
	var ackErr error
	wg.Add(1)
	go func() {
		defer wg.Done()
		ack, ackErr = scheduled.MarkScheduledSessionResultViewed(ctx, "user-1", "ss-race")
	}()
	releaseBarrier()
	wg.Wait()

	require.NoError(t, deleteErr)
	require.NoError(t, ackErr)
	assert.False(t, ack, "acknowledgement must not succeed against a session being deleted")

	archived := archivedResultViewed(t, store, "ss-race")
	require.NotNil(t, archived)
	assert.False(t, *archived)
	var live int
	require.NoError(t, store.db.GetContext(ctx, &live, `SELECT COUNT(*) FROM scheduled_sessions WHERE session_id = ?`, "ss-race"))
	assert.Zero(t, live)
}

func TestScheduledSessionListFiltersByResultViewedAndCount(t *testing.T) {
	store, scheduled, cleanup := setupScheduledStore(t)
	defer cleanup()
	ctx := context.Background()
	base := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)

	seedScheduledSessionWithResultViewed(t, store, scheduled, "ss-null", "occ-null", "run-null", "user-1", nil, base)
	seedScheduledSessionWithResultViewed(t, store, scheduled, "ss-false", "occ-false", "run-false", "user-1", boolValue(false), base.Add(time.Hour))
	seedScheduledSessionWithResultViewed(t, store, scheduled, "ss-true", "occ-true", "run-true", "user-1", boolValue(true), base.Add(2*time.Hour))
	seedScheduledSessionWithResultViewed(t, store, scheduled, "ss-task2-false", "occ-task2", "run-task2", "user-1", boolValue(false), base.Add(30*time.Minute))
	seedScheduledSessionWithResultViewed(t, store, scheduled, "ss-other-false", "occ-other", "run-other", "user-2", boolValue(false), base.Add(10*time.Minute))

	// Give each session a distinct create_time/task so time_field and task
	// combinations are independently observable. Moving update_time to a
	// placeholder first keeps both PostgreSQL's touch trigger (which fires when
	// NEW.update_time equals OLD) and MySQL's ON UPDATE behavior from rewriting
	// the intended timestamp while another column changes.
	for _, row := range []struct {
		id     string
		taskID string
		create time.Time
		update time.Time
	}{
		{"ss-null", "task-1", base, base},
		{"ss-false", "task-1", base.Add(time.Hour), base.Add(time.Hour)},
		{"ss-true", "task-1", base.Add(2 * time.Hour), base.Add(2 * time.Hour)},
		{"ss-task2-false", "task-2", base.Add(3 * time.Hour), base.Add(30 * time.Minute)},
	} {
		_, err := store.db.ExecContext(ctx, `UPDATE scheduled_sessions
			SET task_id = ?, create_time = ?, update_time = ? WHERE session_id = ?`,
			row.taskID, row.create, row.update.Add(-time.Hour), row.id)
		require.NoError(t, err)
		_, err = store.db.ExecContext(ctx, `UPDATE scheduled_sessions SET update_time = ? WHERE session_id = ?`, row.update, row.id)
		require.NoError(t, err)
	}

	list := func(userID, taskID string, filter model.HistoryListFilter) ([]SessionWithTitle, int64) {
		t.Helper()
		rows, count, err := scheduled.ListScheduledSessions(ctx, userID, taskID, filter)
		require.NoError(t, err)
		return rows, count
	}
	ids := func(rows []SessionWithTitle) []string {
		out := make([]string, 0, len(rows))
		for _, row := range rows {
			out = append(out, row.SessionID)
		}
		return out
	}

	falseRows, count := list("user-1", "task-1", model.HistoryListFilter{ResultViewed: model.ResultViewedFalse, Limit: 20})
	assert.Equal(t, int64(1), count)
	assert.Equal(t, []string{"ss-false"}, ids(falseRows))
	require.NotNil(t, falseRows[0].ResultViewed)
	assert.False(t, *falseRows[0].ResultViewed)

	trueRows, count := list("user-1", "task-1", model.HistoryListFilter{ResultViewed: model.ResultViewedTrue, Limit: 20})
	assert.Equal(t, int64(1), count)
	assert.Equal(t, []string{"ss-true"}, ids(trueRows))
	require.NotNil(t, trueRows[0].ResultViewed)
	assert.True(t, *trueRows[0].ResultViewed)

	nullRows, count := list("user-1", "task-1", model.HistoryListFilter{ResultViewed: model.ResultViewedNull, Limit: 20})
	assert.Equal(t, int64(1), count)
	assert.Equal(t, []string{"ss-null"}, ids(nullRows))
	assert.Nil(t, nullRows[0].ResultViewed)

	allRows, count := list("user-1", "task-1", model.HistoryListFilter{Limit: 20})
	assert.Equal(t, int64(3), count, "omitted viewed filter returns all three states")
	assert.Equal(t, []string{"ss-true", "ss-false", "ss-null"}, ids(allRows))

	ownerRows, count := list("user-1", "", model.HistoryListFilter{ResultViewed: model.ResultViewedFalse, Limit: 20})
	assert.Equal(t, int64(2), count, "owner scoping excludes other users and task filter aggregates owned tasks")
	assert.Equal(t, []string{"ss-false", "ss-task2-false"}, ids(ownerRows))

	// Result-viewed and half-open date filters share the count query.
	start, end := base.Add(30*time.Minute), base.Add(90*time.Minute)
	dateRows, count := list("user-1", "task-1", model.HistoryListFilter{
		TimeField: "update_time", StartTime: &start, EndTime: &end,
		ResultViewed: model.ResultViewedFalse, Limit: 20,
	})
	assert.Equal(t, int64(1), count)
	assert.Equal(t, []string{"ss-false"}, ids(dateRows))

	createStart, createEnd := base.Add(time.Hour), base.Add(3*time.Hour)
	createRows, count := list("user-1", "task-1", model.HistoryListFilter{
		TimeField: "create_time", StartTime: &createStart, EndTime: &createEnd,
		Limit: 20,
	})
	assert.Equal(t, int64(2), count)
	assert.Equal(t, []string{"ss-true", "ss-false"}, ids(createRows), "create_time ordering with update_time as data")
	viewedCreateRows, count := list("user-1", "task-1", model.HistoryListFilter{
		TimeField: "create_time", StartTime: &createStart, EndTime: &createEnd,
		ResultViewed: model.ResultViewedTrue, Limit: 20,
	})
	assert.Equal(t, int64(1), count)
	assert.Equal(t, []string{"ss-true"}, ids(viewedCreateRows))

	pagedRows, count := list("user-1", "task-1", model.HistoryListFilter{
		ResultViewed: model.ResultViewedFalse, Limit: 1, Offset: 5,
	})
	assert.Empty(t, pagedRows)
	assert.Equal(t, int64(1), count, "offset beyond count keeps the exact pre-pagination count")
}
