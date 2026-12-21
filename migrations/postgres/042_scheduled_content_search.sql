-- 042_scheduled_content_search.sql
-- PostgreSQL-only scheduled content search structure: three trigger-maintained
-- search projection tables + pg_search (ParadeDB) BM25 indexes with jieba
-- tokenization.
--
-- Requires migrations/postgres/041_message_search_projection.sql (pg_search
-- extension) and deploy/postgres/Dockerfile.pg_search.
--
-- Projection scope:
--   * scheduled_task_search_projection keeps only live (not soft-deleted)
--     task definitions with owner and update_time.
--   * scheduled_title_search_projection keeps each live session's current
--     title with owner/task ownership columns.
--   * scheduled_message_search_projection keeps only searchable scheduled
--     messages (user message bodies and root Confucius final/legacy body rows);
--     tool payloads, sub-agent output, reasoning and lifecycle rows never enter
--     the index.
--
-- The BM25 indexes index user_id and task_id as exact literal fields so owner
-- and optional task predicates are pushed into index access. Apply the
-- migration in the same deploy window as the application rollout; the triggers
-- and backfill keep existing rows searchable without rewriting content.

CREATE TABLE scheduled_task_search_projection (
    task_id     varchar(36)  NOT NULL,
    user_id     varchar(36)  NOT NULL,
    update_time timestamptz  NOT NULL,
    name        varchar(255) NOT NULL,
    prompt      text         NOT NULL,
    PRIMARY KEY (task_id)
);

CREATE TABLE scheduled_title_search_projection (
    session_id varchar(36)  NOT NULL,
    user_id    varchar(36)  NOT NULL,
    task_id    varchar(36)  NOT NULL,
    title      varchar(128) NOT NULL,
    PRIMARY KEY (session_id)
);

CREATE TABLE scheduled_message_search_projection (
    message_id bigint        NOT NULL,
    session_id varchar(36)   NOT NULL,
    user_id    varchar(36)   NOT NULL,
    task_id    varchar(36)   NOT NULL,
    msg_time   timestamptz(3) NOT NULL,
    content    text          NOT NULL,
    PRIMARY KEY (message_id)
);

CREATE OR REPLACE FUNCTION sync_scheduled_task_search_projection()
RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        DELETE FROM scheduled_task_search_projection WHERE task_id = OLD.task_id;
        RETURN OLD;
    END IF;
    IF NEW.deleted_at IS NOT NULL THEN
        DELETE FROM scheduled_task_search_projection WHERE task_id = NEW.task_id;
        RETURN NEW;
    END IF;
    INSERT INTO scheduled_task_search_projection
        (task_id, user_id, update_time, name, prompt)
    VALUES (NEW.task_id, NEW.user_id, NEW.update_time, NEW.name, NEW.prompt)
    ON CONFLICT (task_id) DO UPDATE
    SET user_id = EXCLUDED.user_id,
        update_time = EXCLUDED.update_time,
        name = EXCLUDED.name,
        prompt = EXCLUDED.prompt;
    RETURN NEW;
END;
$$;

CREATE OR REPLACE FUNCTION sync_scheduled_title_search_projection()
RETURNS trigger
LANGUAGE plpgsql
AS $$
DECLARE
    owner_id varchar(36);
    owner_task_id varchar(36);
BEGIN
    IF TG_OP = 'DELETE' THEN
        DELETE FROM scheduled_title_search_projection WHERE session_id = OLD.session_id;
        RETURN OLD;
    END IF;
    SELECT s.user_id, s.task_id INTO owner_id, owner_task_id
    FROM scheduled_sessions s WHERE s.session_id = NEW.session_id;
    IF owner_id IS NOT NULL THEN
        INSERT INTO scheduled_title_search_projection
            (session_id, user_id, task_id, title)
        VALUES (NEW.session_id, owner_id, owner_task_id, NEW.title)
        ON CONFLICT (session_id) DO UPDATE
        SET user_id = EXCLUDED.user_id,
            task_id = EXCLUDED.task_id,
            title = EXCLUDED.title;
    ELSE
        DELETE FROM scheduled_title_search_projection WHERE session_id = NEW.session_id;
    END IF;
    RETURN NEW;
END;
$$;

CREATE OR REPLACE FUNCTION sync_scheduled_message_search_projection()
RETURNS trigger
LANGUAGE plpgsql
AS $$
DECLARE
    searchable boolean;
    owner_id varchar(36);
    owner_task_id varchar(36);
BEGIN
    IF TG_OP = 'DELETE' THEN
        DELETE FROM scheduled_message_search_projection WHERE message_id = OLD.id;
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
        SELECT s.user_id, s.task_id INTO owner_id, owner_task_id
        FROM scheduled_sessions s WHERE s.session_id = NEW.session_id;
        IF owner_id IS NOT NULL THEN
            INSERT INTO scheduled_message_search_projection
                (message_id, session_id, user_id, task_id, msg_time, content)
            VALUES (NEW.id, NEW.session_id, owner_id, owner_task_id, NEW.msg_time, NEW.content)
            ON CONFLICT (message_id) DO UPDATE
            SET session_id = EXCLUDED.session_id,
                user_id = EXCLUDED.user_id,
                task_id = EXCLUDED.task_id,
                msg_time = EXCLUDED.msg_time,
                content = EXCLUDED.content;
        ELSE
            DELETE FROM scheduled_message_search_projection WHERE message_id = NEW.id;
        END IF;
    ELSE
        DELETE FROM scheduled_message_search_projection WHERE message_id = NEW.id;
    END IF;
    RETURN NEW;
