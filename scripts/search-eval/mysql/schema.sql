-- Phase 0 MySQL 8.0 evaluation schema.
-- Mirrors the sessions/titles/messages columns relevant to session content
-- search. FULLTEXT index is created separately (indexes.sql) after data load so
-- its build time can be recorded.

SET time_zone = '+00:00';

DROP TABLE IF EXISTS messages;
DROP TABLE IF EXISTS titles;
DROP TABLE IF EXISTS sessions;

CREATE TABLE sessions (
    session_id  CHAR(36)    NOT NULL,
    user_id     CHAR(36)    NOT NULL,
    trace_id    CHAR(36)    NOT NULL,
    update_time TIMESTAMP   NOT NULL DEFAULT CURRENT_TIMESTAMP,
    create_time TIMESTAMP   NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (session_id),
    KEY idx_sessions_user_update (user_id, update_time DESC, session_id DESC)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE titles (
    session_id  CHAR(36)     NOT NULL,
    title       VARCHAR(128) NOT NULL,
    trace_id    CHAR(36)     NOT NULL,
    update_time TIMESTAMP    NOT NULL DEFAULT CURRENT_TIMESTAMP,
    create_time TIMESTAMP    NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (session_id),
    CONSTRAINT fk_titles_session FOREIGN KEY (session_id)
        REFERENCES sessions (session_id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE messages (
    id                BIGINT       NOT NULL AUTO_INCREMENT,
    session_id        CHAR(36)     NOT NULL,
    msg_time          TIMESTAMP(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    agent             VARCHAR(32)  NOT NULL,
    msg_index         INT          NOT NULL,
    role              VARCHAR(16)  NULL,
    event_type        VARCHAR(16)  NOT NULL DEFAULT 'token',
    content           MEDIUMTEXT   NOT NULL,
    reasoning_content MEDIUMTEXT   NULL,
    trace_id          CHAR(36)     NOT NULL,
    update_time       TIMESTAMP    NOT NULL DEFAULT CURRENT_TIMESTAMP,
    client_msg_id     CHAR(64)     NULL,
    run_id            CHAR(64)     NULL,
    agent_instance_id CHAR(24)     NULL,
    status            VARCHAR(16)  NULL,
    tool_call_id      VARCHAR(64)  NULL,
    attachments_json  MEDIUMTEXT   NULL,
    PRIMARY KEY (id),
    UNIQUE KEY uk_messages_client_msg_id (client_msg_id),
    KEY idx_messages_session_index (session_id, msg_index),
    KEY idx_messages_session_time (session_id, msg_time),
    CONSTRAINT fk_messages_session FOREIGN KEY (session_id)
        REFERENCES sessions (session_id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;