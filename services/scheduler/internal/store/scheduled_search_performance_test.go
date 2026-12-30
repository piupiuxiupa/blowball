package store

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/cursor"
	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/store/dialect"
	mysqlstore "github.com/lush/blowball/pkg/store/mysql"
)

const (
	perfBigUser    = "perf-u00"
	perfTaskScope  = "perf-u00-t00000"
	perfWarmupRuns = 3
	perfWarmRuns   = 50
)

var perfSessionCounts = []int{600, 45, 45, 45, 45, 44, 44, 44, 44, 44}
var perfTaskCounts = []int{1200, 89, 89, 89, 89, 89, 89, 89, 89, 88}

type perfDataset struct {
	tasks    []perfTaskMeta
	sessions []perfSessionMeta
}

type perfTaskMeta struct {
	ID, UserID, Name, Prompt string
	UpdateTime               time.Time
	Deleted                  bool
}

type perfSessionMeta struct {
	ID, UserID, TaskID, Title string
	UpdateTime                time.Time
	Seq                       int
}

func perfBase() time.Time { return time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC) }

func perfFiller() string {
	return strings.Repeat("补充内容示例说明记录文本数据", 8)
}

func perfSessionTitle(seq int) string {
	switch {
	case seq%10 == 0:
		return fmt.Sprintf("季度报告 会话主题 %04d", seq)
	case seq%20 == 1:
		return fmt.Sprintf("Quarterly Report %04d", seq)
	case seq%25 == 2:
		return fmt.Sprintf("ReportPayload_v2 分析 %04d", seq)
	case seq%4 == 3:
		return fmt.Sprintf("common 任务会话 %04d", seq)
	default:
		return fmt.Sprintf("普通任务会话 %04d", seq)
	}
}

func perfTaskName(seq int) string {
	switch {
	case seq%10 == 0:
		return fmt.Sprintf("季度报告 任务 %05d", seq)
	case seq%7 == 0:
		return fmt.Sprintf("ReportPayload_v2 任务 %05d", seq)
	default:
		return fmt.Sprintf("日常任务 %05d", seq)
	}
}

func perfTaskPrompt(seq int) string {
	parts := []string{fmt.Sprintf("任务指令 %05d", seq)}
	if seq%5 == 0 {
		parts = append(parts, "生成 quarterly report 和 季度报告")
	}
	if seq%3 == 0 {
		parts = append(parts, "common report workflow")
	}
	if seq%25 == 0 {
		parts = append(parts, "ReportPayload_v2")
	}
	parts = append(parts, perfFiller())
	return strings.Join(parts, " ")
}

func perfSessionMessage(seq, idx int) (agent, role, eventType, content, runID, instanceID string) {
	switch {
	case idx < 16:
		if idx <= 2 {
			agent, role, eventType = "user", "user", "message"
		} else {
			agent, role, eventType = "Confucius", "assistant", "message"
			if idx%2 == 1 {
				eventType = "token"
			}
		}
		switch idx {
		case 0:
			switch {
			case seq%10 == 0:
				content = "季度报告 用户正文 旧版"
			case seq%25 == 2:
				content = "ReportPayload_v2 用户提交"
			default:
				content = "用户问题"
			}
		case 1:
			if seq%10 == 0 {
				content = "季度报告 用户补充"
			} else {
				content = "用户补充问题"
			}
		case 2:
			switch {
			case seq%5 == 0:
				content = "quarterly report 用户请求"
			case seq%25 == 2:
				content = "ReportPayload_v2 结构说明"
			default:
				content = "用户第三个问题"
			}
		case 3:
			if seq%10 == 0 {
				content = "季度报告 助手最终回复"
			} else {
				content = "助手最终回复"
			}
		case 4:
			if seq%10 == 0 {
				content = "季度报告 遗留正文"
			} else {
				content = "助手遗留正文"
			}
		default:
			content = fmt.Sprintf("助手正文 idx %02d", idx)
		}
		if seq%5 == 0 {
			content += " common"
		}
		if seq%3 == 0 || idx%4 == 0 {
			content += " " + perfFiller()
		}
		return agent, role, eventType, content, "", ""
	case idx == 16, idx == 17, idx == 18, idx == 19:
		event := "tool_result"
		content := "工具结果"
		runID, instanceID = "", ""
		switch idx {
		case 16:
			agent, role, event, content = "Confucius", "tool", "tool_result", "工具结果"
		case 17:
			agent, role, event, content = "Confucius", "assistant", "reasoning", "推理"
		case 18:
			agent, role, event, content, runID, instanceID = "worker", "assistant", "message", "子代理", "run-sub", "inst-sub"
		default:
			agent, role, event, content = "Confucius", "assistant", "agent_start", "生命周期"
		}
		if seq%10 == 0 {
			content += " 季度报告"
		}
		if seq%5 == 0 {
			content += " common"
		}
		if seq%25 == 2 {
			content += " ReportPayload_v2"
		}
		return agent, role, event, content, runID, instanceID
	default:
		return "Confucius", "assistant", "agent_start", "生命周期", "", ""
	}
}

