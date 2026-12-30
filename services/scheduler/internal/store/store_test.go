package store

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/schedule"
	"github.com/lush/blowball/pkg/scheduledcontract"
	"github.com/lush/blowball/pkg/store/dialect"
	"github.com/lush/blowball/pkg/store/testsupport"
)

func setupStore(t *testing.T) (*Store, func()) {
	t.Helper()
	dsn := testsupport.TestDSN("scheduler_store")
	if dsn == "" {
		t.Skip("MYSQL_TEST_DSN/PG_TEST_DSN not set; skipping scheduler store test")
	}
	backend := dialect.MySQLBackend
	if testsupport.IsPostgres() {
		backend = dialect.PostgresBackend
	}
	st, err := NewForBackend(backend, dsn)
	require.NoError(t, err)
	lockSchedulerTestSchema(t, st)
	ctx := context.Background()
	if testsupport.IsPostgres() {
		testsupport.ResetPostgresSchema(t, dsn)
		return st, func() { _ = st.Close() }
	}
	for _, tbl := range []string{"scheduled_task_runs", "scheduled_tasks"} {
		_, _ = st.db.ExecContext(ctx, "DROP TABLE IF EXISTS "+tbl)
	}
	execSQLFile(t, st, "../../../../migrations/mysql/026_scheduled_agent_tasks.sql")
	execSQLFile(t, st, "../../../../migrations/mysql/027_scheduled_service_fields.sql")
	// Match the Scheduler-owned portion of 035 without requiring unrelated tables.
	_, err = st.db.ExecContext(ctx, `ALTER TABLE scheduled_tasks
		DROP INDEX idx_scheduled_tasks_owner_history,
		ADD INDEX idx_scheduled_tasks_owner_history (user_id, deleted_at, create_time DESC, task_id DESC),
		ADD INDEX idx_scheduled_tasks_owner_update_history (user_id, deleted_at, update_time DESC, task_id DESC)`)
	require.NoError(t, err)
	_, err = st.db.ExecContext(ctx, `ALTER TABLE scheduled_task_runs
		DROP INDEX idx_scheduled_task_history,
		ADD INDEX idx_scheduled_task_history (task_id, user_id, scheduled_for DESC, id DESC)`)
	require.NoError(t, err)
	cleanup := func() {
		_, _ = st.db.ExecContext(ctx, "DROP TABLE IF EXISTS scheduled_task_runs")
		_, _ = st.db.ExecContext(ctx, "DROP TABLE IF EXISTS scheduled_tasks")
		_ = st.Close()
	}
	return st, cleanup
}

const schedulerTestSchemaLock = "blowball_test_store_schema"

func lockSchedulerTestSchema(t *testing.T, st *Store) {
	t.Helper()
	ctx := context.Background()
	conn, err := st.db.Connx(ctx)
	require.NoError(t, err)
	require.NoError(t, st.db.d.AcquireNamedLock(ctx, conn, schedulerTestSchemaLock, 60*time.Second), "could not acquire the test schema lock")
	t.Cleanup(func() {
		releaseCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = st.db.d.ReleaseNamedLock(releaseCtx, conn, schedulerTestSchemaLock)
		_ = conn.Close()
	})
}

func execSQLFile(t *testing.T, st *Store, path string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	var stmt strings.Builder
	for line := range strings.SplitSeq(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "--") {
			continue
		}
		stmt.WriteString(line)
		stmt.WriteString("\n")
		if strings.HasSuffix(trimmed, ";") {
			if _, err := st.db.ExecContext(context.Background(), stmt.String()); err != nil {
				t.Fatalf("apply %s: %v\nstatement: %s", path, err, stmt.String())
			}
			stmt.Reset()
		}
	}
}

func seedTask(t *testing.T, st *Store, rule schedule.Rule, next time.Time, mutate func(*model.ScheduledTask)) *model.ScheduledTask {
	t.Helper()
	task := &model.ScheduledTask{
		TaskID: uuid.NewString(), UserID: "user-1", Name: "task", Prompt: "do it",
		SessionMode: model.ScheduledSessionNew, Enabled: true, Revision: 1,
	}
	task.SetSchedule(rule)
	task.NextRunAt = &next
	if mutate != nil {
		mutate(task)
	}
	require.NoError(t, st.CreateTask(context.Background(), task))
	return task
}

