package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/lush/blowball/pkg/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSessionHandler_GetContextUsage(t *testing.T) {
	for _, tc := range []struct {
		name      string
		configure func(*handlerFakeMySQL)
		status    int
		want      string
		queried   bool
	}{
		{
			name: "available snapshot", status: http.StatusOK, queried: true,
			want: `{"available":true,"session_id":"sess-1","run_id":"run-previous","model":"historical-model","context_tokens":90000,"max_context_tokens":200000,"input_budget_tokens":159904,"remaining_tokens":69904,"measurement_basis":"last_turn_provider_usage","measured_at":"2026-11-16T12:00:00.123Z"}`,
		},
		{
			name: "zero remaining stays present", status: http.StatusOK, queried: true,
			configure: func(m *handlerFakeMySQL) {
				m.latestTurnUsageFound.UsageJSON = `{"meta":{"context_tokens":200000,"max_context_tokens":200000,"input_budget_tokens":159904}}`
			},
			want: `{"available":true,"session_id":"sess-1","run_id":"run-previous","model":"historical-model","context_tokens":200000,"max_context_tokens":200000,"input_budget_tokens":159904,"remaining_tokens":0,"measurement_basis":"last_turn_provider_usage","measured_at":"2026-11-16T12:00:00.123Z"}`,
		},
		{
			name: "no usage", status: http.StatusOK, queried: true,
			configure: func(m *handlerFakeMySQL) { m.latestTurnUsageFound = nil },
			want:      `{"available":false,"session_id":"sess-1"}`,
		},
		{
			name: "old usage", status: http.StatusOK, queried: true,
			configure: func(m *handlerFakeMySQL) { m.latestTurnUsageFound.UsageJSON = `{"meta":{"context_tokens":90000}}` },
			want:      `{"available":false,"session_id":"sess-1"}`,
		},
		{
			name: "missing provider context", status: http.StatusOK, queried: true,
			configure: func(m *handlerFakeMySQL) {
				m.latestTurnUsageFound.UsageJSON = `{"meta":{"context_tokens":0,"max_context_tokens":200000,"input_budget_tokens":159904}}`
			},
			want: `{"available":false,"session_id":"sess-1"}`,
		},
		{
			name: "missing session", status: http.StatusNotFound,
			configure: func(m *handlerFakeMySQL) { m.getSessionByIDFound = nil },
			want:      `{"error":{"code":"NOT_FOUND","message":"session not found"}}`,
		},
		{
			name: "other user", status: http.StatusNotFound,
			configure: func(m *handlerFakeMySQL) { m.getSessionByIDFound.UserID = "other-user" },
			want:      `{"error":{"code":"NOT_FOUND","message":"session not found"}}`,
		},
		{
			name: "session storage error", status: http.StatusInternalServerError,
			configure: func(m *handlerFakeMySQL) { m.getSessionIDErr = errFakeHandler },
			want:      `{"error":{"code":"INTERNAL","message":"session lookup failed"}}`,
		},
		{
			name: "usage storage error", status: http.StatusInternalServerError, queried: true,
			configure: func(m *handlerFakeMySQL) { m.latestTurnUsageErr = errFakeHandler },
			want:      `{"error":{"code":"INTERNAL","message":"context usage lookup failed"}}`,
		},
		{
			name: "malformed usage", status: http.StatusInternalServerError, queried: true,
			configure: func(m *handlerFakeMySQL) { m.latestTurnUsageFound.UsageJSON = `{"meta":` },
			want:      `{"error":{"code":"INTERNAL","message":"context usage lookup failed"}}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newSessionHandlerEnv(t, nil)
			env.mysql.latestTurnUsageFound = &model.TurnUsage{
				SessionID: "sess-1", TraceID: "run-previous", Model: "historical-model",
				UsageJSON: `{"meta":{"context_tokens":90000,"max_context_tokens":200000,"input_budget_tokens":159904}}`,
				CreatedAt: time.Date(2026, 11, 16, 12, 0, 0, 123000000, time.UTC),
			}
			if tc.configure != nil {
				tc.configure(env.mysql)
			}
			env.engine.GET("/api/v1/sessions/:session_id/context-usage", env.h.GetContextUsage)
			w := httptest.NewRecorder()
			env.engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/sessions/sess-1/context-usage", nil))
			assert.Equal(t, tc.status, w.Code)
			assert.JSONEq(t, tc.want, w.Body.String())
			if tc.queried {
				assert.Equal(t, 1, env.mysql.latestTurnUsageCalls)
				assert.Equal(t, "sess-1", env.mysql.latestTurnUsageSessionID)
			} else {
				assert.Zero(t, env.mysql.latestTurnUsageCalls, "do not read usage before confirming ownership")
			}
			assert.Zero(t, env.redis.getCalls, "snapshot queries must not read message caches")
			assert.Zero(t, env.redis.getCompactionCalls)
			var doc map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &doc))
		})
	}
}
