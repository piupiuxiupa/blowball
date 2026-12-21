-- 042_scheduled_content_search.sql
-- Full-text search indexes for scheduled task definitions, task-session
-- titles and scheduled message bodies. Task search matches scheduled_tasks
-- (name, prompt), title search matches scheduled_titles.title and content
-- search matches searchable scheduled_messages rows.
--
-- Existing databases must apply this migration manually; the initdb mount only
-- runs on a fresh MySQL volume. MySQL indexes existing rows directly, so no
-- backfill is required.
--
-- Operational caveats:
--   * Before applying to a large database, evaluate disk usage, index build
--     duration, table locking and replication lag on a representative
--     backup/replica. Adding three FULLTEXT indexes increases disk footprint
--     and write amplification on scheduled_tasks, scheduled_titles and
--     scheduled_messages.
--   * Do not add LOCK=NONE (or ALGORITHM=INPLACE) without verifying it against
--     the target MySQL version and workload.
--   * The ngram parser indexes 2-character tokens by default, which is why
--     search queries must contain at least 2 runes. Queries use parameterized
--     natural-language MATCH ... AGAINST; never switch to boolean mode or
--     splice q into SQL text.
--   * Roll back only after search traffic and the new API/Scheduler binaries
--     have been stopped:
--       ALTER TABLE `scheduled_tasks` DROP INDEX `idx_scheduled_tasks_name_prompt_ngram`;
--       ALTER TABLE `scheduled_titles` DROP INDEX `idx_scheduled_titles_title_ngram`;
--       ALTER TABLE `scheduled_messages` DROP INDEX `idx_scheduled_messages_content_ngram`;

ALTER TABLE `scheduled_tasks`
    ADD FULLTEXT INDEX `idx_scheduled_tasks_name_prompt_ngram` (`name`, `prompt`) WITH PARSER ngram;

ALTER TABLE `scheduled_titles`
    ADD FULLTEXT INDEX `idx_scheduled_titles_title_ngram` (`title`) WITH PARSER ngram;

ALTER TABLE `scheduled_messages`
    ADD FULLTEXT INDEX `idx_scheduled_messages_content_ngram` (`content`) WITH PARSER ngram;