func cronRule() schedule.Rule {
	return schedule.Rule{Type: schedule.TypeCron, Expression: "* * * * *", Timezone: "UTC"}
}

func TestListTasksTimeFilterPaginationAndCount(t *testing.T) {
	st, cleanup := setupStore(t)
	defer cleanup()
	ctx := context.Background()
	next := time.Unix(1_000, 0).UTC()
	fixtures := []struct {
		taskID  string
		userID  string
		created int64
		updated int64
		deleted bool
	}{
		{taskID: "task-a", userID: "user-1", created: 100, updated: 500},
		{taskID: "task-b", userID: "user-1", created: 400, updated: 400},
		{taskID: "task-c", userID: "user-1", created: 300, updated: 300},
		{taskID: "task-d", userID: "user-1", created: 300, updated: 300},
		{taskID: "task-e", userID: "user-1", created: 450, updated: 100, deleted: true},
		{taskID: "task-other", userID: "user-2", created: 475, updated: 550},
	}
	for _, fixture := range fixtures {
		seedTask(t, st, cronRule(), next, func(task *model.ScheduledTask) {
			task.TaskID, task.UserID = fixture.taskID, fixture.userID
		})
		_, err := st.db.ExecContext(ctx, `UPDATE scheduled_tasks SET create_time = ?, update_time = ?, deleted_at = ? WHERE task_id = ?`,
			time.Unix(fixture.created, 0).UTC(), time.Unix(fixture.updated, 0).UTC(), (*time.Time)(nil), fixture.taskID)
		require.NoError(t, err)
		if fixture.deleted {
			_, err = st.db.ExecContext(ctx, `UPDATE scheduled_tasks SET deleted_at = '2000-01-01 00:00:00' WHERE task_id = ?`, fixture.taskID)
			require.NoError(t, err)
		}
	}

	list := func(filter model.HistoryListFilter) ([]model.ScheduledTask, int64) {
		t.Helper()
		tasks, count, err := st.ListTasks(ctx, "user-1", filter)
		require.NoError(t, err)
		return tasks, count
	}
	ids := func(tasks []model.ScheduledTask) []string {
		out := make([]string, 0, len(tasks))
		for _, task := range tasks {
			out = append(out, task.TaskID)
		}
		return out
	}

	tasks, count := list(model.HistoryListFilter{Limit: 4})
	assert.Equal(t, []string{"task-b", "task-d", "task-c", "task-a"}, ids(tasks))
	assert.Equal(t, int64(4), count, "soft-deleted and other-owner tasks are excluded")

	tasks, count = list(model.HistoryListFilter{TimeField: "update_time", Limit: 4})
	assert.Equal(t, []string{"task-a", "task-b", "task-d", "task-c"}, ids(tasks))
	assert.Equal(t, int64(4), count)

	start, end := new(time.Unix(200, 0).UTC()), new(time.Unix(450, 0).UTC())
	tasks, count = list(model.HistoryListFilter{TimeField: "create_time", StartTime: start, EndTime: end, Limit: 2})
	assert.Equal(t, []string{"task-b", "task-d"}, ids(tasks))
	assert.Equal(t, int64(3), count)

	tasks, count = list(model.HistoryListFilter{TimeField: "create_time", StartTime: start, EndTime: end, Limit: 2, Offset: 3})
	assert.Empty(t, tasks)
	assert.Equal(t, int64(3), count)

	tasks, count = list(model.HistoryListFilter{TimeField: "create_time", StartTime: new(time.Unix(300, 0).UTC()), Limit: 20})
	assert.Equal(t, []string{"task-b", "task-d", "task-c"}, ids(tasks))
	assert.Equal(t, int64(3), count)

	tasks, count = list(model.HistoryListFilter{TimeField: "create_time", EndTime: new(time.Unix(300, 0).UTC()), Limit: 20})
	assert.Equal(t, []string{"task-a"}, ids(tasks))
	assert.Equal(t, int64(1), count)
}

