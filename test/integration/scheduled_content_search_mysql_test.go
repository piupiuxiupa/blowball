package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/handler"
	"github.com/lush/blowball/pkg/middleware"
	"github.com/lush/blowball/pkg/model"
)

func TestScheduledContentSearch_HTTPDeletedParentHistoryAndDeletedSessionExclusion(t *testing.T) {
	env := newConversionMySQLEnv(t, newScriptedLLMClient())
	searchHandler := handler.NewScheduledSessionHandler(env.scheduledSessions, nil, "model-default")
	authed := env.engine.Group("/api/v1", middleware.AuthMiddleware(integrationTestSecret))
	authed.GET("/scheduled-sessions/search", searchHandler.Search)

	ctx := context.Background()
	base := time.Date(2026, time.February, 1, 0, 0, 0, 0, time.UTC)

	// The parent task is already soft-deleted; live history under it must remain
	// searchable by session search.
	_, err := env.store.DB().ExecContext(ctx, `INSERT INTO scheduled_tasks
		(task_id, user_id, name, prompt, schedule_type, timezone, deleted_at)
		VALUES ('task-deleted', ?, '季度报告 已删除任务', '生成季度报告', 'cron', 'UTC', ?)`,
		conversionIntegrationUserID, base)
	require.NoError(t, err)

	for _, row := range []struct {
		id, taskID, occurrenceID, runID string
		updated                         time.Time
		title, content                  string
	}{
		{"sched-live-history", "task-deleted", "occ-live", "run-live", base.Add(1000 * time.Second), "季度报告 历史标题", "季度报告 历史正文"},
		{"sched-to-delete", "task-deleted", "occ-del", "run-del", base.Add(2000 * time.Second), "季度报告 待删除", "季度报告 待删除正文"},
		{"sched-other", "task-other", "occ-other", "run-other", base.Add(3000 * time.Second), "季度报告 他人标题", "季度报告 他人正文"},
	} {
		userID := conversionIntegrationUserID
		if row.id == "sched-other" {
			userID = "other-user"
		}
		_, err := env.store.DB().ExecContext(ctx, `INSERT INTO scheduled_sessions
			(session_id, user_id, task_id, occurrence_id, run_id, trace_id, update_time, create_time)
			VALUES (?, ?, ?, ?, ?, 'trace-search', ?, ?)`,
			row.id, userID, row.taskID, row.occurrenceID, row.runID, row.updated, row.updated)
		require.NoError(t, err)
		_, err = env.store.DB().ExecContext(ctx, `INSERT INTO scheduled_titles
			(session_id, title, trace_id) VALUES (?, ?, 'trace-search')`, row.id, row.title)
		require.NoError(t, err)
		_, err = env.store.DB().ExecContext(ctx, `INSERT INTO scheduled_messages
			(session_id, msg_time, agent, msg_index, role, event_type, content, trace_id)
			VALUES (?, ?, 'user', 0, 'user', 'message', ?, 'trace-search')`,
			row.id, base.Add(100*time.Second), row.content)
		require.NoError(t, err)
	}

	get := func(target string) (*httptest.ResponseRecorder, model.ScheduledSessionSearchResponse) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.Header.Set("Authorization", "Bearer "+authToken(t, conversionIntegrationUserID))
		w := httptest.NewRecorder()
		env.engine.ServeHTTP(w, req)
		var body model.ScheduledSessionSearchResponse
		if w.Code == http.StatusOK {
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		}
		return w, body
	}

	titleResp, body := get("/api/v1/scheduled-sessions/search?q=" + url.QueryEscape("季度报告") + "&scope=title")
	require.Equal(t, http.StatusOK, titleResp.Code, titleResp.Body.String())
	require.Len(t, body.Sessions, 2, "deleted parent task history stays searchable; other owner excluded")
	assert.Equal(t, "sched-to-delete", body.Sessions[0].SessionID)
	assert.Equal(t, "sched-live-history", body.Sessions[1].SessionID)
	assert.Equal(t, "task-deleted", body.Sessions[1].TaskID)
	assert.Equal(t, "occ-live", body.Sessions[1].OccurrenceID)
	assert.Equal(t, "run-live", body.Sessions[1].RunID)
	assert.Equal(t, "季度报告 历史标题", body.Sessions[1].Title)
	assert.Equal(t, "title", body.Sessions[1].Match.Type)
	assert.NotContains(t, titleResp.Body.String(), `"message_id"`)
	assert.NotContains(t, titleResp.Body.String(), `"msg_index"`)
	assert.NotContains(t, titleResp.Body.String(), `"count"`)

	contentResp, body := get("/api/v1/scheduled-sessions/search?q=" + url.QueryEscape("季度报告") + "&scope=content&task_id=task-deleted")
	require.Equal(t, http.StatusOK, contentResp.Code, contentResp.Body.String())
	require.Len(t, body.Sessions, 2)
	assert.Equal(t, "sched-to-delete", body.Sessions[0].SessionID)
	assert.Equal(t, "sched-live-history", body.Sessions[1].SessionID)
	assert.Equal(t, "content", body.Sessions[1].Match.Type)
	require.NotNil(t, body.Sessions[1].Match.MessageID)
	assert.Equal(t, "季度报告 历史正文", body.Sessions[1].Match.Snippet)

	// Another owner's task filter yields an empty 200 result, not 404.
	foreignResp, body := get("/api/v1/scheduled-sessions/search?q=" + url.QueryEscape("季度报告") + "&scope=title&task_id=task-other")
	require.Equal(t, http.StatusOK, foreignResp.Code)
	assert.NotNil(t, body.Sessions)
	assert.Empty(t, body.Sessions)

	// Deleting a session removes it from both scopes while preserving live history.
	require.NoError(t, env.scheduledStore.DeleteSession(ctx, "sched-to-delete"))
	_, titleBody := get("/api/v1/scheduled-sessions/search?q=" + url.QueryEscape("季度报告") + "&scope=title")
	_, contentBody := get("/api/v1/scheduled-sessions/search?q=" + url.QueryEscape("季度报告") + "&scope=content")
	require.Len(t, titleBody.Sessions, 1)
	require.Len(t, contentBody.Sessions, 1)
	assert.Equal(t, "sched-live-history", titleBody.Sessions[0].SessionID)
	assert.Equal(t, "sched-live-history", contentBody.Sessions[0].SessionID)
}