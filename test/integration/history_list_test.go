package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/model"
)

func TestSessionHistoryListMountedRoute(t *testing.T) {
	env := newTestEnv(t, newScriptedLLMClient())
	base := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	env.mysqlFake.sessions[defaultSessionID].CreateTime = base.Add(-time.Hour)
	env.mysqlFake.sessions[defaultSessionID].UpdateTime = base.Add(-time.Hour)
	for i := range 24 {
		id := fmt.Sprintf("history-%02d", i)
		require.NoError(t, env.mysqlFake.CreateSession(context.Background(), model.Session{
			SessionID: id, UserID: defaultUserID, TraceID: "history-trace",
			CreateTime: base.Add(time.Duration(i) * time.Hour), UpdateTime: base.Add(time.Duration(i) * time.Hour),
		}))
	}
	require.NoError(t, env.mysqlFake.CreateSession(context.Background(), model.Session{
		SessionID: "other-owner", UserID: "other-user", TraceID: "history-trace",
		CreateTime: base.Add(48 * time.Hour), UpdateTime: base.Add(48 * time.Hour),
	}))

	type response struct {
		Sessions []struct {
			SessionID string `json:"session_id"`
		} `json:"sessions"`
		Count  int64 `json:"count"`
		Limit  int   `json:"limit"`
		Offset int   `json:"offset"`
	}
	get := func(target, token string) (int, response) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, target, nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		env.engine.ServeHTTP(w, req)
		var body response
		if w.Code == http.StatusOK {
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		}
		return w.Code, body
	}

	status, body := get("/api/v1/sessions", authToken(t, defaultUserID))
	require.Equal(t, http.StatusOK, status)
	require.Len(t, body.Sessions, 20)
	require.Equal(t, int64(25), body.Count)
	require.Equal(t, 20, body.Limit)
	require.Zero(t, body.Offset)
	require.Equal(t, "history-23", body.Sessions[0].SessionID)

	status, body = get("/api/v1/sessions?time_field=create_time&start_time=2026-01-01T18:00:00%2B08:00&end_time=2026-01-02T04:00:00%2B08:00&limit=3", authToken(t, defaultUserID))
	require.Equal(t, http.StatusOK, status)
	require.Len(t, body.Sessions, 3)
	require.Equal(t, int64(10), body.Count)
	require.Equal(t, "history-19", body.Sessions[0].SessionID)
	require.Equal(t, "history-18", body.Sessions[1].SessionID)
	require.Equal(t, "history-17", body.Sessions[2].SessionID)

	status, body = get("/api/v1/sessions?time_field=update_time&start_time=2026-01-01T22:00:00Z", authToken(t, defaultUserID))
	require.Equal(t, http.StatusOK, status)
	require.Len(t, body.Sessions, 2)
	require.Equal(t, int64(2), body.Count)
	require.Equal(t, "history-23", body.Sessions[0].SessionID)

	status, body = get("/api/v1/sessions?time_field=create_time&start_time=2026-01-01T18:00:00%2B08:00&end_time=2026-01-02T04:00:00%2B08:00&limit=3&offset=10", authToken(t, defaultUserID))
	require.Equal(t, http.StatusOK, status)
	require.NotNil(t, body.Sessions)
	require.Empty(t, body.Sessions)
	require.Equal(t, int64(10), body.Count)
	require.Equal(t, 10, body.Offset)

	status, body = get("/api/v1/sessions", authToken(t, "other-user"))
	require.Equal(t, http.StatusOK, status)
	require.Len(t, body.Sessions, 1)
	require.Equal(t, "other-owner", body.Sessions[0].SessionID)
	require.Equal(t, int64(1), body.Count)

	status, _ = get("/api/v1/sessions", "")
	require.Equal(t, http.StatusUnauthorized, status)
}
