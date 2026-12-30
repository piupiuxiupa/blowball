package mysql

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/model"
)

func acceptFixture(t *testing.T) (*Store, model.ScheduledExecutionReceipt) {
	t.Helper()
	store, _, cleanup := setupScheduledStore(t)
	t.Cleanup(cleanup)
	ctx := context.Background()

	receipt := model.ScheduledExecutionReceipt{
		OccurrenceID: "occ-r1", TaskID: "task-1", UserID: "user-1",
		RunID: "run-r1", SessionID: "sess-r1", AttemptCount: 1,
		ConfigFingerprint: "fp-1", ReceiptGeneration: 1,
		Status: model.ScheduledReceiptAccepted, AcceptedAt: time.Now().UTC(),
	}
	session := model.Session{
		SessionID: "sess-r1", UserID: "user-1", TaskID: "task-1",
		OccurrenceID: "occ-r1", RunID: "run-r1", TraceID: "run-r1",
	}
	stored, already, err := store.AcceptScheduledExecution(ctx, receipt, session)
	require.NoError(t, err)
	require.False(t, already)
	require.Equal(t, model.ScheduledReceiptAccepted, stored.Status)
	return store, *stored
}

func TestReceiptBeforeStartPersistsTerminalStatusAndReason(t *testing.T) {
	cases := []struct {
		name   string
		status string
		reason string
	}{
		{"owner_unavailable", model.ScheduledReceiptError, model.ScheduledReasonUserUnavailable},
		{"session_busy", model.ScheduledReceiptSkipped, model.ScheduledReasonSessionBusy},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store, stored := acceptFixture(t)
			now := time.Now().UTC().Truncate(time.Millisecond)
			claimed, ok, err := store.ClaimScheduledReceipt(t.Context(), stored.OccurrenceID, "worker-before-start", time.Minute, 0, now)
			require.NoError(t, err)
			require.True(t, ok)

			ok, err = store.FinishScheduledReceiptBeforeStart(t.Context(), stored.OccurrenceID,
				claimed.ReceiptGeneration, "worker-before-start", tc.status, tc.reason, "startup rejected", now)
			require.NoError(t, err)
			require.True(t, ok)
			receipt, err := store.GetScheduledExecutionBySession(t.Context(), stored.SessionID)
			require.NoError(t, err)
			require.NotNil(t, receipt)
			assert.Equal(t, tc.status, receipt.Status)
			assert.Equal(t, tc.reason, receipt.Reason)
			assert.Equal(t, "startup rejected", receipt.LastError)
			assert.True(t, receipt.Terminal(), "startup rejection must be visible as a terminal fact")
			assert.True(t, receipt.StopProofPresent)
			assert.Equal(t, claimed.ReceiptGeneration, receipt.StopProofGen)
			assert.Equal(t, model.ScheduledStopProofNotStarted, receipt.StopProofKind)
			assert.Nil(t, receipt.StartIntentAt)
			assert.Nil(t, receipt.StartedAt)
			assert.Nil(t, receipt.LeaseUntil)
		})
	}
}

func TestAcceptScheduledExecutionIsIdempotent(t *testing.T) {
	store, stored := acceptFixture(t)
	ctx := context.Background()

	session := model.Session{
		SessionID: "sess-r1", UserID: "user-1", TaskID: "task-1",
		OccurrenceID: "occ-r1", RunID: "run-r1", TraceID: "run-r1",
	}
	again, already, err := store.AcceptScheduledExecution(ctx, stored, session)
	require.NoError(t, err)
	assert.True(t, already)
	assert.Equal(t, stored.ReceiptGeneration, again.ReceiptGeneration)

	conflict := stored
	conflict.ConfigFingerprint = "different"
	_, _, err = store.AcceptScheduledExecution(ctx, conflict, session)
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrScheduledReceiptConflict)

	var count int
	require.NoError(t, store.db.GetContext(ctx, &count, "SELECT COUNT(*) FROM scheduled_execution_receipts"))
	assert.Equal(t, 1, count)
}

