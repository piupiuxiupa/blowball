-- Candidate A: trigger-maintained search projection table.
--
-- Only searchable rows are stored in the projection; the BM25 index is built on
-- this table and therefore never covers tool payloads, reasoning, lifecycle
-- events, sub-agent output or scheduled/archive rows. user_id is part of the
-- projection so the owner predicate can participate in index access.

CREATE TABLE message_search_projection (
    message_id BIGINT       NOT NULL,
    session_id VARCHAR(36)  NOT NULL,
    user_id    VARCHAR(36)  NOT NULL,
    msg_time   TIMESTAMPTZ(3) NOT NULL,
    content    TEXT         NOT NULL,
    PRIMARY KEY (message_id)
);

CREATE INDEX idx_projection_user ON message_search_projection (user_id);
CREATE INDEX idx_projection_session_time
    ON message_search_projection (session_id, msg_time DESC, message_id DESC);

CREATE OR REPLACE FUNCTION sync_message_search_projection()
RETURNS trigger
LANGUAGE plpgsql
AS $$
DECLARE
    searchable boolean;
    owner_id VARCHAR(36);
BEGIN
    IF TG_OP = 'DELETE' THEN
        DELETE FROM message_search_projection WHERE message_id = OLD.id;
        RETURN OLD;
    END IF;

    searchable := (
        ((NEW.role = 'user' AND NEW.agent = 'user' AND NEW.event_type = 'message')
         OR (NEW.role = 'assistant' AND NEW.agent = 'Confucius'
             AND NEW.event_type IN ('message', 'token')))
        AND COALESCE(NEW.run_id, '') = ''
        AND COALESCE(NEW.agent_instance_id, '') = ''
    );

    IF searchable THEN
        SELECT s.user_id INTO owner_id FROM sessions s WHERE s.session_id = NEW.session_id;
        IF owner_id IS NOT NULL THEN
            INSERT INTO message_search_projection
                (message_id, session_id, user_id, msg_time, content)
            VALUES (NEW.id, NEW.session_id, owner_id, NEW.msg_time, NEW.content)
            ON CONFLICT (message_id) DO UPDATE
            SET session_id = EXCLUDED.session_id,
                user_id = EXCLUDED.user_id,
                msg_time = EXCLUDED.msg_time,
                content = EXCLUDED.content;
        END IF;
    ELSE
        DELETE FROM message_search_projection WHERE message_id = NEW.id;
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER trg_messages_search_projection_write
AFTER INSERT OR UPDATE OF session_id, msg_time, agent, role, event_type,
                         content, run_id, agent_instance_id
ON messages
FOR EACH ROW EXECUTE FUNCTION sync_message_search_projection();

CREATE TRIGGER trg_messages_search_projection_delete
AFTER DELETE ON messages
FOR EACH ROW EXECUTE FUNCTION sync_message_search_projection();