func generatePerfDataset() perfDataset {
	base := perfBase()
	ds := perfDataset{}
	taskSeq := 0
	for u, count := range perfTaskCounts {
		userID := fmt.Sprintf("perf-u%02d", u)
		for j := 0; j < count; j++ {
			seq := taskSeq
			taskSeq++
			ds.tasks = append(ds.tasks, perfTaskMeta{
				ID:         fmt.Sprintf("perf-u%02d-t%05d", u, j),
				UserID:     userID,
				Name:       perfTaskName(seq),
				Prompt:     perfTaskPrompt(seq),
				UpdateTime: base.Add(time.Duration(seq+1) * time.Minute),
				Deleted:    seq%50 == 49,
			})
		}
	}
	sessionSeq := 0
	for u, count := range perfSessionCounts {
		userID := fmt.Sprintf("perf-u%02d", u)
		activeTasks := 20
		if u == 0 {
			activeTasks = 50
		}
		for j := 0; j < count; j++ {
			seq := sessionSeq
			sessionSeq++
			ds.sessions = append(ds.sessions, perfSessionMeta{
				ID:         fmt.Sprintf("perf-u%02d-s%04d", u, j),
				UserID:     userID,
				TaskID:     fmt.Sprintf("perf-u%02d-t%05d", u, j%activeTasks),
				Title:      perfSessionTitle(seq),
				UpdateTime: base.Add(time.Duration(seq+1) * time.Hour),
				Seq:        seq,
			})
		}
	}
	return ds
}

func perfNilIfEmpty(v string) any {
	if v == "" {
		return nil
	}
	return v
}

func perfInsertBatch(t *testing.T, st *Store, table string, columns []string, rows [][]any) {
	t.Helper()
	if len(rows) == 0 {
		return
	}
	perRow := len(columns)
	chunk := 5000 / perRow
	if chunk < 1 {
		chunk = 1
	}
	ctx := context.Background()
	for start := 0; start < len(rows); start += chunk {
		end := min(start+chunk, len(rows))
		var b strings.Builder
		b.WriteString("INSERT INTO " + table + " (" + strings.Join(columns, ", ") + ") VALUES ")
		args := make([]any, 0, (end-start)*perRow)
		for i := start; i < end; i++ {
			if i > start {
				b.WriteByte(',')
			}
			b.WriteByte('(')
			for c := 0; c < perRow; c++ {
				if c > 0 {
					b.WriteByte(',')
				}
				b.WriteByte('?')
				args = append(args, rows[i][c])
			}
			b.WriteByte(')')
		}
		_, err := st.db.ExecContext(ctx, b.String(), args...)
		require.NoError(t, err)
	}
}