func TestAcceptScheduledExecutionConcurrentCallsAgree(t *testing.T) {
	store, stored := acceptFixture(t)
	ctx := context.Background()
	session := model.Session{
		SessionID: "sess-r1", UserID: "user-1", TaskID: "task-1",
		OccurrenceID: "occ-r1", RunID: "run-r1", TraceID: "run-r1",
	}

	var wg sync.WaitGroup
	results := make(chan bool, 8)
	errs := make(chan error, 8)
	for range 8 {
		wg.Go(func() {
			_, already, err := store.AcceptScheduledExecution(ctx, stored, session)
			if err != nil {
				errs <- err
				return
			}
			results <- already
		})
	}
	wg.Wait()
	close(results)
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	assert.Len(t, results, 8)
	var count int
	require.NoError(t, store.db.GetContext(ctx, &count, "SELECT COUNT(*) FROM scheduled_execution_receipts"))
	assert.Equal(t, 1, count)
}

func TestReceiptFenceFlow(t *testing.T) {
	store, stored := acceptFixture(t)
	ctx := context.Background()
	now := time.Now().UTC()

	claimed, ok, err := store.ClaimScheduledReceipt(ctx, stored.OccurrenceID, "worker-A", 30*time.Second, 0, now)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, model.ScheduledReceiptPreparing, claimed.Status)
	assert.Equal(t, uint64(1), claimed.ReceiptGeneration)

	ok, err = store.MarkScheduledReceiptStartIntent(ctx, stored.OccurrenceID, claimed.ReceiptGeneration, "worker-A", 30*time.Second, now)
	require.NoError(t, err)
	require.True(t, ok)

	grant := model.ScheduledStartGrant{
		OccurrenceID: stored.OccurrenceID, Generation: 7, RunID: stored.RunID, SessionID: stored.SessionID,
		StartedAt: now, Deadline: now.Add(10 * time.Minute),
	}
	ok, err = store.MarkScheduledReceiptRunning(ctx, stored.OccurrenceID, claimed.ReceiptGeneration, "worker-A", grant)
	require.NoError(t, err)
	require.True(t, ok)

	running, err := store.GetScheduledExecution(ctx, stored.OccurrenceID)
	require.NoError(t, err)
	assert.Equal(t, model.ScheduledReceiptRunning, running.Status)
	assert.Equal(t, uint64(7), running.GrantGeneration)
	assert.False(t, running.StopProofPresent)

	ok, err = store.FinishScheduledReceipt(ctx, stored.OccurrenceID, claimed.ReceiptGeneration, "worker-A",
		model.ScheduledReceiptSucceeded, "", "", now.Add(time.Minute))
	require.NoError(t, err)
	require.True(t, ok)

	final, err := store.GetScheduledExecution(ctx, stored.OccurrenceID)
	require.NoError(t, err)
	assert.True(t, final.Terminal())
	assert.True(t, final.StopProofPresent)
	assert.Equal(t, claimed.ReceiptGeneration, final.StopProofGen)

	// A second terminal write (late worker or duplicate) is a no-op.
	ok, err = store.FinishScheduledReceipt(ctx, stored.OccurrenceID, claimed.ReceiptGeneration, "worker-A",
		model.ScheduledReceiptError, "", "", now.Add(2*time.Minute))
	require.NoError(t, err)
	assert.False(t, ok)
}

