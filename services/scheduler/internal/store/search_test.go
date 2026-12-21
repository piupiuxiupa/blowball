package store

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/cursor"
	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/store/dialect"
	"github.com/lush/blowball/pkg/store/testsupport"
)

func TestScheduledTaskSearchSQLShape(t *testing.T) {
	tables := dialect.ScheduledTaskSearchTables{
		Tasks: scheduledTasksTable, Projection: scheduledTaskSearchProjection,
	}
	my := strings.Join(strings.Fields(dialect.MySQL().ScheduledTaskSearch(taskSearchColumns("t"), tables)), " ")
	assert.Contains(t, my, "MATCH(t.name, t.prompt) AGAINST (? IN NATURAL LANGUAGE MODE)")
	assert.Contains(t, my, "t.user_id = ?")
	assert.Contains(t, my, "t.deleted_at IS NULL")
	assert.Contains(t, my, "t.update_time < ?")
	assert.Contains(t, my, "t.task_id < ?")
	assert.Contains(t, my, "ORDER BY t.update_time DESC, t.task_id DESC")
	assert.Contains(t, my, "LIMIT ?")
	assert.NotContains(t, strings.ToUpper(my), "LIKE")
	assert.NotContains(t, my, "scheduled_task_runs")

	pg := strings.Join(strings.Fields(dialect.Postgres().ScheduledTaskSearch(taskSearchColumns("t"), tables)), " ")
	assert.Contains(t, pg, "p.user_id === ?")
	assert.Contains(t, pg, "p.name ||| ? OR p.prompt ||| ?")
	assert.Contains(t, pg, "WITH matched_tasks AS MATERIALIZED")
	assert.Contains(t, pg, "INNER JOIN scheduled_tasks t ON t.task_id = mt.task_id")
	assert.Contains(t, pg, "t.update_time = NULLIF(?, '')::timestamptz")
	assert.Contains(t, pg, "ORDER BY t.update_time DESC, t.task_id DESC")
	assert.Contains(t, pg, "LIMIT ?")
	assert.NotContains(t, strings.ToUpper(pg), "LIKE")
}