func TestListOccurrencesTimeFilterPaginationAndCount(t *testing.T) {
	st, cleanup := setupStore(t)
	defer cleanup()
	ctx := context.Background()
	next := time.Unix(1_000, 0).UTC()
	for _, taskID := range []string{"task-a", "task-b"} {
		seedTask(t, st, cronRule(), next, func(task *model.ScheduledTask) { task.TaskID = taskID })
	}
	_, err := st.db.ExecContext(ctx, `UPDATE scheduled_tasks SET deleted_at = '2000-01-01 00:00:00' WHERE task_id = 'task-a'`)
	require.NoError(t, err)
	// Production's slot uniqueness prevents same-task timestamp ties. Remove it
	// only in this isolated fixture to exercise the list's defensive id ordering.
	if testsupport.IsPostgres() {
		_, err = st.db.ExecContext(ctx, `ALTER TABLE scheduled_task_runs DROP CONSTRAINT uk_scheduled_task_slot`)
	} else {
		_, err = st.db.ExecContext(ctx, `ALTER TABLE scheduled_task_runs DROP INDEX uk_scheduled_task_slot`)
	}
	require.NoError(t, err)

	addRun := func(id, taskID, userID string, scheduledFor int64) {
		t.Helper()
		_, err := st.db.ExecContext(ctx, `INSERT INTO scheduled_task_runs
			(occurrence_id, task_id, user_id, revision, snapshot_json, scheduled_for, run_id, session_id, session_mode, status)
			VALUES (?, ?, ?, 1, '{}', ?, ?, ?, 'new', 'succeeded')`,
			"occ-"+id, taskID, userID, time.Unix(scheduledFor, 0).UTC(), "run-"+id, "session-"+id)
		require.NoError(t, err)
	}
	addRun("a", "task-a", "user-1", 100)
	addRun("b", "task-a", "user-1", 200)
	addRun("c", "task-a", "user-1", 300)
	addRun("d", "task-a", "user-1", 300)
	addRun("e", "task-a", "user-1", 400)
	addRun("other-task", "task-b", "user-1", 500)
	addRun("other-owner", "task-a", "user-2", 600)

	list := func(filter model.HistoryListFilter) ([]model.ScheduledTaskRun, int64) {
		t.Helper()
		runs, count, err := st.ListOccurrences(ctx, "user-1", "task-a", filter)
		require.NoError(t, err)
		return runs, count
	}
	ids := func(runs []model.ScheduledTaskRun) []string {
		out := make([]string, 0, len(runs))
		for _, run := range runs {
			out = append(out, run.OccurrenceID)
		}
		return out
	}

	runs, count := list(model.HistoryListFilter{Limit: 2})
	assert.Equal(t, []string{"occ-e", "occ-d"}, ids(runs), "scheduled_for ties use internal id DESC")
	assert.Equal(t, int64(5), count, "deleted task history remains readable; other task/owner rows are excluded")

	start, end := new(time.Unix(200, 0).UTC()), new(time.Unix(400, 0).UTC())
	runs, count = list(model.HistoryListFilter{TimeField: "scheduled_for", StartTime: start, EndTime: end, Limit: 2})
	assert.Equal(t, []string{"occ-d", "occ-c"}, ids(runs))
	assert.Equal(t, int64(3), count)

	runs, count = list(model.HistoryListFilter{StartTime: start, EndTime: end, Limit: 2, Offset: 3})
	assert.Empty(t, runs)
	assert.Equal(t, int64(3), count)

	runs, count = list(model.HistoryListFilter{StartTime: new(time.Unix(300, 0).UTC()), Limit: 20})
	assert.Equal(t, []string{"occ-e", "occ-d", "occ-c"}, ids(runs))
	assert.Equal(t, int64(3), count)

	runs, count = list(model.HistoryListFilter{EndTime: new(time.Unix(300, 0).UTC()), Limit: 20})
	assert.Equal(t, []string{"occ-b", "occ-a"}, ids(runs))
	assert.Equal(t, int64(2), count)
}

