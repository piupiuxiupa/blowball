-- Fill messages.user_id from sessions after the bulk load, then add the
-- partial owner index that supports owner-filtered index access.

\set ON_ERROR_STOP on
BEGIN;

UPDATE messages m
SET user_id = s.user_id
FROM sessions s
WHERE s.session_id = m.session_id;

ALTER TABLE messages ALTER COLUMN user_id SET NOT NULL;

CREATE INDEX idx_messages_user
    ON messages (user_id)
    WHERE (((role = 'user' AND agent = 'user' AND event_type = 'message')
            OR (role = 'assistant' AND agent = 'Confucius'
                AND event_type IN ('message', 'token')))
           AND COALESCE(run_id, '') = ''
           AND COALESCE(agent_instance_id, '') = '');

COMMIT;