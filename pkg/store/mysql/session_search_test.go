package mysql

import (
	"context"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cursorpkg "github.com/lush/blowball/pkg/cursor"
	"github.com/lush/blowball/pkg/model"
)

func TestSessionContentSearchSQL_ScopeAndStablePagination(t *testing.T) {
	query := strings.Join(strings.Fields(sessionContentSearchSQL(interactiveTables)), " ")
	assert.Contains(t, query, "MATCH(m.content) AGAINST (? IN NATURAL LANGUAGE MODE)")
	assert.Contains(t, query, "s.user_id = ?")
	assert.Contains(t, query, "m.agent = 'user'")
	assert.Contains(t, query, "m.agent = 'Confucius'")
	assert.Contains(t, query, "m.event_type IN ('message', 'token')")
	assert.Contains(t, query, "COALESCE(m.run_id, '') = ''")
	assert.Contains(t, query, "COALESCE(m.agent_instance_id, '') = ''")
	assert.Contains(t, query, "ROW_NUMBER() OVER (PARTITION BY m.session_id ORDER BY m.msg_time DESC, m.id DESC)")
	assert.Contains(t, query, "matched.update_time < ?")
	assert.Contains(t, query, "matched.session_id < ?")
	assert.Contains(t, query, "ORDER BY matched.update_time DESC, matched.session_id DESC")
	assert.Contains(t, query, "LIMIT ?")
	assert.NotContains(t, strings.ToUpper(query), "LIKE")
	assert.NotContains(t, query, "scheduled_")
	assert.NotContains(t, query, "_deleted")
	assert.NotContains(t, query, "tool_calls")
}

func TestSessionContentSearchSQL_WindowProjectionExcludesContent(t *testing.T) {
	query := strings.Join(strings.Fields(sessionContentSearchSQL(interactiveTables)), " ")
	window := strings.Index(query, "ROW_NUMBER() OVER")
	require.GreaterOrEqual(t, window, 0)
	projection := strings.LastIndex(query[:window], "SELECT")
	require.GreaterOrEqual(t, projection, 0)
	assert.NotContains(t, query[projection:window], "content", "window input must not materialize MEDIUMTEXT bodies")
}

func TestSessionContentSearch_ScheduledSourceRejected(t *testing.T) {
	store := &SessionStore{tables: scheduledTables}
	_, _, err := store.SearchSessionContent(t.Context(), "user-a", searchParams("report", 20))
	assert.Error(t, err)
}

func TestSessionContentSnippet_RuneSafeAndBounded(t *testing.T) {
	longContent := strings.Repeat("前", 300) + "季度报告" + strings.Repeat("后", 300)
	tests := []struct {
		name       string
		content    string
		query      string
		contains   string
		prefix     string
		suffix     string
		wantBounds bool
	}{
		{name: "short chinese", content: "季度报告", query: "季度报告", contains: "季度报告"},
		{name: "centered chinese", content: longContent, query: "季度报告", contains: "季度报告", prefix: "…", suffix: "…", wantBounds: true},
		{name: "case insensitive english", content: strings.Repeat("a", 200) + "Quarterly Report" + strings.Repeat("b", 200), query: "quarterly report", contains: "Quarterly Report", wantBounds: true},
		{name: "fallback is plain text", content: "<mark>" + strings.Repeat("正文", 200), query: "不存在", prefix: "<mark>", suffix: "…", wantBounds: true},
		{name: "emoji remains valid", content: strings.Repeat("📊", 300), query: "报告", suffix: "…", wantBounds: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := sessionContentSnippet(tt.content, tt.query)
			assert.True(t, utf8.ValidString(got))
			assert.LessOrEqual(t, utf8.RuneCountInString(got), model.SessionContentSearchSnippetRunes)
			if tt.contains != "" {
				assert.Contains(t, got, tt.contains)
			}
			if tt.prefix != "" {
				assert.True(t, strings.HasPrefix(got, tt.prefix), "snippet %q", got)
			}
			if tt.suffix != "" {
				assert.True(t, strings.HasSuffix(got, tt.suffix), "snippet %q", got)
			}
			assert.NotContains(t, got, "<mark>季度</mark>", "server must not add HTML highlighting")
		})
	}
}

