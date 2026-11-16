package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/lush/blowball/pkg/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSessionService_GetContextUsage(t *testing.T) {
	const validMeta = `{"total":{"total_tokens":145000},"meta":{"context_tokens":90000,"max_context_tokens":200000,"input_budget_tokens":159904}}`
	for _, tc := range []struct {
		name      string
		usageJSON string
		mutate    func(*model.TurnUsage)
		available bool
		wantErr   bool
	}{
		{name: "valid snapshot ignores cumulative cost and redundant context column", usageJSON: validMeta, available: true},
		{name: "legacy row", usageJSON: `{"meta":{"context_tokens":90000}}`},
		{name: "missing context", usageJSON: `{"meta":{"max_context_tokens":200000,"input_budget_tokens":159904}}`},
		{name: "zero context", usageJSON: `{"meta":{"context_tokens":0,"max_context_tokens":200000,"input_budget_tokens":159904}}`},
		{name: "negative context", usageJSON: `{"meta":{"context_tokens":-1,"max_context_tokens":200000,"input_budget_tokens":159904}}`},
		{name: "missing window", usageJSON: `{"meta":{"context_tokens":90000,"input_budget_tokens":159904}}`},
		{name: "zero window", usageJSON: `{"meta":{"context_tokens":90000,"max_context_tokens":0,"input_budget_tokens":159904}}`},
		{name: "negative window", usageJSON: `{"meta":{"context_tokens":90000,"max_context_tokens":-1,"input_budget_tokens":159904}}`},
		{name: "missing budget", usageJSON: `{"meta":{"context_tokens":90000,"max_context_tokens":200000}}`},
		{name: "zero budget", usageJSON: `{"meta":{"context_tokens":90000,"max_context_tokens":200000,"input_budget_tokens":0}}`},
		{name: "negative budget", usageJSON: `{"meta":{"context_tokens":90000,"max_context_tokens":200000,"input_budget_tokens":-1}}`},
		{name: "missing meta", usageJSON: `{}`},
		{name: "null meta", usageJSON: `{"meta":null}`},
		{name: "null usage", usageJSON: `null`},
		{name: "missing model", usageJSON: validMeta, mutate: func(row *model.TurnUsage) { row.Model = "" }},
		{name: "blank model", usageJSON: validMeta, mutate: func(row *model.TurnUsage) { row.Model = "  " }},
		{name: "missing run", usageJSON: validMeta, mutate: func(row *model.TurnUsage) { row.TraceID = "" }},
		{name: "blank run", usageJSON: validMeta, mutate: func(row *model.TurnUsage) { row.TraceID = "  " }},
		{name: "missing measurement time", usageJSON: validMeta, mutate: func(row *model.TurnUsage) { row.CreatedAt = time.Time{} }},
		{name: "malformed JSON", usageJSON: `{"meta":`, wantErr: true},
		{name: "empty JSON", wantErr: true},
		{name: "wrong meta type", usageJSON: `{"meta":[]}`, wantErr: true},
		{name: "non-integer context", usageJSON: `{"meta":{"context_tokens":1.5,"max_context_tokens":200000,"input_budget_tokens":159904}}`, wantErr: true},
		{name: "string budget", usageJSON: `{"meta":{"context_tokens":90000,"max_context_tokens":200000,"input_budget_tokens":"159904"}}`, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			row := &model.TurnUsage{
				ID: 2, SessionID: "session-1", TraceID: "run-2", UserID: "user-1", Model: "historical-model",
				UsageJSON: tc.usageJSON, TotalTokens: 999999, ContextTokens: 999999,
				CreatedAt: time.Date(2026, 11, 16, 20, 0, 0, 123000000, time.FixedZone("UTC+8", 8*60*60)),
			}
			if tc.mutate != nil {
				tc.mutate(row)
			}
			store := &fakeMySQLStore{latestTurnUsageFound: row}
			svc := NewSessionService(SessionDeps{MySQL: store})
			got, err := svc.GetContextUsage(t.Context(), "session-1")
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			raw, err := json.Marshal(got)
			require.NoError(t, err)
			if tc.available {
				assert.JSONEq(t, `{"available":true,"session_id":"session-1","run_id":"run-2","model":"historical-model","context_tokens":90000,"max_context_tokens":200000,"input_budget_tokens":159904,"remaining_tokens":69904,"measurement_basis":"last_turn_provider_usage","measured_at":"2026-11-16T12:00:00.123Z"}`, string(raw))
			} else {
				assert.JSONEq(t, `{"available":false,"session_id":"session-1"}`, string(raw), "unavailable snapshots must omit all snapshot fields")
			}
			assert.Equal(t, 1, store.latestTurnUsageCalls, "read exactly one latest row, without fallback")
			assert.Equal(t, "session-1", store.latestTurnUsageSessionID)
		})
	}
}

func TestSessionService_GetContextUsageRemainingZero(t *testing.T) {
	for _, contextTokens := range []int{159904, 200000} {
		t.Run(strconv.Itoa(contextTokens), func(t *testing.T) {
			store := &fakeMySQLStore{latestTurnUsageFound: &model.TurnUsage{
				SessionID: "session-1", TraceID: "run-1", Model: "model-1", CreatedAt: time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC),
				UsageJSON: fmt.Sprintf(`{"total":{"total_tokens":999999},"meta":{"context_tokens":%d,"max_context_tokens":200000,"input_budget_tokens":159904}}`, contextTokens),
			}}
			got, err := NewSessionService(SessionDeps{MySQL: store}).GetContextUsage(t.Context(), "session-1")
			require.NoError(t, err)
			raw, err := json.Marshal(got)
			require.NoError(t, err)
			var doc map[string]any
			require.NoError(t, json.Unmarshal(raw, &doc))
			assert.Equal(t, true, doc["available"])
			assert.Contains(t, doc, "remaining_tokens")
			assert.Equal(t, float64(0), doc["remaining_tokens"])
		})
	}
}

func TestSessionService_GetContextUsageNoRows(t *testing.T) {
	got, err := NewSessionService(SessionDeps{MySQL: &fakeMySQLStore{}}).GetContextUsage(t.Context(), "empty-session")
	require.NoError(t, err)
	raw, err := json.Marshal(got)
	require.NoError(t, err)
	assert.JSONEq(t, `{"available":false,"session_id":"empty-session"}`, string(raw))
}

func TestSessionService_GetContextUsageStorageError(t *testing.T) {
	storeErr := errors.New("database unavailable")
	got, err := NewSessionService(SessionDeps{MySQL: &fakeMySQLStore{latestTurnUsageErr: storeErr}}).GetContextUsage(t.Context(), "session-1")
	require.ErrorIs(t, err, storeErr)
	assert.False(t, got.Available)
}
