-- 035_time_filtered_list_pagination.sql
-- Cover owner/task-filtered history lists, their selected time ordering and
-- deterministic ID tie-breaker. Replace shorter redundant history indexes.
-- Existing databases must apply this migration manually before enabling the
-- filtered-list traffic.

ALTER TABLE `sessions`
    DROP INDEX `idx_sessions_user_update`,
    ADD INDEX `idx_sessions_user_update` (`user_id`, `update_time` DESC, `session_id` DESC),
    ADD INDEX `idx_sessions_user_create` (`user_id`, `create_time` DESC, `session_id` DESC),
    ALGORITHM=INPLACE, LOCK=NONE;

ALTER TABLE `scheduled_tasks`
    DROP INDEX `idx_scheduled_tasks_owner_history`,
    ADD INDEX `idx_scheduled_tasks_owner_history` (`user_id`, `deleted_at`, `create_time` DESC, `task_id` DESC),
    ADD INDEX `idx_scheduled_tasks_owner_update_history` (`user_id`, `deleted_at`, `update_time` DESC, `task_id` DESC),
    ALGORITHM=INPLACE, LOCK=NONE;

ALTER TABLE `scheduled_sessions`
    DROP INDEX `idx_scheduled_sessions_user_update`,
    DROP INDEX `idx_scheduled_sessions_task_created`,
    ADD INDEX `idx_scheduled_sessions_user_update` (`user_id`, `update_time` DESC, `session_id` DESC),
    ADD INDEX `idx_scheduled_sessions_user_create` (`user_id`, `create_time` DESC, `session_id` DESC),
    ADD INDEX `idx_scheduled_sessions_task_created` (`task_id`, `user_id`, `create_time` DESC, `session_id` DESC),
    ADD INDEX `idx_scheduled_sessions_task_updated` (`task_id`, `user_id`, `update_time` DESC, `session_id` DESC),
    ALGORITHM=INPLACE, LOCK=NONE;

ALTER TABLE `scheduled_task_runs`
    DROP INDEX `idx_scheduled_task_history`,
    ADD INDEX `idx_scheduled_task_history` (`task_id`, `user_id`, `scheduled_for` DESC, `id` DESC),
    ALGORITHM=INPLACE, LOCK=NONE;