func seedPerfDataset(t *testing.T, st *Store) perfDataset {
	t.Helper()
	ds := generatePerfDataset()
	base := perfBase()

	taskRows := make([][]any, 0, len(ds.tasks))
	for _, task := range ds.tasks {
		var deletedAt any
		if task.Deleted {
			deletedAt = base.Add(-time.Hour)
		}
		taskRows = append(taskRows, []any{task.ID, task.UserID, task.Name, task.Prompt, "cron", "UTC", deletedAt, task.UpdateTime, task.UpdateTime})
	}
	perfInsertBatch(t, st, "scheduled_tasks",
		[]string{"task_id", "user_id", "name", "prompt", "schedule_type", "timezone", "deleted_at", "update_time", "create_time"}, taskRows)

	sessionRows := make([][]any, 0, len(ds.sessions))
	titleRows := make([][]any, 0, len(ds.sessions))
	messageRows := make([][]any, 0, len(ds.sessions)*20)
	for _, sess := range ds.sessions {
		sessionRows = append(sessionRows, []any{
			sess.ID, sess.UserID, sess.TaskID,
			fmt.Sprintf("occ-%s", sess.ID), fmt.Sprintf("run-%s", sess.ID),
			"perf-trace", sess.UpdateTime, sess.UpdateTime,
		})
		titleRows = append(titleRows, []any{sess.ID, sess.Title, "perf-trace"})
		for idx := 0; idx < 20; idx++ {
			agent, role, eventType, content, runID, instanceID := perfSessionMessage(sess.Seq, idx)
			msgTime := sess.UpdateTime.Add(-time.Duration(20-idx) * time.Second)
			messageRows = append(messageRows, []any{
				sess.ID, msgTime, agent, idx, role, eventType, content, "perf-trace",
				perfNilIfEmpty(runID), perfNilIfEmpty(instanceID),
			})
		}
	}
	perfInsertBatch(t, st, "scheduled_sessions",
		[]string{"session_id", "user_id", "task_id", "occurrence_id", "run_id", "trace_id", "update_time", "create_time"}, sessionRows)
	perfInsertBatch(t, st, "scheduled_titles",
		[]string{"session_id", "title", "trace_id"}, titleRows)
	perfInsertBatch(t, st, "scheduled_messages",
		[]string{"session_id", "msg_time", "agent", "msg_index", "role", "event_type", "content", "trace_id", "run_id", "agent_instance_id"}, messageRows)
	return ds
}

func runPerfWriteBenchmark(t *testing.T, st *Store, userID, prefix string) time.Duration {
	t.Helper()
	base := perfBase()
	const tasks, sessions, messagesPerSession = 1000, 1000, 5
	start := time.Now()
	ctx := context.Background()

	taskRows := make([][]any, 0, tasks)
	for i := 0; i < tasks; i++ {
		at := base.Add(time.Duration(i) * time.Second)
		taskRows = append(taskRows, []any{
			fmt.Sprintf("%s-t%05d", prefix, i), userID,
			fmt.Sprintf("write bench task %05d", i), fmt.Sprintf("write bench prompt %05d %s", i, perfFiller()),
			"cron", "UTC", nil, at, at,
		})
	}
	perfInsertBatch(t, st, "scheduled_tasks",
		[]string{"task_id", "user_id", "name", "prompt", "schedule_type", "timezone", "deleted_at", "update_time", "create_time"}, taskRows)

	sessionRows := make([][]any, 0, sessions)
	titleRows := make([][]any, 0, sessions)
	messageRows := make([][]any, 0, sessions*messagesPerSession)
	for i := 0; i < sessions; i++ {
		id := fmt.Sprintf("%s-s%05d", prefix, i)
		at := base.Add(time.Duration(i) * time.Second)
		taskID := fmt.Sprintf("%s-t%05d", prefix, i%tasks)
		sessionRows = append(sessionRows, []any{id, userID, taskID, "occ-" + id, "run-" + id, "perf-trace", at, at})
		titleRows = append(titleRows, []any{id, fmt.Sprintf("write bench title %05d", i), "perf-trace"})
		for idx := 0; idx < messagesPerSession; idx++ {
			messageRows = append(messageRows, []any{
				id, at.Add(time.Duration(idx) * time.Millisecond), "user", idx, "user", "message",
				fmt.Sprintf("write bench message %05d %s", idx, perfFiller()), "perf-trace", nil, nil,
			})
		}
	}
	perfInsertBatch(t, st, "scheduled_sessions",
		[]string{"session_id", "user_id", "task_id", "occurrence_id", "run_id", "trace_id", "update_time", "create_time"}, sessionRows)
	perfInsertBatch(t, st, "scheduled_titles", []string{"session_id", "title", "trace_id"}, titleRows)
	perfInsertBatch(t, st, "scheduled_messages",
		[]string{"session_id", "msg_time", "agent", "msg_index", "role", "event_type", "content", "trace_id", "run_id", "agent_instance_id"}, messageRows)
	elapsed := time.Since(start)
	_, err := st.db.ExecContext(ctx, "DELETE FROM scheduled_sessions WHERE user_id = ?", userID)
	require.NoError(t, err)
	_, err = st.db.ExecContext(ctx, "DELETE FROM scheduled_tasks WHERE user_id = ?", userID)
	require.NoError(t, err)
	return elapsed
}

