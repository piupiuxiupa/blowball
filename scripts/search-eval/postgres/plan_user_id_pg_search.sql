-- Candidate B + pg_search EXPLAIN ANALYZE plans for both statements.
-- psql variables: user_id, q, after_id, after_time, limit.

EXPLAIN (ANALYZE, BUFFERS)
WITH matched_sessions AS MATERIALIZED (
    SELECT DISTINCT m.session_id
    FROM messages m
    WHERE m.user_id === :'user_id'
      AND m.content ||| :'q'
      AND (((m.role = 'user' AND m.agent = 'user' AND m.event_type = 'message')
            OR (m.role = 'assistant' AND m.agent = 'Confucius'
                AND m.event_type IN ('message', 'token')))
           AND COALESCE(m.run_id, '') = ''
           AND COALESCE(m.agent_instance_id, '') = '')
),
page AS MATERIALIZED (
    SELECT s.session_id, s.update_time
    FROM matched_sessions ms
    INNER JOIN sessions s ON s.session_id = ms.session_id AND s.user_id = :'user_id'
    WHERE (NULLIF(:'after_id', '') IS NULL
           OR s.update_time < NULLIF(:'after_time', '')::timestamptz
           OR (s.update_time = NULLIF(:'after_time', '')::timestamptz AND s.session_id < :'after_id'))
    ORDER BY s.update_time DESC, s.session_id DESC
    LIMIT :'limit'::int
)
SELECT page.session_id, page.update_time, COALESCE(t.title, '') AS title
FROM page
LEFT JOIN titles t ON t.session_id = page.session_id
ORDER BY page.update_time DESC, page.session_id DESC;

SELECT COALESCE(array_agg(session_id ORDER BY update_time DESC, session_id DESC), '{}'::text[]) AS ids
FROM (
    WITH matched_sessions AS MATERIALIZED (
        SELECT DISTINCT m.session_id
        FROM messages m
        WHERE m.user_id === :'user_id'
          AND m.content ||| :'q'
          AND (((m.role = 'user' AND m.agent = 'user' AND m.event_type = 'message')
                OR (m.role = 'assistant' AND m.agent = 'Confucius'
                    AND m.event_type IN ('message', 'token')))
               AND COALESCE(m.run_id, '') = ''
               AND COALESCE(m.agent_instance_id, '') = '')
    ),
    page AS MATERIALIZED (
        SELECT s.session_id, s.update_time
        FROM matched_sessions ms
        INNER JOIN sessions s ON s.session_id = ms.session_id AND s.user_id = :'user_id'
        WHERE (NULLIF(:'after_id', '') IS NULL
               OR s.update_time < NULLIF(:'after_time', '')::timestamptz
               OR (s.update_time = NULLIF(:'after_time', '')::timestamptz AND s.session_id < :'after_id'))
        ORDER BY s.update_time DESC, s.session_id DESC
        LIMIT :'limit'::int
    )
    SELECT page.session_id, page.update_time, COALESCE(t.title, '') AS title
    FROM page
    LEFT JOIN titles t ON t.session_id = page.session_id
    ORDER BY page.update_time DESC, page.session_id DESC
) page \gset

EXPLAIN (ANALYZE, BUFFERS)
SELECT matched.session_id AS session_id,
       representative.id AS message_id, representative.trace_id AS trace_id,
       representative.msg_index AS msg_index, representative.msg_time AS msg_time,
       representative.role AS role, representative.content AS content
FROM (
    SELECT m.session_id AS session_id, m.id AS message_id,
           ROW_NUMBER() OVER (PARTITION BY m.session_id ORDER BY m.msg_time DESC, m.id DESC) AS match_rank
    FROM messages m
    WHERE m.user_id === :'user_id'
      AND m.session_id === :'ids'::text[]
      AND m.content ||| :'q'
      AND (((m.role = 'user' AND m.agent = 'user' AND m.event_type = 'message')
            OR (m.role = 'assistant' AND m.agent = 'Confucius'
                AND m.event_type IN ('message', 'token')))
           AND COALESCE(m.run_id, '') = ''
           AND COALESCE(m.agent_instance_id, '') = '')
) matched
INNER JOIN messages representative ON representative.id = matched.message_id
WHERE matched.match_rank = 1
ORDER BY matched.session_id;