func setupSessionSearchStore(t *testing.T) (*Store, func()) {
	t.Helper()
	store, cleanup := setupArchiveTestStore(t)
	if !testBackendIsPostgres() {
		_, err := store.db.ExecContext(context.Background(), `ALTER TABLE messages
			ADD COLUMN run_id CHAR(64) NULL,
			ADD COLUMN agent_instance_id CHAR(24) NULL`)
		require.NoError(t, err)
	}
	return store, cleanup
}

func insertSearchSession(t *testing.T, store *Store, sessionID, userID, title string, updateTime time.Time) {
	t.Helper()
	_, err := store.db.ExecContext(context.Background(), `INSERT INTO sessions
		(session_id, user_id, trace_id, update_time, create_time) VALUES (?, ?, 'trace-search', ?, ?)`,
		sessionID, userID, updateTime, updateTime)
	require.NoError(t, err)
	if title != "" {
		_, err = store.db.ExecContext(context.Background(), `INSERT INTO titles
			(session_id, title, trace_id) VALUES (?, ?, 'trace-search')`, sessionID, title)
		require.NoError(t, err)
	}
}

func insertSearchMessage(t *testing.T, store *Store, sessionID, agent, role, eventType string, msgTime time.Time, msgIndex int, content, runID, instanceID string) int64 {
	t.Helper()
	id, err := store.db.InsertIDContext(context.Background(), `INSERT INTO messages
		(session_id, msg_time, agent, msg_index, role, event_type, content, trace_id, run_id, agent_instance_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, 'trace-search', ?, ?)`,
		sessionID, msgTime, agent, msgIndex, role, eventType, content, nilIfEmpty(runID), nilIfEmpty(instanceID))
	require.NoError(t, err)
	return id
}

func searchParams(query string, limit int) model.SessionContentSearchParams {
	return model.SessionContentSearchParams{Query: query, Limit: limit}
}

