-- 036_session_content_search.sql
-- Full-text session content search over ordinary message bodies.
-- Existing databases must apply this migration manually; the initdb mount only
-- runs on a fresh MySQL volume. Existing rows are indexed by MySQL directly and
-- require no backfill.
--
-- Before applying to a large table, evaluate disk usage, duration, locking and
-- replication lag on a representative backup/replica. Do not add LOCK=NONE
-- without verifying it on the target MySQL version and workload.
--
-- Rollback only after search traffic and the new API code have been stopped:
-- ALTER TABLE `messages` DROP INDEX `idx_messages_content_ngram`;

ALTER TABLE `messages`
    ADD FULLTEXT INDEX `idx_messages_content_ngram` (`content`) WITH PARSER ngram;
