-- 040_session_cite_sources.sql
-- Display-only mirror of the cite_sources boolean carried by a session's most
-- recently STARTED interactive turn. FALSE covers an omitted parameter, an
-- explicit false, existing rows, new sessions, and scheduled-session copies.
-- The turn pipeline never reads this column to resolve a request.
--
-- Existing databases must apply this migration manually; the initdb mount only
-- runs on a fresh MySQL volume. Apply it BEFORE deploying the api and agent
-- binaries: GetSessionByID selects this column on the message-send hot path.
--
-- Rollback only after both binaries have been reverted. The column may also be
-- left in place: old binaries do not read it.
-- ALTER TABLE `sessions` DROP COLUMN `last_cite_sources`;
-- ALTER TABLE `sessions_deleted` DROP COLUMN `last_cite_sources`;

ALTER TABLE `sessions`
    ADD COLUMN `last_cite_sources` TINYINT(1) NOT NULL DEFAULT 0
        COMMENT 'Whether the most recently started interactive turn enabled cite_sources';

ALTER TABLE `sessions_deleted`
    ADD COLUMN `last_cite_sources` TINYINT(1) NOT NULL DEFAULT 0
        COMMENT 'Last started turn cite_sources selection retained for deletion audit';