func TestSessionContentSearch_RealMySQLScopeAndPagination(t *testing.T) {
	store, cleanup := setupSessionSearchStore(t)
	defer cleanup()
	if !testBackendIsPostgres() {
		execSQLFile(t, store, "../../../migrations/mysql/036_session_content_search.sql")
	}
	ctx := context.Background()
	base := time.Unix(1_700_000_000, 0).UTC()

	insertSearchSession(t, store, "s-1", "user-a", "Alpha", base.Add(1000*time.Second))
	insertSearchSession(t, store, "s-2", "user-a", "Beta", base.Add(1000*time.Second))
	insertSearchSession(t, store, "s-3", "user-a", "", base.Add(900*time.Second))
	insertSearchSession(t, store, "s-other", "user-b", "Other", base.Add(1100*time.Second))

	insertSearchMessage(t, store, "s-1", "user", "user", "message", base.Add(100*time.Second), 0, "季度报告 旧版", "", "")
	wantMessageID := insertSearchMessage(t, store, "s-1", "Confucius", "assistant", "message", base.Add(200*time.Second), 1, "季度报告 最终版", "", "")
	insertSearchMessage(t, store, "s-1", "worker", "assistant", "message", base.Add(300*time.Second), 2, "季度报告 子 Agent", "run-sub", "instance-sub")
	insertSearchMessage(t, store, "s-1", "Confucius", "tool", "tool_result", base.Add(400*time.Second), 3, "季度报告 工具", "", "")
	insertSearchMessage(t, store, "s-1", "Confucius", "assistant", "reasoning", base.Add(500*time.Second), 4, "季度报告 推理", "", "")
	insertSearchMessage(t, store, "s-1", "Confucius", "assistant", "agent_start", base.Add(600*time.Second), 5, "季度报告 生命周期", "", "")
	insertSearchMessage(t, store, "s-2", "user", "user", "message", base.Add(100*time.Second), 0, "季度报告 第二会话", "", "")
	insertSearchMessage(t, store, "s-3", "Confucius", "assistant", "token", base.Add(100*time.Second), 0, "季度报告 遗留正文", "", "")
	insertSearchMessage(t, store, "s-other", "user", "user", "message", base.Add(100*time.Second), 0, "季度报告 其他用户", "", "")
	_, err := store.db.ExecContext(ctx, `INSERT INTO messages_deleted
		(id, session_id, msg_time, agent, msg_index, role, event_type, content, trace_id, deletion_id)
		VALUES (9999, 'deleted-session', ?, 'user', 0, 'user', 'message', '季度报告 已删除', 'trace-search', 'deletion-search')`, base)
	require.NoError(t, err)

	first, next, err := store.SearchSessionContent(ctx, "user-a", searchParams("季度报告", 2))
	require.NoError(t, err)
	require.Len(t, first, 2)
	assert.Equal(t, "s-2", first[0].SessionID)
	assert.Equal(t, "s-1", first[1].SessionID, "same update_time uses session_id descending")
	assert.Equal(t, "Alpha", first[1].Title)
	assert.Equal(t, wantMessageID, first[1].Match.MessageID)
	assert.Contains(t, first[1].Match.Snippet, "最终版")
	assert.NotEmpty(t, next)

	decoded, err := cursorpkg.DecodeSessionSearch(next, "季度报告")
	require.NoError(t, err)
	secondParams := searchParams("季度报告", 2)
	secondParams.AfterUpdateTime = decoded.UpdateTime
	secondParams.AfterSessionID = decoded.SessionID
	second, next, err := store.SearchSessionContent(ctx, "user-a", secondParams)
	require.NoError(t, err)
	require.Len(t, second, 1)
	assert.Equal(t, "s-3", second[0].SessionID)
	assert.Equal(t, "季度报告 遗留正文", second[0].Match.Snippet)
	assert.Empty(t, next)

	other, next, err := store.SearchSessionContent(ctx, "user-b", searchParams("季度报告", 20))
	require.NoError(t, err)
	require.Len(t, other, 1)
	assert.Equal(t, "s-other", other[0].SessionID)
	assert.Empty(t, next)
}

func TestSessionContentSearchMigration_ExistingRowsAndRollback(t *testing.T) {
	if testBackendIsPostgres() {
		t.Skip("MySQL ngram migration test; PostgreSQL uses the projection + pg_search migration track")
	}
	store, cleanup := setupSessionSearchStore(t)
	defer cleanup()
	ctx := context.Background()
	insertSearchSession(t, store, "existing", "user-a", "", time.Unix(1_700_000_000, 0).UTC())
	insertSearchMessage(t, store, "existing", "user", "user", "message", time.Unix(1_700_000_000, 0).UTC(), 0, "既有消息 季度报告", "", "")

	execSQLFile(t, store, "../../../migrations/mysql/036_session_content_search.sql")
	rows, next, err := store.SearchSessionContent(ctx, "user-a", searchParams("季度报告", 20))
	require.NoError(t, err)
	require.Len(t, rows, 1, "existing rows need no backfill")
	assert.Empty(t, next)

	_, err = store.db.ExecContext(ctx, "ALTER TABLE messages DROP INDEX idx_messages_content_ngram")
	require.NoError(t, err)
	var indexCount int
	require.NoError(t, store.db.GetContext(ctx, &indexCount, `SELECT COUNT(*) FROM information_schema.statistics
		WHERE table_schema = DATABASE() AND table_name = 'messages' AND index_name = 'idx_messages_content_ngram'`))
	assert.Zero(t, indexCount)
}