func applyPerfMigration(t *testing.T, st *Store, backend dialect.Backend, dsn string) time.Duration {
	t.Helper()
	path := "../../../../migrations/mysql/042_scheduled_content_search.sql"
	if backend == dialect.PostgresBackend {
		path = "../../../../migrations/postgres/042_scheduled_content_search.sql"
	}
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	start := time.Now()
	if backend == dialect.PostgresBackend {
		ctx := context.Background()
		cfg, err := pgx.ParseConfig(dsn)
		require.NoError(t, err)
		conn, err := pgx.ConnectConfig(ctx, cfg)
		require.NoError(t, err)
		defer func() { _ = conn.Close(ctx) }()
		if _, err := conn.PgConn().Exec(ctx, string(raw)).ReadAll(); err != nil {
			t.Fatalf("apply %s: %v", path, err)
		}
	} else {
		var stmt strings.Builder
		for line := range strings.SplitSeq(string(raw), "\n") {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" || strings.HasPrefix(trimmed, "--") {
				continue
			}
			stmt.WriteString(line)
			stmt.WriteString("\n")
			if strings.HasSuffix(trimmed, ";") {
				_, err := st.db.ExecContext(context.Background(), stmt.String())
				require.NoError(t, err, stmt.String())
				stmt.Reset()
			}
		}
		require.Empty(t, strings.TrimSpace(stmt.String()))
	}
	return time.Since(start)
}

func logPerfSizes(t *testing.T, st *Store, backend dialect.Backend) {
	t.Helper()
	ctx := context.Background()
	if backend == dialect.PostgresBackend {
		rows, err := st.db.QueryxContext(ctx, `SELECT 'scheduled_tasks', pg_size_pretty(pg_total_relation_size('scheduled_tasks'))
UNION ALL SELECT 'scheduled_sessions', pg_size_pretty(pg_total_relation_size('scheduled_sessions'))
UNION ALL SELECT 'scheduled_titles', pg_size_pretty(pg_total_relation_size('scheduled_titles'))
UNION ALL SELECT 'scheduled_messages', pg_size_pretty(pg_total_relation_size('scheduled_messages'))
UNION ALL SELECT 'scheduled_task_search_projection', pg_size_pretty(pg_total_relation_size('scheduled_task_search_projection'))
UNION ALL SELECT 'scheduled_title_search_projection', pg_size_pretty(pg_total_relation_size('scheduled_title_search_projection'))
UNION ALL SELECT 'scheduled_message_search_projection', pg_size_pretty(pg_total_relation_size('scheduled_message_search_projection'))`)
		require.NoError(t, err)
		defer rows.Close()
		for rows.Next() {
			var rel, size string
			require.NoError(t, rows.Scan(&rel, &size))
			fmt.Printf("SIZE relation=%s total=%s\n", rel, size)
		}
		require.NoError(t, rows.Err())
		rows.Close()
		rows, err = st.db.QueryxContext(ctx, `SELECT indexname, pg_size_pretty(pg_relation_size(indexname::regclass))
FROM pg_indexes WHERE schemaname='public'
  AND indexname IN ('idx_sched_task_search_bm25','idx_sched_title_search_bm25','idx_sched_message_search_bm25')
ORDER BY indexname`)
		require.NoError(t, err)
		defer rows.Close()
		for rows.Next() {
			var idx, size string
			require.NoError(t, rows.Scan(&idx, &size))
			fmt.Printf("SIZE_INDEX index=%s size=%s\n", idx, size)
		}
		require.NoError(t, rows.Err())
		return
	}

	rows, err := st.db.QueryxContext(ctx, `SELECT table_name,
		ROUND(data_length / 1024 / 1024, 2),
		ROUND(index_length / 1024 / 1024, 2),
		ROUND((data_length + index_length) / 1024 / 1024, 2)
FROM information_schema.tables
WHERE table_schema = DATABASE()
  AND table_name IN ('scheduled_tasks','scheduled_sessions','scheduled_titles','scheduled_messages')
ORDER BY table_name`)
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var rel string
		var dataMB, indexMB, totalMB float64
		require.NoError(t, rows.Scan(&rel, &dataMB, &indexMB, &totalMB))
		fmt.Printf("SIZE relation=%s data_mb=%.2f index_mb=%.2f total_mb=%.2f\n", rel, dataMB, indexMB, totalMB)
	}
	require.NoError(t, rows.Err())
}

