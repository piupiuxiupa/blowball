-- 043_scheduled_session_result_viewed.sql
-- Track whether the owner has viewed a task session's durable successful
-- result. Nullable: NULL means result view tracking does not apply
-- (pre-feature history, running/failed/unknown runs), FALSE means unseen,
-- TRUE means viewed. Existing rows are deliberately left NULL; no backfill.
--
-- Existing databases must apply this migration manually; the initdb mount only
-- runs on a fresh MySQL volume.
--
-- Roll back only after client acknowledgement and the new binaries have been
-- stopped (binary rollback should keep the compatible nullable column):
--   ALTER TABLE `scheduled_sessions` DROP COLUMN `result_viewed`;
--   ALTER TABLE `scheduled_sessions_deleted` DROP COLUMN `result_viewed`;

ALTER TABLE `scheduled_sessions`
    ADD COLUMN `result_viewed` TINYINT(1) NULL DEFAULT NULL AFTER `context_compacted`;

ALTER TABLE `scheduled_sessions_deleted`
    ADD COLUMN `result_viewed` TINYINT(1) NULL DEFAULT NULL AFTER `context_compacted`;