func TestReclaimFencesTheOldPreparationWorker(t *testing.T) {
	store, stored := acceptFixture(t)
	ctx := context.Background()
	now := time.Now().UTC()

	first, ok, err := store.ClaimScheduledReceipt(ctx, stored.OccurrenceID, "worker-A", time.Second, 0, now)
	require.NoError(t, err)
	require.True(t, ok)

	// Simulate the first worker's lease expiring.
	_, err = store.db.ExecContext(ctx, "UPDATE scheduled_execution_receipts SET lease_until = ? WHERE occurrence_id = ?",
		now.Add(-time.Minute), stored.OccurrenceID)
	require.NoError(t, err)

	second, ok, err := store.ClaimScheduledReceipt(ctx, stored.OccurrenceID, "worker-B", 30*time.Second, 0, now)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, first.ReceiptGeneration+1, second.ReceiptGeneration, "reclaim fences the previous preparation generation")
	assert.Equal(t, "worker-B", second.WorkerGeneration)

	ok, err = store.MarkScheduledReceiptStartIntent(ctx, stored.OccurrenceID, first.ReceiptGeneration, "worker-A", 30*time.Second, now)
	require.NoError(t, err)
	assert.False(t, ok, "the stale worker cannot cross start_intent")

	ok, err = store.MarkScheduledReceiptStartIntent(ctx, stored.OccurrenceID, second.ReceiptGeneration, "worker-B", 30*time.Second, now)
	require.NoError(t, err)
	assert.True(t, ok)
}

func TestCancelBeforeStartWritesNotStartedProof(t *testing.T) {
	store, stored := acceptFixture(t)
	ctx := context.Background()
	now := time.Now().UTC()
	_, ok, err := store.ClaimScheduledReceipt(ctx, stored.OccurrenceID, "worker-A", 30*time.Second, 0, now)
	require.NoError(t, err)
	require.True(t, ok)

	ok, err = store.CancelScheduledReceiptBeforeStart(ctx, stored.OccurrenceID, 1, model.ScheduledReasonCancelledByUser, "", now)
	require.NoError(t, err)
	require.True(t, ok)

	rec, err := store.GetScheduledExecution(ctx, stored.OccurrenceID)
	require.NoError(t, err)
	assert.Equal(t, model.ScheduledReceiptCancelled, rec.Status)
	assert.True(t, rec.StopProofPresent)
	assert.Equal(t, model.ScheduledStopProofNotStarted, rec.StopProofKind)

	ok, err = store.MarkScheduledReceiptStartIntent(ctx, stored.OccurrenceID, 1, "worker-A", 30*time.Second, now)
	require.NoError(t, err)
	assert.False(t, ok, "a cancelled pre-start receipt cannot start")
}

func TestUncertainCanBeFinishedOrProvenStopped(t *testing.T) {
	store, stored := acceptFixture(t)
	ctx := context.Background()
	now := time.Now().UTC()
	claimed, ok, err := store.ClaimScheduledReceipt(ctx, stored.OccurrenceID, "worker-A", 30*time.Second, 0, now)
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = store.MarkScheduledReceiptStartIntent(ctx, stored.OccurrenceID, claimed.ReceiptGeneration, "worker-A", 30*time.Second, now)
	require.NoError(t, err)
	require.True(t, ok)

	// Reconciliation loses the worker.
	ok, err = store.MarkScheduledReceiptUncertain(ctx, stored.OccurrenceID, claimed.ReceiptGeneration,
		model.ScheduledReasonResultUnknown, "heartbeat absent", now)
	require.NoError(t, err)
	require.True(t, ok)

	// The authentic worker returns and reports a terminal fact: allowed, and it
	// carries a stop proof.
	ok, err = store.FinishScheduledReceipt(ctx, stored.OccurrenceID, claimed.ReceiptGeneration, "worker-A",
		model.ScheduledReceiptSucceeded, "", "", now.Add(time.Minute))
	require.NoError(t, err)
	require.True(t, ok)

	rec, err := store.GetScheduledExecution(ctx, stored.OccurrenceID)
	require.NoError(t, err)
	assert.Equal(t, model.ScheduledReceiptSucceeded, rec.Status)
	assert.True(t, rec.StopProofPresent)
}