END;
$$;

CREATE OR REPLACE FUNCTION sync_scheduled_session_search_projection()
RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    DELETE FROM scheduled_title_search_projection WHERE session_id = OLD.session_id;
    DELETE FROM scheduled_message_search_projection WHERE session_id = OLD.session_id;
    RETURN OLD;
END;
$$;

CREATE TRIGGER trg_scheduled_tasks_search_projection_write
AFTER INSERT OR UPDATE OF user_id, name, prompt, deleted_at, update_time
ON scheduled_tasks
FOR EACH ROW EXECUTE FUNCTION sync_scheduled_task_search_projection();

CREATE TRIGGER trg_scheduled_tasks_search_projection_delete
AFTER DELETE ON scheduled_tasks
FOR EACH ROW EXECUTE FUNCTION sync_scheduled_task_search_projection();

CREATE TRIGGER trg_scheduled_titles_search_projection_write
AFTER INSERT OR UPDATE OF session_id, title
ON scheduled_titles
FOR EACH ROW EXECUTE FUNCTION sync_scheduled_title_search_projection();

CREATE TRIGGER trg_scheduled_titles_search_projection_delete
AFTER DELETE ON scheduled_titles
FOR EACH ROW EXECUTE FUNCTION sync_scheduled_title_search_projection();

CREATE TRIGGER trg_scheduled_messages_search_projection_write
AFTER INSERT OR UPDATE OF session_id, msg_time, agent, role, event_type,
                             content, run_id, agent_instance_id
ON scheduled_messages
FOR EACH ROW EXECUTE FUNCTION sync_scheduled_message_search_projection();

CREATE TRIGGER trg_scheduled_messages_search_projection_delete
AFTER DELETE ON scheduled_messages
FOR EACH ROW EXECUTE FUNCTION sync_scheduled_message_search_projection();

CREATE TRIGGER trg_scheduled_sessions_search_projection_delete
AFTER DELETE ON scheduled_sessions
FOR EACH ROW EXECUTE FUNCTION sync_scheduled_session_search_projection();

-- Backfill rows that already existed when this migration is applied. FOR SHARE
-- locks each selected row until the backfill statement commits so a concurrent
-- update/soft-delete/session delete cannot run its sync trigger first and then
-- leave this stale snapshot reinserted into a projection.
INSERT INTO scheduled_task_search_projection (task_id, user_id, update_time, name, prompt)
SELECT task_id, user_id, update_time, name, prompt
FROM scheduled_tasks
WHERE deleted_at IS NULL
FOR SHARE
ON CONFLICT (task_id) DO NOTHING;

INSERT INTO scheduled_title_search_projection (session_id, user_id, task_id, title)
SELECT t.session_id, s.user_id, s.task_id, t.title
FROM scheduled_titles t
INNER JOIN scheduled_sessions s ON s.session_id = t.session_id
FOR SHARE OF t, s
ON CONFLICT (session_id) DO NOTHING;

INSERT INTO scheduled_message_search_projection
    (message_id, session_id, user_id, task_id, msg_time, content)
SELECT m.id, m.session_id, s.user_id, s.task_id, m.msg_time, m.content
FROM scheduled_messages m
INNER JOIN scheduled_sessions s ON s.session_id = m.session_id
WHERE ((m.role = 'user' AND m.agent = 'user' AND m.event_type = 'message')
       OR (m.role = 'assistant' AND m.agent = 'Confucius'
           AND m.event_type IN ('message', 'token')))
  AND COALESCE(m.run_id, '') = ''
  AND COALESCE(m.agent_instance_id, '') = ''
FOR SHARE OF m, s
ON CONFLICT (message_id) DO NOTHING;

-- BM25 indexes: owner and task filters are literal fields matching the
-- `===` query predicates; text fields use the jieba tokenizer.
CREATE INDEX idx_sched_task_search_bm25
    ON scheduled_task_search_projection
    USING paradedb (
        (user_id::pdb.literal_normalized),
        task_id,
        (name::pdb.jieba),
        (prompt::pdb.jieba)
    );

CREATE INDEX idx_sched_title_search_bm25
    ON scheduled_title_search_projection
    USING paradedb (
        (user_id::pdb.literal_normalized),
        (task_id::pdb.literal_normalized),
        (title::pdb.jieba)
    );

CREATE INDEX idx_sched_message_search_bm25
    ON scheduled_message_search_projection
    USING paradedb (
        (user_id::pdb.literal_normalized),
        (task_id::pdb.literal_normalized),
        (session_id::pdb.literal_normalized),
        message_id,
        (content::pdb.jieba)
    );