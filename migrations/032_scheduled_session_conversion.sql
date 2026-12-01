-- 032_scheduled_session_conversion.sql
-- Persistent idempotency mapping for explicit scheduled-to-interactive copies.
-- The live unique key permits any number of ordinary NULL rows but only one
-- live converted copy per scheduled source. The archive deliberately has no
-- unique key, so deleting a copy releases the mapping for a later conversion.

ALTER TABLE `sessions`
    ADD COLUMN `converted_from_scheduled_session_id` CHAR(36) NULL DEFAULT NULL
        COMMENT 'Scheduled source session for an explicit conversion; NULL for ordinary sessions',
    ADD UNIQUE KEY `uk_sessions_converted_from_scheduled` (`converted_from_scheduled_session_id`);

ALTER TABLE `sessions_deleted`
    ADD COLUMN `converted_from_scheduled_session_id` CHAR(36) NULL DEFAULT NULL
        COMMENT 'Scheduled source session retained for deletion audit; not unique';