func TestControlledStopProofForUncertain(t *testing.T) {
	store, stored := acceptFixture(t)
	ctx := context.Background()
	now := time.Now().UTC()
	claimed, ok, err := store.ClaimScheduledReceipt(ctx, stored.OccurrenceID, "worker-A", 30*time.Second, 0, now)
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = store.MarkScheduledReceiptStartIntent(ctx, stored.OccurrenceID, claimed.ReceiptGeneration, "worker-A", 30*time.Second, now)
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = store.MarkScheduledReceiptUncertain(ctx, stored.OccurrenceID, claimed.ReceiptGeneration,
		model.ScheduledReasonResultUnknown, "worker lost", now)
	require.NoError(t, err)
	require.True(t, ok)

	ok, err = store.RecordScheduledStopProof(ctx, stored.OccurrenceID, claimed.ReceiptGeneration,
		model.ScheduledStopProofReconciled, now.Add(time.Minute))
	require.NoError(t, err)
	require.True(t, ok)
	rec, err := store.GetScheduledExecution(ctx, stored.OccurrenceID)
	require.NoError(t, err)
	assert.Equal(t, model.ScheduledReceiptInterrupted, rec.Status)
	assert.Equal(t, model.ScheduledStopProofReconciled, rec.StopProofKind)
}

func TestCapacityAndLiveScan(t *testing.T) {
	store, stored := acceptFixture(t)
	ctx := context.Background()
	now := time.Now().UTC()

	active, err := store.CountActiveScheduledReceipts(ctx)
	require.NoError(t, err)
	assert.Equal(t, 0, active)

	_, ok, err := store.ClaimScheduledReceipt(ctx, stored.OccurrenceID, "worker-A", 30*time.Second, 1, now)
	require.NoError(t, err)
	require.True(t, ok)
	active, err = store.CountActiveScheduledReceipts(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, active)

	// A second occurrence cannot be claimed while the first occupies the
	// configured global capacity.
	second := stored
	second.OccurrenceID = "occ-r2"
	second.RunID = "run-r2"
	second.SessionID = "sess-r2"
	secondSession := model.Session{SessionID: "sess-r2", UserID: "user-1", TaskID: "task-1", OccurrenceID: "occ-r2", RunID: "run-r2", TraceID: "run-r2"}
	_, _, err = store.AcceptScheduledExecution(ctx, second, secondSession)
	require.NoError(t, err)
	_, ok, err = store.ClaimScheduledReceipt(ctx, second.OccurrenceID, "worker-B", 30*time.Second, 1, now)
	require.NoError(t, err)
	assert.False(t, ok, "maxActive is enforced under the admission lock")

	live, err := store.ListLiveScheduledReceipts(ctx, 10)
	require.NoError(t, err)
	// preparing is not "live" (start_intent/running only).
	assert.Empty(t, live)
}

func runningAcceptFixture(t *testing.T) (*Store, model.ScheduledExecutionReceipt, string) {
	t.Helper()
	store, stored := acceptFixture(t)
	ctx := context.Background()
	now := time.Now().UTC()
	const worker = "worker-success"
	claimed, ok, err := store.ClaimScheduledReceipt(ctx, stored.OccurrenceID, worker, time.Minute, 0, now)
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = store.MarkScheduledReceiptStartIntent(ctx, stored.OccurrenceID, claimed.ReceiptGeneration, worker, time.Minute, now)
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = store.MarkScheduledReceiptRunning(ctx, stored.OccurrenceID, claimed.ReceiptGeneration, worker, model.ScheduledStartGrant{
		OccurrenceID: stored.OccurrenceID, Generation: claimed.ReceiptGeneration,
		RunID: stored.RunID, SessionID: stored.SessionID,
		StartedAt: now, Deadline: now.Add(time.Hour),
	})
	require.NoError(t, err)
	require.True(t, ok)
	return store, *claimed, worker
}

