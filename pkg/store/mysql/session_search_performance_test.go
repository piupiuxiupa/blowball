package mysql

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSessionContentSearch_PerformanceMySQL is intentionally opt-in: it seeds
// 20,000 real rows and records actual EXPLAIN ANALYZE plans. It never runs on
// the fake/in-memory path and is not part of the ordinary unit-test workload.
func TestSessionContentSearch_PerformanceMySQL(t *testing.T) {
	if os.Getenv("MYSQL_SEARCH_PERF") != "1" {
		t.Skip("MYSQL_SEARCH_PERF=1 required; skipping real-MySQL search performance test")
	}
	store, cleanup := setupSessionSearchStore(t)
	defer cleanup()
	seedSessionSearchPerformanceData(t, store)
	execSQLFile(t, store, "../../../migrations/mysql/036_session_content_search.sql")
	ctx := context.Background()

	for _, tt := range []struct {
		name         string
		query        string
		minimumRows  int
		expectCursor bool
	}{
		{name: "chinese", query: "季度报告", minimumRows: 10},
		{name: "english", query: "quarterly report", minimumRows: 20, expectCursor: true},
		{name: "common token", query: "common", minimumRows: 20, expectCursor: true},
		{name: "special operators", query: "+季度*"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rows, next, err := store.SearchSessionContent(ctx, "perf-u00", searchParams(tt.query, 20))
			require.NoError(t, err)
			assert.GreaterOrEqual(t, len(rows), tt.minimumRows)
			assert.Equal(t, tt.expectCursor, next != "")
			for _, row := range rows {
				assert.True(t, strings.HasPrefix(row.SessionID, "perf-u00-"), "owner isolation leaked %s", row.SessionID)
			}
		})
	}

	query := sessionContentSearchSQL(interactiveTables)
	for _, queryText := range []string{"季度报告", "quarterly report", "common"} {
		args := []any{"perf-u00", queryText, "", time.Unix(0, 0).UTC(), time.Unix(0, 0).UTC(), "", 21}
		var plan string
		require.NoError(t, store.db.GetContext(ctx, &plan, "EXPLAIN ANALYZE "+query, args...))
		t.Logf("MySQL 8.0 search plan for %q (20,000 messages, 1,000 sessions, 10 users):\n%s", queryText, plan)
		assert.Contains(t, plan, "idx_messages_content_ngram")
	}
}

func seedSessionSearchPerformanceData(t *testing.T, store *Store) {
	t.Helper()
	ctx := context.Background()
	base := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	for user := range 10 {
		userID := fmt.Sprintf("perf-u%02d", user)
		sessionValues := make([]string, 0, 100)
		sessionArgs := make([]any, 0, 400)
		titleValues := make([]string, 0, 100)
		titleArgs := make([]any, 0, 200)
		messageValues := make([]string, 0, 2000)
		messageArgs := make([]any, 0, 20000)
		for session := range 100 {
			sessionID := fmt.Sprintf("perf-u%02d-s%03d", user, session)
			updated := base.Add(time.Duration(user*1000+session) * time.Second)
			sessionValues = append(sessionValues, "(?, ?, 'trace-search', ?, ?)")
			sessionArgs = append(sessionArgs, sessionID, userID, updated, updated)
			titleValues = append(titleValues, "(?, ?, 'trace-search')")
			titleArgs = append(titleArgs, sessionID, fmt.Sprintf("Report %03d", session))
			for index := range 20 {
				agent, role, eventType := "Confucius", "assistant", "message"
				content := "普通消息 ordinary"
				var runID, instanceID any
				switch index {
				case 0:
					agent, role, eventType = "user", "user", "message"
					if session%10 == 0 {
						content = "季度报告 quarterly report common 用户正文"
					} else {
						content = "普通正文 quarterly report common"
					}
				case 1:
					if session%20 == 0 {
						content = "季度报告 根回复"
					}
				case 2:
					eventType = "token"
					content = "legacy quarterly report"
				case 3:
					agent = "worker"
					content = "季度报告 quarterly report common 子代理"
					runID, instanceID = "run-perf", "instance-perf"
				case 4:
					role, eventType = "tool", "tool_result"
					content = "季度报告 quarterly report common 工具"
				}
				messageValues = append(messageValues, "(?, ?, ?, ?, ?, ?, ?, 'trace-search', ?, ?)")
				messageArgs = append(messageArgs,
					sessionID,
					base.Add(time.Duration(session*20+index)*time.Millisecond),
					agent,
					index,
					role,
					eventType,
					content,
					runID,
					instanceID,
				)
			}
		}
		_, err := store.db.ExecContext(ctx, "INSERT INTO sessions (session_id, user_id, trace_id, update_time, create_time) VALUES "+strings.Join(sessionValues, ","), sessionArgs...)
		require.NoError(t, err)
		_, err = store.db.ExecContext(ctx, "INSERT INTO titles (session_id, title, trace_id) VALUES "+strings.Join(titleValues, ","), titleArgs...)
		require.NoError(t, err)
		_, err = store.db.ExecContext(ctx, "INSERT INTO messages (session_id, msg_time, agent, msg_index, role, event_type, content, trace_id, run_id, agent_instance_id) VALUES "+strings.Join(messageValues, ","), messageArgs...)
		require.NoError(t, err)
	}
}