func TestMaterializeCoalescesMissedCronSlots(t *testing.T) {
	st, cleanup := setupStore(t)
	defer cleanup()
	ctx := context.Background()
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	old := now.Add(-10 * time.Minute)
	task := seedTask(t, st, cronRule(), old, nil)

	runs, err := st.MaterializeTasks(ctx, now, 10)
	require.NoError(t, err)
	require.Len(t, runs, 1, "all missed slots coalesce to the earliest saved slot")
	assert.Equal(t, old.UTC(), runs[0].ScheduledFor.UTC())
	assert.Equal(t, model.ScheduledRunPending, runs[0].Status)
	assert.Equal(t, string(model.SessionSourceScheduled), runs[0].SessionSource)
	assert.NotEmpty(t, runs[0].SessionID)

	loaded, err := st.GetTaskInternal(ctx, task.TaskID)
	require.NoError(t, err)
	require.NotNil(t, loaded.NextRunAt)
	assert.True(t, loaded.NextRunAt.After(now), "cron advances strictly after now")

	again, err := st.MaterializeTasks(ctx, now, 10)
	require.NoError(t, err)
	assert.Empty(t, again)
}

func TestMaterializeUniqueSlotUnderConcurrency(t *testing.T) {
	st, cleanup := setupStore(t)
	defer cleanup()
	ctx := context.Background()
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	seedTask(t, st, cronRule(), now.Add(-time.Minute), nil)

	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			_, _ = st.MaterializeTasks(ctx, now, 10)
		})
	}
	wg.Wait()

	var n int
	require.NoError(t, st.db.GetContext(ctx, &n, "SELECT COUNT(*) FROM scheduled_task_runs"))
	assert.Equal(t, 1, n, "the unique (task_id, scheduled_for) slot admits one occurrence")
}

func TestMaterializeAtClearsNextRunAndNeverReplays(t *testing.T) {
	st, cleanup := setupStore(t)
	defer cleanup()
	ctx := context.Background()
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	task := seedTask(t, st, schedule.Rule{
		Type: schedule.TypeAt, RunAt: now.Add(-time.Minute).Format(time.RFC3339), Timezone: "UTC",
	}, now.Add(-time.Minute), nil)

	runs, err := st.MaterializeTasks(ctx, now, 10)
	require.NoError(t, err)
	require.Len(t, runs, 1)
	loaded, err := st.GetTaskInternal(ctx, task.TaskID)
	require.NoError(t, err)
	assert.Nil(t, loaded.NextRunAt, "a consumed at is cleared and never replayed")

	again, err := st.MaterializeTasks(ctx, now, 10)
	require.NoError(t, err)
	assert.Empty(t, again)
}

func TestMaterializeOverlapHoldAndLegacyPolicy(t *testing.T) {
	st, cleanup := setupStore(t)
	defer cleanup()
	ctx := context.Background()
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)

	// Overlap: an active non-terminal occurrence exists.
	overlapTask := seedTask(t, st, cronRule(), now.Add(-time.Minute), nil)
	_, err := st.MaterializeTasks(ctx, now, 10)
	require.NoError(t, err)
	// Re-arm the slot and materialize again while the first is pending.
	_, err = st.db.ExecContext(ctx, "UPDATE scheduled_tasks SET next_run_at = ? WHERE task_id = ?", now.Add(-time.Second), overlapTask.TaskID)
	require.NoError(t, err)
	runs, err := st.MaterializeTasks(ctx, now, 10)
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, model.ScheduledRunSkipped, runs[0].Status)
	assert.Equal(t, model.ScheduledReasonTaskOverlap, runs[0].Reason)

	// Hold: a task-level hold skips every later slot.
	holdTask := seedTask(t, st, cronRule(), now.Add(-time.Minute), func(t *model.ScheduledTask) {
		t.BlockedReason = model.ScheduledReasonResultUnknown
	})
	require.NoError(t, st.SetHold(ctx, holdTask.TaskID, "held-occurrence", model.ScheduledReasonResultUnknown, now))
	runs, err = st.MaterializeTasks(ctx, now, 10)
	require.NoError(t, err)
	var held *model.ScheduledTaskRun
	for i := range runs {
		if runs[i].TaskID == holdTask.TaskID {
			held = &runs[i]
		}
	}
	require.NotNil(t, held)
	assert.Equal(t, model.ScheduledRunSkipped, held.Status)
	assert.Equal(t, model.ScheduledReasonExecutionUncertain, held.Reason)

	// Legacy existing-session policy never executes.
	legacyTask := seedTask(t, st, cronRule(), now.Add(-time.Minute), func(t *model.ScheduledTask) {
		t.SessionMode = model.ScheduledSessionExisting
		t.SessionID = new("legacy-session")
	})
	runs, err = st.MaterializeTasks(ctx, now, 10)
	require.NoError(t, err)
	var legacy *model.ScheduledTaskRun
	for i := range runs {
		if runs[i].TaskID == legacyTask.TaskID {
			legacy = &runs[i]
		}
	}
	require.NotNil(t, legacy)
	assert.Equal(t, model.ScheduledRunSkipped, legacy.Status)
	assert.Equal(t, model.ScheduledSessionPolicyMigrationReason, legacy.Reason)
}

