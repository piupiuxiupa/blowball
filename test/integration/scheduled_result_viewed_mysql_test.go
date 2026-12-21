package integration

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/handler"
	"github.com/lush/blowball/pkg/middleware"
	"github.com/lush/blowball/pkg/model"
)

func TestScheduledSessionResultViewedAPIAndLifecycle(t *testing.T) {
	env := newConversionMySQLEnv(t, newScriptedLLMClient())
	h := handler.NewScheduledSessionHandler(env.scheduledSessions, nil, "model-default")
	authed := env.engine.Group("/api/v1", middleware.AuthMiddleware(integrationTestSecret))
	authed.GET("/scheduled-sessions", h.List)
	authed.GET("/scheduled-sessions/:session_id", h.Get)
	authed.GET("/scheduled-sessions/:session_id/messages", h.Messages)
	authed.PUT("/scheduled-sessions/:session_id/viewed", h.MarkViewed)

	ctx := context.Background()
	owner := conversionIntegrationUserID
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	ownerToken := authToken(t, owner)

	const (
		successID    = "30000000-0000-7000-8000-000000000001"
		viewedID     = "30000000-0000-7000-8000-000000000002"
		historicalID = "30000000-0000-7000-8000-000000000003"
		foreignID    = "30000000-0000-7000-8000-000000000004"
		ordinaryID   = "30000000-0000-7000-8000-000000000005"
		deletedID    = "30000000-0000-7000-8000-000000000006"
		missingID    = "30000000-0000-7000-8000-000000000007"
	)

	accept := func(sessionID, occurrenceID, runID string) {
		t.Helper()
		receipt := model.ScheduledExecutionReceipt{
			OccurrenceID: occurrenceID, TaskID: "task-1", UserID: owner,
			RunID: runID, SessionID: sessionID, AttemptCount: 1,
			ConfigFingerprint: "fp-1", ReceiptGeneration: 1,
			Status: model.ScheduledReceiptAccepted, AcceptedAt: time.Now().UTC(),
		}
		session := model.Session{
			SessionID: sessionID, UserID: owner, TaskID: "task-1",
			OccurrenceID: occurrenceID, RunID: runID, TraceID: runID,
		}
		_, already, err := env.store.AcceptScheduledExecution(ctx, receipt, session)
		require.NoError(t, err)
		require.False(t, already)
	}
	accept(successID, "occ-rv-success", "run-rv-success")
	accept(viewedID, "occ-rv-viewed", "run-rv-viewed")

	_, err := env.store.DB().ExecContext(ctx, `INSERT INTO scheduled_sessions
		(session_id, user_id, task_id, occurrence_id, run_id, trace_id, create_time, update_time)
		VALUES (?, ?, 'task-1', 'occ-rv-historical', 'run-rv-historical', 'trace-rv', ?, ?)`,
		historicalID, owner, base.Add(3*time.Hour), base.Add(3*time.Hour))
	require.NoError(t, err)
	_, err = env.store.DB().ExecContext(ctx, `INSERT INTO scheduled_sessions
		(session_id, user_id, task_id, occurrence_id, run_id, trace_id, result_viewed, update_time)
		VALUES (?, 'other-user', 'task-1', 'occ-rv-foreign', 'run-rv-foreign', 'trace-rv', FALSE, ?)`,
		foreignID, base.Add(4*time.Hour))
	require.NoError(t, err)
	_, err = env.store.DB().ExecContext(ctx, `INSERT INTO sessions (session_id, user_id, trace_id, create_time, update_time)
		VALUES (?, ?, 'trace-rv', ?, ?)`, ordinaryID, owner, base.Add(5*time.Hour), base.Add(5*time.Hour))
	require.NoError(t, err)
	_, err = env.store.DB().ExecContext(ctx, `INSERT INTO scheduled_sessions_deleted
		(session_id, user_id, task_id, occurrence_id, run_id, trace_id, result_viewed, deletion_id)
		VALUES (?, ?, 'task-1', 'occ-rv-deleted', 'run-rv-deleted', 'trace-rv', FALSE, 'del-rv')`,
		deletedID, owner)
	require.NoError(t, err)

	pinUpdateTime := func(sessionID string, at time.Time) {
		t.Helper()
		_, err := env.store.DB().ExecContext(ctx, `UPDATE scheduled_sessions SET update_time = ? WHERE session_id = ?`, at, sessionID)
		require.NoError(t, err)
	}
	pinUpdateTime(successID, base.Add(time.Hour))
	pinUpdateTime(viewedID, base.Add(2*time.Hour))

	finish := func(occurrenceID, sessionID, runID string) {
		t.Helper()
		now := time.Now().UTC()
		claimed, ok, err := env.store.ClaimScheduledReceipt(ctx, occurrenceID, "worker-rv", time.Minute, 0, now)
		require.NoError(t, err)
		require.True(t, ok)
		gen := claimed.ReceiptGeneration
		ok, err = env.store.MarkScheduledReceiptStartIntent(ctx, occurrenceID, gen, "worker-rv", time.Minute, now)
		require.NoError(t, err)
		require.True(t, ok)
		ok, err = env.store.MarkScheduledReceiptRunning(ctx, occurrenceID, gen, "worker-rv", model.ScheduledStartGrant{
			OccurrenceID: occurrenceID, Generation: gen, RunID: runID, SessionID: sessionID,
			StartedAt: now, Deadline: now.Add(time.Hour),
		})
		require.NoError(t, err)
		require.True(t, ok)
		ok, err = env.store.FinishScheduledReceipt(ctx, occurrenceID, gen, "worker-rv",
			model.ScheduledReceiptSucceeded, "", "", now)
		require.NoError(t, err)
		require.True(t, ok)
	}

	do := func(method, target, token, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		env.engine.ServeHTTP(w, req)
		return w
	}
	getDetail := func(sessionID, token string) (int, map[string]any) {
		t.Helper()
		w := do(http.MethodGet, "/api/v1/scheduled-sessions/"+sessionID, token, "")
		var body map[string]any
		if w.Code == http.StatusOK {
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		}
		return w.Code, body
	}
	getList := func(query, token string) (int, map[string]any) {
		t.Helper()
		target := "/api/v1/scheduled-sessions"
		if query != "" {
			target += "?" + query
		}
		w := do(http.MethodGet, target, token, "")
		var body map[string]any
		if w.Code == http.StatusOK {
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		}
		return w.Code, body
	}
	requireResultViewed := func(t *testing.T, body map[string]any, want any) {
		t.Helper()
		value, present := body["result_viewed"]
		require.True(t, present, "result_viewed must be explicit")
		assert.Equal(t, want, value)
	}
	listEntries := func(t *testing.T, body map[string]any) map[string]map[string]any {
		t.Helper()
		raw, ok := body["sessions"].([]any)
		require.True(t, ok)
		out := make(map[string]map[string]any, len(raw))
		for _, item := range raw {
			entry, ok := item.(map[string]any)
			require.True(t, ok)
			id, _ := entry["session_id"].(string)
			out[id] = entry
		}
		return out
	}
	dbResultViewed := func(sessionID string) *bool {
		t.Helper()
		var v sql.NullBool
		require.NoError(t, env.store.DB().GetContext(ctx, &v,
			`SELECT result_viewed FROM scheduled_sessions WHERE session_id = ?`, sessionID))
		if !v.Valid {
			return nil
		}
		b := v.Bool
		return &b
	}
	dbUpdateTime := func(sessionID string) time.Time {
		t.Helper()
		var got time.Time
		require.NoError(t, env.store.DB().GetContext(ctx, &got,
			`SELECT update_time FROM scheduled_sessions WHERE session_id = ?`, sessionID))
		return got.UTC()
	}

	// Before any finish: running/untracked sessions return an explicit null.
	status, list := getList("", ownerToken)
	require.Equal(t, http.StatusOK, status)
	entries := listEntries(t, list)
	require.Contains(t, entries, successID)
	requireResultViewed(t, entries[successID], nil)
	status, detail := getDetail(successID, ownerToken)
	require.Equal(t, http.StatusOK, status)
	requireResultViewed(t, detail, nil)
	assert.Nil(t, dbResultViewed(successID))

	// Early acknowledgement on NULL is rejected and does not consume the later result.
	w := do(http.MethodPut, "/api/v1/scheduled-sessions/"+successID+"/viewed", ownerToken, "")
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"code":"RESULT_VIEW_NOT_APPLICABLE"`)
	assert.Nil(t, dbResultViewed(successID))

	// Successful finish marks NULL -> FALSE and preserves update_time.
	finish("occ-rv-success", successID, "run-rv-success")
	status, detail = getDetail(successID, ownerToken)
	require.Equal(t, http.StatusOK, status)
	requireResultViewed(t, detail, false)
	assert.True(t, dbUpdateTime(successID).Equal(base.Add(time.Hour)), "success mark must preserve update_time")

	// Read requests never acknowledge a FALSE result.
	status, list = getList("", ownerToken)
	require.Equal(t, http.StatusOK, status)
	requireResultViewed(t, listEntries(t, list)[successID], false)
	status, detail = getDetail(successID, ownerToken)
	require.Equal(t, http.StatusOK, status)
	requireResultViewed(t, detail, false)
	w = do(http.MethodGet, "/api/v1/scheduled-sessions/"+successID+"/messages", ownerToken, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	status, detail = getDetail(successID, ownerToken)
	require.Equal(t, http.StatusOK, status)
	requireResultViewed(t, detail, false)
	assert.False(t, *dbResultViewed(successID), "reads must not acknowledge")

	// Second successful run starts FALSE, then acknowledges to TRUE idempotently.
	finish("occ-rv-viewed", viewedID, "run-rv-viewed")
	w = do(http.MethodPut, "/api/v1/scheduled-sessions/"+viewedID+"/viewed", ownerToken, "")
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	assert.Empty(t, w.Body.String())
	status, detail = getDetail(viewedID, ownerToken)
	require.Equal(t, http.StatusOK, status)
	requireResultViewed(t, detail, true)
	assert.True(t, dbUpdateTime(viewedID).Equal(base.Add(2*time.Hour)), "acknowledgement must preserve update_time")

	w = do(http.MethodPut, "/api/v1/scheduled-sessions/"+viewedID+"/viewed", ownerToken, "")
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	status, detail = getDetail(viewedID, ownerToken)
	require.Equal(t, http.StatusOK, status)
	requireResultViewed(t, detail, true)
	assert.True(t, dbUpdateTime(viewedID).Equal(base.Add(2*time.Hour)))

	// One list response carries all three states with stable order and count.
	status, list = getList("", ownerToken)
	require.Equal(t, http.StatusOK, status)
	entries = listEntries(t, list)
	require.Len(t, entries, 3)
	assert.Equal(t, float64(3), list["count"])
	requireResultViewed(t, entries[successID], false)
	requireResultViewed(t, entries[viewedID], true)
	requireResultViewed(t, entries[historicalID], nil)
	rawOrder := list["sessions"].([]any)
	require.Len(t, rawOrder, 3)
	assert.Equal(t, historicalID, rawOrder[0].(map[string]any)["session_id"])
	assert.Equal(t, viewedID, rawOrder[1].(map[string]any)["session_id"])
	assert.Equal(t, successID, rawOrder[2].(map[string]any)["session_id"])

	// Historical NULL cannot be acknowledged and stays NULL.
	w = do(http.MethodPut, "/api/v1/scheduled-sessions/"+historicalID+"/viewed", ownerToken, "")
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"code":"RESULT_VIEW_NOT_APPLICABLE"`)
	assert.Nil(t, dbResultViewed(historicalID))
	assert.True(t, dbUpdateTime(historicalID).Equal(base.Add(3*time.Hour)))

	// Acknowledgement keeps time-range filtering intact.
	filtered := url.Values{}
	filtered.Set("time_field", "update_time")
	filtered.Set("start_time", base.Add(90*time.Minute).Format(time.RFC3339))
	filtered.Set("end_time", base.Add(3*time.Hour).Format(time.RFC3339))
	status, list = getList(filtered.Encode(), ownerToken)
	require.Equal(t, http.StatusOK, status)
	filteredEntries := listEntries(t, list)
	require.Len(t, filteredEntries, 1)
	require.Contains(t, filteredEntries, viewedID)
	requireResultViewed(t, filteredEntries[viewedID], true)
	assert.Equal(t, float64(1), list["count"])
	assert.True(t, dbUpdateTime(successID).Equal(base.Add(time.Hour)))
	assert.True(t, dbUpdateTime(viewedID).Equal(base.Add(2*time.Hour)))

	// 401 and uniform 404 isolation without any mutation.
	w = do(http.MethodPut, "/api/v1/scheduled-sessions/"+successID+"/viewed", "", "")
	require.Equal(t, http.StatusUnauthorized, w.Code)
	for _, id := range []string{foreignID, ordinaryID, deletedID, missingID} {
		w = do(http.MethodPut, "/api/v1/scheduled-sessions/"+id+"/viewed", ownerToken, "")
		require.Equal(t, http.StatusNotFound, w.Code, id)
		require.Contains(t, w.Body.String(), `"code":"NOT_FOUND"`, id)
	}
	assert.False(t, *dbResultViewed(foreignID), "foreign session must not be mutated")
	assert.True(t, dbUpdateTime(foreignID).Equal(base.Add(4*time.Hour)))
	status, detail = getDetail(foreignID, ownerToken)
	require.Equal(t, http.StatusNotFound, status)
	assert.False(t, *dbResultViewed(foreignID))
}
