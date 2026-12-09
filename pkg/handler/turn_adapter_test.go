package handler

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/model"
)

// selectionStartRequest builds a start-ready request whose resolved selection
// is always concrete (test-model / none). The raw axes are the caller's, so a
// test can tell whether the mirror was fed the request or the resolution.
func selectionStartRequest(rawModel, rawEffort string) *turnRequest {
	sel, code, msg := resolveModelSelection(testSelectionConfig(), "", "")
	if code != "" {
		panic(code + ": " + msg)
	}
	now := time.Now()
	return &turnRequest{
		sessionID:       "sess-1",
		userID:          "user-1",
		traceID:         "trace-9",
		content:         "hello",
		outputFormat:    "docx",
		sel:             sel,
		requestedModel:  rawModel,
		requestedEffort: rawEffort,
		userMsgTime:     now,
		metaCreatedAt:   now,
	}
}

// recordedTurnSelection snapshots the fake's mirror-write record.
func recordedTurnSelection(env *queueEnv) (calls int, sessionID string, sel model.TurnSelection) {
	env.mysql.mu.Lock()
	defer env.mysql.mu.Unlock()
	return env.mysql.updateTurnSelectionCalls, env.mysql.updateTurnSelectionID, env.mysql.updateTurnSelectionArg
}

// finishStartedTurn opens the queue stub's gate and waits for the turn's
// result so no turn goroutine outlives the test.
func finishStartedTurn(t *testing.T, env *queueEnv, started *startedTurn) runResult {
	t.Helper()
	close(env.stub.release)
	select {
	case result := <-started.resultCh:
		return result
	case <-time.After(5 * time.Second):
		t.Fatal("turn never reached its result")
		return runResult{}
	}
}

// TestStartTurn_RecordsRawSelection verifies the mirror receives the request's
// RAW axes, never the resolved selection: omitted axes stay unspecified even
// though the turn resolves to a concrete model and effort.
func TestStartTurn_RecordsRawSelection(t *testing.T) {
	for _, tc := range []struct {
		name      string
		rawModel  string
		rawEffort string
		want      model.TurnSelection
	}{
		{
			name:     "omitted axes stay unspecified",
			rawModel: "", rawEffort: "",
			want: model.TurnSelection{OutputFormat: "docx"},
		},
		{
			name:     "explicit axes are trimmed",
			rawModel: " test-model ", rawEffort: " none ",
			want: model.TurnSelection{Model: "test-model", ReasoningEffort: "none", OutputFormat: "docx"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newQueueEnv(t, newQueueStub(), 8)
			req := selectionStartRequest(tc.rawModel, tc.rawEffort)
			require.Equal(t, "test-model", req.sel.Model, "the fixture must resolve to a concrete model")

			started := env.streamH.startTurn(context.Background(), req)
			require.NoError(t, started.aborted)

			calls, sessionID, sel := recordedTurnSelection(env)
			assert.Equal(t, 1, calls)
			assert.Equal(t, "sess-1", sessionID)
			assert.Equal(t, tc.want, sel)

			result := finishStartedTurn(t, env, started)
			require.NoError(t, result.Err)
		})
	}
}

// TestStartTurn_AbortedStartRecordsNothing verifies a turn whose startup is
// refused (here by the shutdown gate) never reaches the mirror.
func TestStartTurn_AbortedStartRecordsNothing(t *testing.T) {
	env := newQueueEnv(t, newQueueStub(), 8)
	env.streamH.StopNewTurns()
	req := selectionStartRequest("", "")
	req.fromQueue = true

	started := env.streamH.startTurn(context.Background(), req)

	require.ErrorIs(t, started.aborted, errShutdownDuringStartup)
	calls, _, _ := recordedTurnSelection(env)
	assert.Zero(t, calls, "a refused startup must not update the mirror")
}

// TestStartTurn_SelectionWriteFailureDoesNotAbort verifies the mirror is
// best-effort: a failed write is logged, not a failed turn.
func TestStartTurn_SelectionWriteFailureDoesNotAbort(t *testing.T) {
	env := newQueueEnv(t, newQueueStub(), 8)
	env.mysql.mu.Lock()
	env.mysql.updateTurnSelectionErr = errors.New("sessions table unavailable")
	env.mysql.mu.Unlock()

	started := env.streamH.startTurn(context.Background(), selectionStartRequest("", ""))
	require.NoError(t, started.aborted)
	result := finishStartedTurn(t, env, started)

	require.NoError(t, result.Err)
	calls, _, _ := recordedTurnSelection(env)
	assert.Equal(t, 1, calls, "the write must still have been attempted")
	batches, _ := env.mysql.finalBatchSnapshots()
	assert.NotEmpty(t, batches, "the turn's own persistence is unaffected")
}

// TestStartTurn_RecordsSelectionOnCancelledRequestContext verifies the mirror
// write is detached from the request's cancellation: a client that disconnects
// while its turn is starting cannot skip the record. Without the detach the
// fake (like database/sql) rejects the already-cancelled call.
func TestStartTurn_RecordsSelectionOnCancelledRequestContext(t *testing.T) {
	env := newQueueEnv(t, newQueueStub(), 8)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	started := env.streamH.startTurn(ctx, selectionStartRequest("", ""))
	require.NoError(t, started.aborted)

	calls, _, _ := recordedTurnSelection(env)
	assert.Equal(t, 1, calls, "a cancelled request context must not skip the mirror write")

	finishStartedTurn(t, env, started)
}

// TestStartTurn_SelectionWriteFinishesBeforeBackgroundExecution blocks the
// mirror write and checks that no turn work can start behind it. Otherwise a
// fast turn could release the session claim, let the next turn write its own
// selection, and then overwrite that newer mirror when this write unblocks.
func TestStartTurn_SelectionWriteFinishesBeforeBackgroundExecution(t *testing.T) {
	env := newQueueEnv(t, newQueueStub(), 8)
	env.mysql.mu.Lock()
	env.mysql.updateTurnSelectionEntered = make(chan struct{})
	env.mysql.updateTurnSelectionHold = make(chan struct{})
	env.mysql.mu.Unlock()

	ctx := t.Context()
	startedCh := make(chan *startedTurn, 1)
	go func() {
		startedCh <- env.streamH.startTurn(ctx, selectionStartRequest("model-a", ""))
	}()

	select {
	case <-env.mysql.updateTurnSelectionEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("selection write never started")
	}
	assert.Never(t, func() bool { return env.stub.started.Load() != 0 },
		100*time.Millisecond, 5*time.Millisecond,
		"background execution must not start while the selection write is incomplete")

	close(env.mysql.updateTurnSelectionHold)
	var started *startedTurn
	select {
	case started = <-startedCh:
	case <-time.After(5 * time.Second):
		t.Fatal("startTurn did not return after releasing the selection write")
	}
	require.NoError(t, started.aborted)
	result := finishStartedTurn(t, env, started)
	require.NoError(t, result.Err)
}