func TestClaimRunBoundedRetriesThenExhausted(t *testing.T) {
	st, cleanup := setupStore(t)
	defer cleanup()
	ctx := context.Background()
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	seedTask(t, st, cronRule(), now.Add(-time.Minute), nil)
	runs, err := st.MaterializeTasks(ctx, now, 10)
	require.NoError(t, err)
	require.Len(t, runs, 1)
	occ := runs[0]

	for attempt := 1; attempt <= 3; attempt++ {
		claimed, ok, err := st.ClaimRun(ctx, occ.OccurrenceID, now, 30*time.Second, 3)
		require.NoError(t, err)
		require.True(t, ok, "attempt %d", attempt)
		assert.Equal(t, attempt, claimed.AttemptCount)
		ok, err = st.MarkLaunching(ctx, occ.OccurrenceID, claimed.ClaimToken, now, 30*time.Second)
		require.NoError(t, err)
		require.True(t, ok)
		ok, err = st.ScheduleRetry(ctx, occ.OccurrenceID, claimed.ClaimToken, model.ScheduledReasonAdmission, "boom", now)
		require.NoError(t, err)
		require.True(t, ok)
	}

	claimable, err := st.ListClaimableRuns(ctx, now, 10, 3)
	require.NoError(t, err)
	assert.Empty(t, claimable, "the persistent attempt budget is exhausted")

	exhausted, err := st.ListExhaustedRuns(ctx, 3, 10)
	require.NoError(t, err)
	require.Len(t, exhausted, 1)
	ok, err := st.FinishExhausted(ctx, exhausted[0].OccurrenceID,
		model.ScheduledRunError, model.ScheduledReasonStartRejected, "budget exhausted", now)
	require.NoError(t, err)
	assert.True(t, ok)
}

func TestAuthorizeStartGrantAndPauseRace(t *testing.T) {
	st, cleanup := setupStore(t)
	defer cleanup()
	ctx := context.Background()
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	task := seedTask(t, st, cronRule(), now.Add(-time.Minute), nil)
	runs, err := st.MaterializeTasks(ctx, now, 10)
	require.NoError(t, err)
	require.Len(t, runs, 1)
	occ := runs[0]

	claimed, ok, err := st.ClaimRun(ctx, occ.OccurrenceID, now, 30*time.Second, 3)
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = st.MarkLaunching(ctx, occ.OccurrenceID, claimed.ClaimToken, now, 30*time.Second)
	require.NoError(t, err)
	require.True(t, ok)

	grant, err := st.AuthorizeStart(ctx, occ.OccurrenceID, occ.RunID, occ.SessionID, claimed.AttemptCount, 3, "worker-a", now, 10*time.Minute)
	require.NoError(t, err)
	assert.Equal(t, uint64(3), grant.Generation)
	assert.Equal(t, now.UTC(), grant.StartedAt.UTC())
	assert.Equal(t, now.Add(10*time.Minute).UTC(), grant.Deadline.UTC())

	// Idempotent retry returns the SAME grant.
	again, err := st.AuthorizeStart(ctx, occ.OccurrenceID, occ.RunID, occ.SessionID, claimed.AttemptCount, 3, "worker-a", now.Add(time.Minute), 10*time.Minute)
	require.NoError(t, err)
	assert.Equal(t, grant.StartedAt.UTC(), again.StartedAt.UTC())

	// A different generation is fenced.
	_, err = st.AuthorizeStart(ctx, occ.OccurrenceID, occ.RunID, occ.SessionID, claimed.AttemptCount, 4, "worker-b", now, 10*time.Minute)
	assert.ErrorIs(t, err, ErrGrantFenced)

	// Pause wins a subsequent startup race.
	paused := seedTask(t, st, cronRule(), now.Add(-time.Minute), nil)
	pausedRuns, err := st.MaterializeTasks(ctx, now, 10)
	require.NoError(t, err)
	var pausedOcc *model.ScheduledTaskRun
	for i := range pausedRuns {
		if pausedRuns[i].TaskID == paused.TaskID {
			pausedOcc = &pausedRuns[i]
		}
	}
	require.NotNil(t, pausedOcc)
	claimed2, ok, err := st.ClaimRun(ctx, pausedOcc.OccurrenceID, now, 30*time.Second, 3)
	require.NoError(t, err)
	require.True(t, ok)
	_, err = st.MarkLaunching(ctx, pausedOcc.OccurrenceID, claimed2.ClaimToken, now, 30*time.Second)
	require.NoError(t, err)
	require.NoError(t, st.PauseTask(ctx, paused.TaskID, model.ScheduledReasonTaskPaused, now))
	_, err = st.AuthorizeStart(ctx, pausedOcc.OccurrenceID, pausedOcc.RunID, pausedOcc.SessionID, claimed2.AttemptCount, 1, "worker", now, 10*time.Minute)
	assert.ErrorIs(t, err, ErrTaskUnavailable)

	// Delete wins the same race.
	_, err = st.DeleteTask(ctx, task.UserID, task.TaskID, now)
	require.NoError(t, err)
	_, err = st.AuthorizeStart(ctx, occ.OccurrenceID, occ.RunID, occ.SessionID, claimed.AttemptCount, 3, "worker", now, 10*time.Minute)
	assert.ErrorIs(t, err, ErrTaskUnavailable)
}

