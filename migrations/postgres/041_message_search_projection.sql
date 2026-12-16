-- PostgreSQL-only session-content search structure: trigger-maintained search
-- projection table + pg_search BM25 index.
--
-- Candidate chosen in phase 0 (design D6): projection table with pg_search
-- (ParadeDB) 0.26.5 + jieba tokenizer. Only searchable message rows are kept in
-- the projection; tool payloads, reasoning, lifecycle events, sub-agent output
-- and scheduled/archive tables never enter the index.
--
-- Requires deploy/postgres/Dockerfile.pg_search (pgvector + pg_search).

CREATE EXTENSION IF NOT EXISTS vector;
CREATE EXTENSION IF NOT EXISTS pg_search;

CREATE TABLE message_search_projection (
    message_id bigint       NOT NULL,
    session_id varchar(36)  NOT NULL,
    user_id    varchar(36)  NOT NULL,
    msg_time   timestamptz(3) NOT NULL,
    content    text         NOT NULL,
    PRIMARY KEY (message_id)
);

CREATE INDEX idx_projection_user
    ON message_search_projection (user_id);

CREATE INDEX idx_projection_session_time
    ON message_search_projection (session_id, msg_time DESC, message_id DESC);

CREATE OR REPLACE FUNCTION sync_message_search_projection()
RETURNS trigger
LANGUAGE plpgsql
AS $$
DECLARE
    searchable boolean;
    owner_id varchar(36);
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

-- Backfill any messages that already existed when this migration is applied.
INSERT INTO message_search_projection (message_id, session_id, user_id, msg_time, content)
SELECT m.id, m.session_id, s.user_id, m.msg_time, m.content
FROM messages m
INNER JOIN sessions s ON s.session_id = m.session_id
WHERE ((m.role = 'user' AND m.agent = 'user' AND m.event_type = 'message')
       OR (m.role = 'assistant' AND m.agent = 'Confucius'
           AND m.event_type IN ('message', 'token')))
  AND COALESCE(m.run_id, '') = ''
  AND COALESCE(m.agent_instance_id, '') = '';

-- BM25 index: owner (user_id) and session_id are indexed as exact literal
-- fields so the query can push them into the index access path; content uses
-- the jieba tokenizer for Chinese + English.
CREATE INDEX idx_projection_bm25
    ON message_search_projection
    USING paradedb (
        (user_id::pdb.literal_normalized),
        (session_id::pdb.literal_normalized),
        message_id,
        (content::pdb.jieba)
    );