func TestScheduledSearchPerformance(t *testing.T) {
	if os.Getenv("SCHEDULED_SEARCH_PERF") != "1" {
		t.Skip("SCHEDULED_SEARCH_PERF=1 required; skipping scheduled search performance test")
	}
	dsn := os.Getenv("SCHEDULED_SEARCH_PERF_DSN")
	if dsn == "" {
		t.Skip("SCHEDULED_SEARCH_PERF_DSN not set; skipping scheduled search performance test")
	}
	backend := dialect.MySQLBackend
	if strings.EqualFold(os.Getenv("SCHEDULED_SEARCH_PERF_BACKEND"), "postgres") {
		backend = dialect.PostgresBackend
	}
	mode := strings.ToLower(os.Getenv("SCHEDULED_SEARCH_PERF_MODE"))
	if mode == "" {
		mode = "warm"
	}

	st, err := NewForBackend(backend, dsn)
	require.NoError(t, err)
	defer func() { _ = st.Close() }()
	myStore, err := mysqlstore.NewForBackend(backend, dsn)
	require.NoError(t, err)
	defer func() { _ = myStore.Close() }()
	scheduled := myStore.ForSource(model.SessionSourceScheduled)
	ctx := context.Background()
	meta := generatePerfDataset()

	switch mode {
	case "prepare":
		start := time.Now()
		seedPerfDataset(t, st)
		fmt.Printf("METRIC seed_duration_ms=%.1f\n", float64(time.Since(start).Microseconds())/1000)
		fmt.Printf("METRIC dataset_tasks=%d\n", len(meta.tasks))
		fmt.Printf("METRIC dataset_sessions=%d\n", len(meta.sessions))
		fmt.Printf("METRIC dataset_messages=%d\n", len(meta.sessions)*20)

		benchRows := 1000 + 1000 + 1000 + 1000*5
		before := runPerfWriteBenchmark(t, st, "perf-bench-before", "perf-bench-before")
		fmt.Printf("METRIC write_before_rows=%d\n", benchRows)
		fmt.Printf("METRIC write_before_ms=%.1f\n", float64(before.Microseconds())/1000)
		fmt.Printf("METRIC write_before_rows_per_s=%.1f\n", float64(benchRows)/before.Seconds())

		migration := applyPerfMigration(t, st, backend, dsn)
		fmt.Printf("METRIC migration_042_ms=%.1f\n", float64(migration.Microseconds())/1000)

		if backend == dialect.MySQLBackend {
			_, err = st.db.ExecContext(ctx, "ANALYZE TABLE scheduled_tasks, scheduled_sessions, scheduled_titles, scheduled_messages")
			require.NoError(t, err)
		} else {
			for _, tbl := range []string{
				"scheduled_tasks", "scheduled_sessions", "scheduled_titles", "scheduled_messages",
				"scheduled_task_search_projection", "scheduled_title_search_projection", "scheduled_message_search_projection",
			} {
				_, err = st.db.ExecContext(ctx, "ANALYZE "+tbl)
				require.NoError(t, err)
			}
		}
		logPerfSizes(t, st, backend)

		after := runPerfWriteBenchmark(t, st, "perf-bench-after", "perf-bench-after")
		fmt.Printf("METRIC write_after_rows=%d\n", benchRows)
		fmt.Printf("METRIC write_after_ms=%.1f\n", float64(after.Microseconds())/1000)
		fmt.Printf("METRIC write_after_rows_per_s=%.1f\n", float64(benchRows)/after.Seconds())
		fmt.Printf("METRIC write_amplification=%.2f\n", float64(after.Microseconds())/float64(before.Microseconds()))
	case "warm":
		runPerfWarmMatrix(t, st, scheduled, backend, ctx, meta)
	case "cold":
		key := os.Getenv("SCHEDULED_SEARCH_PERF_QUERY")
		require.NotEmpty(t, key, "SCHEDULED_SEARCH_PERF_QUERY is required for cold mode")
		require.NoError(t, st.db.PingContext(ctx))
		cases := buildPerfQueries(t, st, scheduled, backend, meta)
		var selected *perfQueryCase
		for i := range cases {
			if cases[i].Name == key {
				selected = &cases[i]
				break
			}
		}
		require.NotNil(t, selected, "unknown cold query %q", key)
		start := time.Now()
		rows, err := selected.Run()
		elapsed := time.Since(start)
		require.NoError(t, err)
		fmt.Printf("COLD query=%s elapsed_ms=%.3f rows=%d\n", key, float64(elapsed.Microseconds())/1000, rows)
		if elapsed > time.Second {
			t.Errorf("cold first search %s took %s, exceeds 1s gate", key, elapsed)
		}
	default:
		t.Fatalf("unknown SCHEDULED_SEARCH_PERF_MODE %q", mode)
	}
}