func TestSearchTasks_RealBackendScopePaginationAndTies(t *testing.T) {
	st, cleanup := setupStore(t)
	defer cleanup()
	ctx := context.Background()
	if !testsupport.IsPostgres() {
		// The scheduler store fixture owns only task tables; apply the task
		// FULLTEXT index from migration 042 without requiring session tables.
		_, err := st.db.ExecContext(ctx, `ALTER TABLE scheduled_tasks
			ADD FULLTEXT INDEX idx_scheduled_tasks_name_prompt_ngram (name, prompt) WITH PARSER ngram`)
		require.NoError(t, err)
	}
	base := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)

	mkTask := func(taskID, userID, name, prompt string, updateTime time.Time, mutate func(*model.ScheduledTask)) {
		task := &model.ScheduledTask{
			TaskID: taskID, UserID: userID, Name: name, Prompt: prompt,
			Enabled: true, Revision: 1, SessionMode: model.ScheduledSessionNew,
		}
		task.SetSchedule(cronRule())
		require.NoError(t, st.CreateTask(ctx, task))
		if mutate != nil {
			mutate(task)
			_, err := st.db.ExecContext(ctx, `UPDATE scheduled_tasks SET update_time = ? WHERE task_id = ?`, updateTime, taskID)
			require.NoError(t, err)
		} else {
			_, err := st.db.ExecContext(ctx, `UPDATE scheduled_tasks SET update_time = ? WHERE task_id = ?`, updateTime, taskID)
			require.NoError(t, err)
		}
	}

	// Ensure the task update_time is not bumped by the test's UPDATE when the
	// underlying dialect has an ON UPDATE / BEFORE UPDATE touch trigger: the
	// explicit assignment above wins on both backends.
	mkTask("task-name", "user-a", "季度报告 任务名", "普通指令", base.Add(100*time.Second), nil)
	mkTask("task-prompt", "user-a", "普通名称", "生成季度报告", base.Add(100*time.Second), nil)
	mkTask("task-old", "user-a", "季度报告 旧任务", "旧指令", base.Add(50*time.Second), nil)
	mkTask("task-deleted", "user-a", "季度报告 已删除", "已删除", base.Add(200*time.Second), func(task *model.ScheduledTask) {
		_, err := st.db.ExecContext(ctx, `UPDATE scheduled_tasks SET deleted_at = ? WHERE task_id = ?`, base, task.TaskID)
		require.NoError(t, err)
	})
	mkTask("task-other", "user-b", "季度报告 他人", "他人", base.Add(300*time.Second), nil)

	first, next, err := st.SearchTasks(ctx, "user-a", model.ScheduledTaskSearchParams{Query: "季度报告", Limit: 2})
	require.NoError(t, err)
	require.Len(t, first, 2)
	assert.Equal(t, "task-prompt", first[0].TaskID, "same update_time breaks tie by task_id descending")
	assert.Equal(t, "task-name", first[1].TaskID)
	assert.Equal(t, "生成季度报告", first[0].Prompt)
	assert.Equal(t, "季度报告 任务名", first[1].Name)
	assert.NotEmpty(t, first[0].Schedule.Expression, "complete task rows are hydrated for editing")
	assert.NotEmpty(t, next)

	decoded, err := cursor.DecodeScheduledTaskSearch(next, "季度报告")
	require.NoError(t, err)
	second, next, err := st.SearchTasks(ctx, "user-a", model.ScheduledTaskSearchParams{
		Query: "季度报告", Limit: 2,
		AfterUpdateTime: decoded.UpdateTime, AfterTaskID: decoded.TaskID,
	})
	require.NoError(t, err)
	require.Len(t, second, 1)
	assert.Equal(t, "task-old", second[0].TaskID, "pagination continues strictly after the cursor tuple")
	assert.Empty(t, next)

	other, next, err := st.SearchTasks(ctx, "user-b", model.ScheduledTaskSearchParams{Query: "季度报告", Limit: 20})
	require.NoError(t, err)
	require.Len(t, other, 1)
	assert.Equal(t, "task-other", other[0].TaskID)
	assert.Empty(t, next)

	none, _, err := st.SearchTasks(ctx, "user-a", model.ScheduledTaskSearchParams{Query: "不存在的关键词", Limit: 20})
	require.NoError(t, err)
	assert.Empty(t, none)

	// Operators and SQL metacharacters stay bound input data.
	_, _, err = st.SearchTasks(ctx, "user-a", model.ScheduledTaskSearchParams{
		Query: `+季度* -报告 "x" (a); DROP TABLE scheduled_tasks; --`, Limit: 20,
	})
	require.NoError(t, err)

	if testsupport.IsPostgres() {
		query := st.d.ScheduledTaskSearch(taskSearchColumns("t"), dialect.ScheduledTaskSearchTables{
			Tasks: scheduledTasksTable, Projection: scheduledTaskSearchProjection,
		})
		var planRows []string
		require.NoError(t, st.db.SelectContext(ctx, &planRows, "EXPLAIN (ANALYZE, FORMAT TEXT) "+query,
			"user-a", "季度报告", "季度报告", "", "", "", "", 21))
		plan := strings.Join(planRows, "\n")
		assert.Contains(t, plan, "idx_sched_task_search_bm25")
		assert.Contains(t, plan, "user_id")
	} else {
		query := st.d.ScheduledTaskSearch(taskSearchColumns("t"), dialect.ScheduledTaskSearchTables{
			Tasks: scheduledTasksTable, Projection: scheduledTaskSearchProjection,
		})
		var plan string
		require.NoError(t, st.db.GetContext(ctx, &plan, "EXPLAIN ANALYZE "+query,
			"user-a", "季度报告", "", base, base, "", 21))
		assert.Contains(t, plan, "idx_scheduled_tasks_name_prompt_ngram")
	}
}

func TestSearchTasks_ValidationAndKeysetGuards(t *testing.T) {
	st := &Store{d: dialect.MySQL()}
	_, _, err := st.SearchTasks(context.Background(), "u", model.ScheduledTaskSearchParams{Query: "x", Limit: 20})
	assert.ErrorIs(t, err, model.ErrInvalidScheduledSearchQuery)
	_, _, err = st.SearchTasks(context.Background(), "u", model.ScheduledTaskSearchParams{Query: "report", Limit: 101})
	assert.ErrorIs(t, err, model.ErrInvalidScheduledSearchLimit)
	_, _, err = st.SearchTasks(context.Background(), "u", model.ScheduledTaskSearchParams{
		Query: "report", Limit: 20, AfterTaskID: "task-1",
	})
	assert.Error(t, err)
}