func TestExecutionHoldSetAndCASClear(t *testing.T) {
	st, cleanup := setupStore(t)
	defer cleanup()
	ctx := context.Background()
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	task := seedTask(t, st, cronRule(), now.Add(-time.Minute), nil)
	require.NoError(t, st.SetHold(ctx, task.TaskID, "occ-1", model.ScheduledReasonResultUnknown, now))
	loaded, err := st.GetTaskInternal(ctx, task.TaskID)
	require.NoError(t, err)
	assert.Equal(t, "occ-1", loaded.ExecutionHoldOccurrenceID)

	ok, err := st.ClearHold(ctx, task.TaskID, "occ-other")
	require.NoError(t, err)
	assert.False(t, ok, "a non-matching stop proof cannot clear the hold")

	holdTask := seedTask(t, st, cronRule(), now.Add(-time.Minute), func(t *model.ScheduledTask) {
		t.BlockedReason = model.ScheduledReasonResultUnknown
	})
	require.NoError(t, st.SetHold(ctx, holdTask.TaskID, "occ-1", model.ScheduledReasonResultUnknown, now))
	runs, err := st.MaterializeTasks(ctx, now, 10)
	require.NoError(t, err)
	var held *model.ScheduledTaskRun
	for i := range runs {
		if runs[i].TaskID == holdTask.TaskID {
			held = &runs[i]
		}
	}
	require.NotNil(t, held)
	assert.Equal(t, model.ScheduledRunSkipped, held.Status)

	ok, err = st.ClearHold(ctx, holdTask.TaskID, "occ-1")
	require.NoError(t, err)
	assert.True(t, ok)
	loaded, err = st.GetTaskInternal(ctx, holdTask.TaskID)
	require.NoError(t, err)
	assert.Empty(t, loaded.ExecutionHoldOccurrenceID)
}