type perfQueryCase struct {
	Name    string
	Run     func() (int, error)
	Explain func() ([]string, error)
}

func sortSessionsForCursor(sessions []perfSessionMeta) []perfSessionMeta {
	out := append([]perfSessionMeta(nil), sessions...)
	sort.Slice(out, func(i, j int) bool {
		if !out[i].UpdateTime.Equal(out[j].UpdateTime) {
			return out[i].UpdateTime.After(out[j].UpdateTime)
		}
		return out[i].ID > out[j].ID
	})
	return out
}

func sortTasksForCursor(tasks []perfTaskMeta) []perfTaskMeta {
	out := append([]perfTaskMeta(nil), tasks...)
	sort.Slice(out, func(i, j int) bool {
		if !out[i].UpdateTime.Equal(out[j].UpdateTime) {
			return out[i].UpdateTime.After(out[j].UpdateTime)
		}
		return out[i].ID > out[j].ID
	})
	return out
}

func deepSessionCursor(t *testing.T, meta perfDataset, query, scope string, match func(perfSessionMeta) bool) (time.Time, string) {
	t.Helper()
	var matched []perfSessionMeta
	for _, sess := range meta.sessions {
		if sess.UserID == perfBigUser && match(sess) {
			matched = append(matched, sess)
		}
	}
	require.NotEmpty(t, matched)
	ordered := sortSessionsForCursor(matched)
	pick := ordered[len(ordered)/2]
	filter := cursor.ScheduledSessionSearchFilter{}
	_, err := cursor.EncodeScheduledSessionSearch(cursor.ScheduledSessionSearchCursor{
		Version: cursor.ScheduledSessionSearchCursorVersion, QueryHash: cursor.ScheduledSessionSearchQueryHash(query, scope, "", filter),
		Scope: scope, TaskID: "", TimeField: "update_time", UpdateTime: pick.UpdateTime, SessionID: pick.ID,
	})
	require.NoError(t, err)
	return pick.UpdateTime, pick.ID
}

func deepTaskCursor(t *testing.T, meta perfDataset, query string) (time.Time, string) {
	t.Helper()
	var matched []perfTaskMeta
	for _, task := range meta.tasks {
		if task.UserID == perfBigUser && !task.Deleted &&
			(strings.Contains(strings.ToLower(task.Name), strings.ToLower(query)) ||
				strings.Contains(strings.ToLower(task.Prompt), strings.ToLower(query))) {
			matched = append(matched, task)
		}
	}
	require.NotEmpty(t, matched)
	ordered := sortTasksForCursor(matched)
	pick := ordered[len(ordered)/2]
	return pick.UpdateTime, pick.ID
}

