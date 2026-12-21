-- 043_scheduled_session_result_viewed.sql
-- Nullable result_viewed on the scheduled-session live and archive tables.
-- NULL means result view tracking does not apply (pre-feature history,
-- running/failed/unknown runs), FALSE means unseen, TRUE means viewed.
-- Existing rows stay NULL; no backfill.
--
-- Roll back only after client acknowledgement and the new binaries have been
-- stopped (binary rollback should keep the compatible nullable column):
--   ALTER TABLE scheduled_sessions DROP COLUMN result_viewed;
--   ALTER TABLE scheduled_sessions_deleted DROP COLUMN result_viewed;

ALTER TABLE scheduled_sessions
    ADD COLUMN result_viewed boolean;

ALTER TABLE scheduled_sessions_deleted
    ADD COLUMN result_viewed boolean;