func TestFinishOccurrenceIsIdempotentAndStaleSafe(t *testing.T) {
	st, cleanup := setupStore(t)
	defer cleanup()
	ctx := context.Background()
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	seedTask(t, st, cronRule(), now.Add(-time.Minute), nil)
	runs, err := st.MaterializeTasks(ctx, now, 10)
	require.NoError(t, err)
	occ := runs[0]

	ok, err := st.FinishOccurrence(ctx, occ.OccurrenceID, model.ScheduledRunSucceeded, "", "", 2, now)
	require.NoError(t, err)
	require.True(t, ok)

	// A stale projection cannot overwrite the terminal fact.
	ok, err = st.FinishOccurrence(ctx, occ.OccurrenceID, model.ScheduledRunError, "late", "", 1, now)
	require.NoError(t, err)
	assert.False(t, ok)
	// Repeating the same terminal fact is idempotent.
	ok, err = st.FinishOccurrence(ctx, occ.OccurrenceID, model.ScheduledRunSucceeded, "", "", 2, now)
	require.NoError(t, err)
	assert.True(t, ok)

	loaded, err := st.GetOccurrence(ctx, occ.OccurrenceID)
	require.NoError(t, err)
	assert.Equal(t, model.ScheduledRunSucceeded, loaded.Status)
	assert.Equal(t, uint64(2), loaded.TerminalReceiptGeneration)
}

func TestUpdateTaskRevisionCASHoldPreserved(t *testing.T) {
	st, cleanup := setupStore(t)
	defer cleanup()
	ctx := context.Background()
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	task := seedTask(t, st, cronRule(), now, nil)
	require.NoError(t, st.SetHold(ctx, task.TaskID, "occ-1", model.ScheduledReasonResultUnknown, now))

	task.Name = "renamed"
	next, err := st.UpdateTask(ctx, task, 1)
	require.NoError(t, err)
	assert.Equal(t, int64(2), next)

	loaded, err := st.GetTaskInternal(ctx, task.TaskID)
	require.NoError(t, err)
	assert.Equal(t, "renamed", loaded.Name)
	assert.Equal(t, int64(2), loaded.Revision)
	assert.Equal(t, "occ-1", loaded.ExecutionHoldOccurrenceID, "server-owned hold survives config edits")

	_, err = st.UpdateTask(ctx, task, 1)
	assert.ErrorIs(t, err, scheduledcontract.ErrRevisionConflict)
}

func TestDeleteTaskCancelsUnstartedKeepsStarted(t *testing.T) {
	st, cleanup := setupStore(t)
	defer cleanup()
	ctx := context.Background()
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	task := seedTask(t, st, cronRule(), now.Add(-time.Minute), nil)
	runs, err := st.MaterializeTasks(ctx, now, 10)
	require.NoError(t, err)
	require.Len(t, runs, 1)
	started := runs[0]

	// Give the occurrence a start grant (started content must survive).
	claimed, ok, err := st.ClaimRun(ctx, started.OccurrenceID, now, 30*time.Second, 3)
	require.NoError(t, err)
	require.True(t, ok)
	_, err = st.MarkLaunching(ctx, started.OccurrenceID, claimed.ClaimToken, now, 30*time.Second)
	require.NoError(t, err)
	_, err = st.AuthorizeStart(ctx, started.OccurrenceID, started.RunID, started.SessionID, claimed.AttemptCount, 1, "worker", now, 10*time.Minute)
	require.NoError(t, err)

	// A second, unstarted occurrence exists for the same task.
	_, err = st.db.ExecContext(ctx, "UPDATE scheduled_tasks SET next_run_at = ? WHERE task_id = ?", now.Add(-time.Second), task.TaskID)
	require.NoError(t, err)
	// Bypass overlap by inserting directly.
	_, err = st.db.ExecContext(ctx, `INSERT INTO scheduled_task_runs
		(occurrence_id, task_id, user_id, revision, snapshot_json, scheduled_for, run_id, session_id, session_mode, session_source, status)
		VALUES (?, ?, ?, 1, '{}', ?, ?, ?, 'new', 'scheduled', 'pending')`,
		"pending-occ", task.TaskID, task.UserID, now, "pending-run", "pending-session")
	require.NoError(t, err)

	ok, err = st.DeleteTask(ctx, task.UserID, task.TaskID, now)
	require.NoError(t, err)
	require.True(t, ok)
	pending, err := st.GetOccurrence(ctx, "pending-occ")
	require.NoError(t, err)
	assert.Equal(t, model.ScheduledRunCancelled, pending.Status)
	assert.Equal(t, model.ScheduledReasonTaskDeleted, pending.Reason)

	running, err := st.GetOccurrence(ctx, started.OccurrenceID)
	require.NoError(t, err)
	assert.Equal(t, model.ScheduledRunRunning, running.Status, "an already-started execution is not cancelled by task deletion")
}