func TestFinishScheduledReceiptSuccessMarksResultAndPreservesUpdateTime(t *testing.T) {
	store, rec, worker := runningAcceptFixture(t)
	ctx := context.Background()
	scheduled := store.ForSource(model.SessionSourceScheduled)
	fixed := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	_, err := store.db.ExecContext(ctx, `UPDATE scheduled_sessions SET update_time = ? WHERE session_id = ?`, fixed, rec.SessionID)
	require.NoError(t, err)

	other := scheduledTestSession("sess-other", "occ-other", "run-other")
	_, err = scheduled.CreateScheduledSession(ctx, other)
	require.NoError(t, err)

	now := time.Now().UTC()
	ok, err := store.FinishScheduledReceipt(ctx, rec.OccurrenceID, rec.ReceiptGeneration, worker,
		model.ScheduledReceiptSucceeded, "", "", now)
	require.NoError(t, err)
	require.True(t, ok)
	got, err := store.GetScheduledExecution(ctx, rec.OccurrenceID)
	require.NoError(t, err)
	assert.Equal(t, model.ScheduledReceiptSucceeded, got.Status)
	assert.Equal(t, model.ScheduledStopProofTerminal, got.StopProofKind)

	viewed := sessionResultViewed(t, store, rec.SessionID)
	require.NotNil(t, viewed)
	assert.False(t, *viewed)
	assert.True(t, scheduledSessionUpdateTime(t, store, rec.SessionID).Equal(fixed), "success mark must preserve update_time")
	assert.Nil(t, sessionResultViewed(t, store, other.SessionID), "another occurrence's session is untouched")

	// Duplicate, stale-generation and stale-worker terminal callbacks do not reset anything.
	for _, tc := range []struct {
		name             string
		generation       uint64
		workerGeneration string
	}{
		{"duplicate", rec.ReceiptGeneration, worker},
		{"stale generation", rec.ReceiptGeneration + 1, worker},
		{"stale worker", rec.ReceiptGeneration, "worker-stale"},
	} {
		ok, err = store.FinishScheduledReceipt(ctx, rec.OccurrenceID, tc.generation, tc.workerGeneration,
			model.ScheduledReceiptSucceeded, "", "", now)
		require.NoError(t, err, tc.name)
		assert.False(t, ok, tc.name)
		viewed = sessionResultViewed(t, store, rec.SessionID)
		require.NotNil(t, viewed, tc.name)
		assert.False(t, *viewed, tc.name)
	}

	ack, err := scheduled.MarkScheduledSessionResultViewed(ctx, rec.UserID, rec.SessionID)
	require.NoError(t, err)
	require.True(t, ack)
	viewed = sessionResultViewed(t, store, rec.SessionID)
	require.NotNil(t, viewed)
	assert.True(t, *viewed)

	// A late terminal callback after acknowledgement must keep TRUE.
	ok, err = store.FinishScheduledReceipt(ctx, rec.OccurrenceID, rec.ReceiptGeneration, worker,
		model.ScheduledReceiptSucceeded, "", "", now.Add(time.Minute))
	require.NoError(t, err)
	assert.False(t, ok)
	viewed = sessionResultViewed(t, store, rec.SessionID)
	require.NotNil(t, viewed)
	assert.True(t, *viewed)
	assert.True(t, scheduledSessionUpdateTime(t, store, rec.SessionID).Equal(fixed))
}

func TestFinishScheduledReceiptNonSuccessLeavesResultViewedNull(t *testing.T) {
	for _, status := range []string{
		model.ScheduledReceiptError,
		model.ScheduledReceiptCancelled,
		model.ScheduledReceiptInterrupted,
	} {
		t.Run(status, func(t *testing.T) {
			store, rec, worker := runningAcceptFixture(t)
			ctx := context.Background()
			ok, err := store.FinishScheduledReceipt(ctx, rec.OccurrenceID, rec.ReceiptGeneration, worker,
				status, "", "boom", time.Now().UTC())
			require.NoError(t, err)
			require.True(t, ok)
			got, err := store.GetScheduledExecution(ctx, rec.OccurrenceID)
			require.NoError(t, err)
			assert.Equal(t, status, got.Status)
			assert.Nil(t, sessionResultViewed(t, store, rec.SessionID))
		})
	}
}