func buildPerfQueries(t *testing.T, st *Store, scheduled *mysqlstore.SessionStore, backend dialect.Backend, meta perfDataset) []perfQueryCase {
	t.Helper()
	ctx := context.Background()
	tables := dialect.ScheduledSessionSearchTables{
		Sessions: "scheduled_sessions", Messages: "scheduled_messages", Titles: "scheduled_titles",
		TitleProjection: "scheduled_title_search_projection", MessageProjection: "scheduled_message_search_projection",
	}
	taskTables := dialect.ScheduledTaskSearchTables{Tasks: scheduledTasksTable, Projection: scheduledTaskSearchProjection}

	// Cursor positions for deep-page measurements.
	titleDeepTime, titleDeepID := deepSessionCursor(t, meta, "common", "title", func(s perfSessionMeta) bool {
		return strings.Contains(strings.ToLower(s.Title), "common")
	})
	contentDeepTime, contentDeepID := deepSessionCursor(t, meta, "common", "content", func(s perfSessionMeta) bool {
		return s.Seq%5 == 0
	})
	taskDeepTime, taskDeepID := deepTaskCursor(t, meta, "common")

	var cases []perfQueryCase

	addTask := func(name, q string, afterTime time.Time, afterID string) {
		params := model.ScheduledTaskSearchParams{Query: q, Limit: 20}
		if afterID != "" {
			params.AfterUpdateTime = afterTime
			params.AfterTaskID = afterID
		}
		cases = append(cases, perfQueryCase{
			Name: name,
			Run: func() (int, error) {
				rows, _, err := st.SearchTasks(ctx, perfBigUser, params)
				return len(rows), err
			},
			Explain: func() ([]string, error) {
				sql := st.d.ScheduledTaskSearch(taskSearchColumns("t"), taskTables)
				var lines []string
				if backend == dialect.PostgresBackend {
					after := ""
					if afterID != "" {
						after = afterTime.UTC().Format(time.RFC3339Nano)
					}
					args := []any{perfBigUser, q, q, afterID, after, after, afterID, 21}
					err := st.db.SelectContext(ctx, &lines, "EXPLAIN (ANALYZE, BUFFERS, FORMAT TEXT) "+sql, args...)
					return lines, err
				}
				var plan string
				err := st.db.GetContext(ctx, &plan, "EXPLAIN ANALYZE "+sql,
					perfBigUser, q, afterID, afterTime, afterTime, afterID, 21)
				return []string{plan}, err
			},
		})
	}
	addSession := func(name, scope, q, taskID string, afterTime time.Time, afterID string) {
		params := model.ScheduledSessionSearchParams{
			Query: q, Scope: model.ScheduledSessionSearchScope(scope), TaskID: taskID, Limit: 20,
		}
		if afterID != "" {
			params.AfterUpdateTime = afterTime
			params.AfterSessionID = afterID
		}
		taskScoped := taskID != ""
		cases = append(cases, perfQueryCase{
			Name: name,
			Run: func() (int, error) {
				rows, _, _, err := scheduled.SearchScheduledSessions(ctx, perfBigUser, params)
				return len(rows), err
			},
			Explain: func() ([]string, error) {
				queries := st.d.ScheduledSessionSearch(tables, dialect.ScheduledSessionSearchFilter{TaskScoped: taskScoped})
				afterTimeStr := ""
				if afterID != "" {
					afterTimeStr = afterTime.UTC().Format(time.RFC3339Nano)
				}
				var lines []string
				if backend == dialect.PostgresBackend {
					var pageSQL string
					if scope == "title" {
						pageSQL = queries.TitlePage
					} else {
						pageSQL = queries.ContentPage
					}
					args := []any{perfBigUser}
					if taskScoped {
						args = append(args, taskID)
					}
					args = append(args, q, perfBigUser)
					if taskScoped {
						args = append(args, taskID)
					}
					args = append(args, afterID, afterTimeStr, afterTimeStr, afterID, 21)
					var pagePlan []string
					if err := st.db.SelectContext(ctx, &pagePlan, "EXPLAIN (ANALYZE, BUFFERS, FORMAT TEXT) "+pageSQL, args...); err != nil {
						return nil, err
					}
					lines = append(lines, "--- page ---")
					lines = append(lines, pagePlan...)
					if scope == "content" {
						rows, _, _, err := scheduled.SearchScheduledSessions(ctx, perfBigUser, model.ScheduledSessionSearchParams{
							Query: q, Scope: model.ScheduledSessionSearchScopeContent, TaskID: taskID, Limit: 20,
							AfterUpdateTime: afterTime, AfterSessionID: afterID,
						})
						if err != nil {
							return nil, err
						}
						ids := make([]string, 0, len(rows))
						for _, row := range rows {
							ids = append(ids, row.SessionID)
						}
						repArgs := []any{perfBigUser}
						if taskScoped {
							repArgs = append(repArgs, taskID)
						}
						repArgs = append(repArgs, q, dialect.TextArrayLiteral(ids))
						var repPlan []string
						if err := st.db.SelectContext(ctx, &repPlan, "EXPLAIN (ANALYZE, BUFFERS, FORMAT TEXT) "+queries.ContentRepresentative, repArgs...); err != nil {
							return nil, err
						}
						lines = append(lines, "--- representative ---")
						lines = append(lines, repPlan...)
					}
					return lines, nil
				}
				sql := queries.TitleSingle
				args := []any{perfBigUser}
				if scope == "title" {
					if taskScoped {
						args = append(args, taskID)
					}
					args = append(args, q, afterID, afterTime, afterTime, afterID, 21)
				} else {
					sql = queries.ContentSingle
					args = append(args, q)
					if taskScoped {
						args = append(args, taskID)
					}
					args = append(args, afterID, afterTime, afterTime, afterID, 21)
				}
				var plan string
				err := st.db.GetContext(ctx, &plan, "EXPLAIN ANALYZE "+sql, args...)
				return []string{plan}, err
			},
		})
	}

	addTask("task_chinese", "季度报告", time.Time{}, "")
	addTask("task_english", "quarterly report", time.Time{}, "")
	addTask("task_code", "ReportPayload_v2", time.Time{}, "")
	addTask("task_common", "common", time.Time{}, "")
	addTask("task_deep_common", "common", taskDeepTime, taskDeepID)
	addTask("task_operators", `季度报告 +* -"(test)" '; DROP TABLE scheduled_tasks; --`, time.Time{}, "")

	addSession("title_chinese", "title", "季度报告", "", time.Time{}, "")
	addSession("title_english", "title", "Quarterly Report", "", time.Time{}, "")
	addSession("title_code", "title", "ReportPayload_v2", "", time.Time{}, "")
	addSession("title_common", "title", "common", "", time.Time{}, "")
	addSession("title_task_scoped", "title", "季度报告", perfTaskScope, time.Time{}, "")
	addSession("title_deep_common", "title", "common", "", titleDeepTime, titleDeepID)
	addSession("title_operators", "title", `季度报告 +* -"(test)" '; DROP TABLE scheduled_tasks; --`, "", time.Time{}, "")

	addSession("content_chinese", "content", "季度报告", "", time.Time{}, "")
	addSession("content_english", "content", "quarterly report", "", time.Time{}, "")
	addSession("content_code", "content", "ReportPayload_v2", "", time.Time{}, "")
	addSession("content_common", "content", "common", "", time.Time{}, "")
	addSession("content_task_chinese", "content", "季度报告", perfTaskScope, time.Time{}, "")
	addSession("content_task_common", "content", "common", perfTaskScope, time.Time{}, "")
	addSession("content_deep_common", "content", "common", "", contentDeepTime, contentDeepID)
	addSession("content_operators", "content", `季度报告 +* -"(test)" '; DROP TABLE scheduled_tasks; --`, "", time.Time{}, "")
	return cases
}

func percentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	i := int(p*float64(len(sorted))+0.999999) - 1
	if i < 0 {
		i = 0
	}
	if i >= len(sorted) {
		i = len(sorted) - 1
	}
	return sorted[i]
}

func runPerfWarmMatrix(t *testing.T, st *Store, scheduled *mysqlstore.SessionStore, backend dialect.Backend, ctx context.Context, meta perfDataset) {
	t.Helper()
	cases := buildPerfQueries(t, st, scheduled, backend, meta)
	gateFailed := false
	for _, c := range cases {
		for i := 0; i < perfWarmupRuns; i++ {
			_, err := c.Run()
			require.NoError(t, err, "warmup %s", c.Name)
		}
		latencies := make([]float64, 0, perfWarmRuns)
		rowsLast := 0
		for i := 0; i < perfWarmRuns; i++ {
			start := time.Now()
			rows, err := c.Run()
			elapsed := float64(time.Since(start).Microseconds()) / 1000
			require.NoError(t, err, "warm %s", c.Name)
			latencies = append(latencies, elapsed)
			rowsLast = rows
		}
		sort.Float64s(latencies)
		p50 := percentile(latencies, 0.50)
		p95 := percentile(latencies, 0.95)
		p99 := percentile(latencies, 0.99)
		maxMs := latencies[len(latencies)-1]
		fmt.Printf("WARM query=%s samples=%d rows=%d p50_ms=%.3f p95_ms=%.3f p99_ms=%.3f max_ms=%.3f\n",
			c.Name, perfWarmRuns, rowsLast, p50, p95, p99, maxMs)
		if p95 > 50 || p99 > 200 {
			gateFailed = true
		}
	}
	for _, c := range cases {
		if c.Explain == nil {
			continue
		}
		lines, err := c.Explain()
		require.NoError(t, err, "explain %s", c.Name)
		fmt.Printf("=== EXPLAIN %s ===\n%s\n", c.Name, strings.Join(lines, "\n"))
	}
	if gateFailed {
		t.Errorf("warm latency gate failed: every query must have p95 <= 50ms and p99 <= 200ms")
	}
}
