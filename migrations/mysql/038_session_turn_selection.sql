-- 038_session_turn_selection.sql
-- Read-only mirror of the raw request selection (model / reasoning_effort /
-- output_format) carried by a session's most recently STARTED interactive
-- turn. NULL means that parameter was not specified. The mirror is display
-- state for GET /api/v1/sessions/:session_id only: the turn pipeline never
-- reads it to resolve a request.
--
-- Existing databases must apply this migration manually; the initdb mount only
-- runs on a fresh MySQL volume. Apply it BEFORE deploying the api and agent
-- binaries: GetSessionByID selects these columns on the message-send hot path.
-- Existing rows stay NULL and are filled by each session's next turn.
--
-- Rollback only after both binaries have been reverted:
-- ALTER TABLE `sessions`
--     DROP COLUMN `last_model`,
--     DROP COLUMN `last_reasoning_effort`,
--     DROP COLUMN `last_output_format`;
-- ALTER TABLE `sessions_deleted`
--     DROP COLUMN `last_model`,
--     DROP COLUMN `last_reasoning_effort`,
--     DROP COLUMN `last_output_format`;

ALTER TABLE `sessions`
    ADD COLUMN `last_model` VARCHAR(128) NULL DEFAULT NULL
        COMMENT 'Raw model request parameter of the most recently started turn; NULL when unspecified',
    ADD COLUMN `last_reasoning_effort` VARCHAR(16) NULL DEFAULT NULL
        COMMENT 'Raw reasoning_effort request parameter of the most recently started turn; NULL when unspecified',
    ADD COLUMN `last_output_format` VARCHAR(8) NULL DEFAULT NULL
        COMMENT 'Canonical output_format of the most recently started turn; NULL for auto';

ALTER TABLE `sessions_deleted`
    ADD COLUMN `last_model` VARCHAR(128) NULL DEFAULT NULL
        COMMENT 'Last started turn raw model selection retained for deletion audit',
    ADD COLUMN `last_reasoning_effort` VARCHAR(16) NULL DEFAULT NULL
        COMMENT 'Last started turn raw reasoning_effort selection retained for deletion audit',
    ADD COLUMN `last_output_format` VARCHAR(8) NULL DEFAULT NULL
        COMMENT 'Last started turn output_format selection retained for deletion audit';
