package store

import (
	"context"
	"fmt"
	"time"

	"github.com/lush/blowball/pkg/cursor"
	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/store/dialect"
)

const (
	scheduledTasksTable           = "scheduled_tasks"
	scheduledTaskSearchProjection = "scheduled_task_search_projection"
)

// taskSearchColumns mirrors scheduledTaskColumns with the task table alias so
// the same select works for the PostgreSQL projection join.
func taskSearchColumns(alias string) string {
	p := alias + "."
	return p + `task_id, ` + p + `user_id, ` + p + `name, ` + p + `prompt, ` + p + `schedule_type, ` + p + `run_at,
		` + p + `cron_expression, ` + p + `timezone, ` + p + `session_mode, ` + p + `session_id, ` + p + `model, ` + p + `reasoning_effort,
		` + p + `enabled, ` + p + `next_run_at, ` + p + `revision, ` + p + `paused_reason,
		` + p + `resource_revision, ` + p + `manifest_hash, COALESCE(` + p + `execution_hold_occurrence_id, '') AS execution_hold_occurrence_id,
		` + p + `blocked_reason, ` + p + `deleted_at, ` + p + `update_time, ` + p + `create_time`
}

// SearchTasks searches live task definitions owned by userID by name/prompt.
// Results are ordered by (update_time DESC, task_id DESC); the returned next
// cursor is empty on the last page.
func (s *Store) SearchTasks(ctx context.Context, userID string, params model.ScheduledTaskSearchParams) ([]model.ScheduledTask, string, error) {
	queryText, err := model.NormalizeScheduledSearchQuery(params.Query)
	if err != nil {
		return nil, "", err
	}
	limit, err := model.NormalizeScheduledSearchLimit(params.Limit)
	if err != nil {
		return nil, "", err
	}
	if params.AfterTaskID != "" && params.AfterUpdateTime.IsZero() {
		return nil, "", fmt.Errorf("scheduler store.SearchTasks: invalid keyset position")
	}

	query := s.d.ScheduledTaskSearch(taskSearchColumns("t"), dialect.ScheduledTaskSearchTables{
		Tasks: scheduledTasksTable, Projection: scheduledTaskSearchProjection,
	})

	var args []any
	if s.d.Backend() == dialect.PostgresBackend {
		afterTime := ""
		if params.AfterTaskID != "" {
			afterTime = params.AfterUpdateTime.UTC().Format(time.RFC3339Nano)
		}
		args = []any{userID, queryText, queryText, params.AfterTaskID, afterTime, afterTime, params.AfterTaskID, limit + 1}
	} else {
		args = []any{userID, queryText, params.AfterTaskID, params.AfterUpdateTime, params.AfterUpdateTime, params.AfterTaskID, limit + 1}
	}

	var tasks []model.ScheduledTask
	if err := s.db.SelectContext(ctx, &tasks, query, args...); err != nil {
		return nil, "", err
	}
	hasMore := len(tasks) > limit
	if hasMore {
		tasks = tasks[:limit]
	}
	for i := range tasks {
		hydrateTask(&tasks[i])
	}
	if !hasMore {
		return tasks, "", nil
	}

	last := tasks[len(tasks)-1]
	next, err := cursor.EncodeScheduledTaskSearch(cursor.ScheduledTaskSearchCursor{
		Version:    cursor.ScheduledTaskSearchCursorVersion,
		QueryHash:  cursor.ScheduledTaskSearchQueryHash(queryText),
		UpdateTime: last.UpdateTime,
		TaskID:     last.TaskID,
	})
	if err != nil {
		return nil, "", fmt.Errorf("scheduler store.SearchTasks: encode next cursor: %w", err)
	}
	return tasks, next, nil
}