func TestFinishScheduledReceiptSuccessRollsBackWithMarkFailure(t *testing.T) {
	store, rec, worker := runningAcceptFixture(t)
	ctx := context.Background()
	scheduled := store.ForSource(model.SessionSourceScheduled)

	// Removing the column makes the post-receipt session mark fail so the
	// transaction must roll back the receipt as well.
	for _, table := range []string{"scheduled_sessions", "scheduled_sessions_deleted"} {
		_, err := store.db.ExecContext(ctx, "ALTER TABLE "+table+" DROP COLUMN result_viewed")
		require.NoError(t, err)
	}
	ok, err := store.FinishScheduledReceipt(ctx, rec.OccurrenceID, rec.ReceiptGeneration, worker,
		model.ScheduledReceiptSucceeded, "", "", time.Now().UTC())
	require.Error(t, err)
	assert.False(t, ok)
	got, err := store.GetScheduledExecution(ctx, rec.OccurrenceID)
	require.NoError(t, err)
	assert.Equal(t, model.ScheduledReceiptRunning, got.Status)
	assert.False(t, got.StopProofPresent, "receipt update must roll back with the failed mark")

	migration := "../../../migrations/mysql/043_scheduled_session_result_viewed.sql"
	if testBackendIsPostgres() {
		migration = "../../../migrations/postgres/043_scheduled_session_result_viewed.sql"
	}
	execSQLFile(t, store, migration)
	ok, err = store.FinishScheduledReceipt(ctx, rec.OccurrenceID, rec.ReceiptGeneration, worker,
		model.ScheduledReceiptSucceeded, "", "", time.Now().UTC())
	require.NoError(t, err)
	require.True(t, ok)
	got, err = store.GetScheduledExecution(ctx, rec.OccurrenceID)
	require.NoError(t, err)
	assert.Equal(t, model.ScheduledReceiptSucceeded, got.Status)
	viewed := sessionResultViewed(t, store, rec.SessionID)
	require.NotNil(t, viewed)
	assert.False(t, *viewed)
	ack, err := scheduled.MarkScheduledSessionResultViewed(ctx, rec.UserID, rec.SessionID)
	require.NoError(t, err)
	assert.True(t, ack)
}

func TestFinishScheduledReceiptSuccessWithoutLiveSessionKeepsFact(t *testing.T) {
	store, rec, worker := runningAcceptFixture(t)
	ctx := context.Background()
	_, err := store.db.ExecContext(ctx, `DELETE FROM scheduled_sessions WHERE session_id = ?`, rec.SessionID)
	require.NoError(t, err)

	ok, err := store.FinishScheduledReceipt(ctx, rec.OccurrenceID, rec.ReceiptGeneration, worker,
		model.ScheduledReceiptSucceeded, "", "", time.Now().UTC())
	require.NoError(t, err)
	require.True(t, ok)
	got, err := store.GetScheduledExecution(ctx, rec.OccurrenceID)
	require.NoError(t, err)
	assert.Equal(t, model.ScheduledReceiptSucceeded, got.Status)

	var live, archived int
	require.NoError(t, store.db.GetContext(ctx, &live, `SELECT COUNT(*) FROM scheduled_sessions WHERE session_id = ?`, rec.SessionID))
	require.NoError(t, store.db.GetContext(ctx, &archived, `SELECT COUNT(*) FROM scheduled_sessions_deleted WHERE session_id = ?`, rec.SessionID))
	assert.Zero(t, live, "deleted content must not be recreated")
	assert.Zero(t, archived, "deleted content archive must not be updated")
}
