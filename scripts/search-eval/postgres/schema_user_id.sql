-- Candidate B: add user_id directly to messages.
--
-- The column is added before data load; populate_user_id.sql fills it from
-- sessions after the bulk load and then builds the partial owner index.

ALTER TABLE messages ADD COLUMN user_id VARCHAR(36) NULL;