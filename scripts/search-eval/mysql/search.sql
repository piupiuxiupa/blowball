-- Existing MySQL ngram search query (same SQL shape as pkg/store/mysql/session_search.go).
-- Placeholders substituted by run.sh; __EXPLAIN__ is either empty or "EXPLAIN ANALYZE ".
-- Parameters are user variables set before the statement.

SET @q = CONVERT(UNHEX('__Q_HEX__') USING utf8mb4);
SET @user_id = '__USER_ID__';
SET @after_id = '__AFTER_ID__';
SET @after_time = '__AFTER_TIME__';
SET time_zone = '+00:00';

__EXPLAIN__SELECT page.session_id AS session_id, page.update_time AS update_time,
       COALESCE(t.title, '') AS title,
       representative.id AS message_id, representative.trace_id AS trace_id,
       representative.msg_index AS msg_index, representative.msg_time AS msg_time,
       representative.role AS role, representative.content AS content
FROM (
    SELECT matched.session_id AS session_id, matched.update_time AS update_time,
           matched.message_id AS message_id
    FROM (
        SELECT m.session_id AS session_id, s.update_time AS update_time,
               m.id AS message_id,
               ROW_NUMBER() OVER (PARTITION BY m.session_id ORDER BY m.msg_time DESC, m.id DESC) AS match_rank
        FROM messages m
        INNER JOIN sessions s
            ON s.session_id = m.session_id AND s.user_id = @user_id
        WHERE MATCH(m.content) AGAINST (@q IN NATURAL LANGUAGE MODE)
          AND (
              (m.role = 'user' AND m.agent = 'user' AND m.event_type = 'message')
              OR
              (m.role = 'assistant' AND m.agent = 'Confucius' AND m.event_type IN ('message', 'token'))
          )
          AND COALESCE(m.run_id, '') = ''
          AND COALESCE(m.agent_instance_id, '') = ''
    ) matched
    WHERE matched.match_rank = 1
      AND (@after_id = ''
           OR matched.update_time < @after_time
           OR (matched.update_time = @after_time AND matched.session_id < @after_id))
    ORDER BY matched.update_time DESC, matched.session_id DESC
    LIMIT __LIMIT__
) page
INNER JOIN messages representative ON representative.id = page.message_id
LEFT JOIN titles t ON t.session_id = page.session_id
ORDER BY page.update_time DESC, page.session_id DESC;