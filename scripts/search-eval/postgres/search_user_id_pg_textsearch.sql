-- Candidate B + pg_textsearch query (single statement, store SQL shape).
-- Parameters: user_id, q, after_id, after_time, limit+1.

PREPARE session_search(text, text, text, text, integer) AS
SELECT page.session_id AS session_id, page.update_time AS update_time,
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
        INNER JOIN sessions s ON s.session_id = m.session_id AND s.user_id = $1
        WHERE m.user_id = $1
          AND m.content <@> to_bm25query($2, 'public.idx_messages_bm25') < 0
          AND (((m.role = 'user' AND m.agent = 'user' AND m.event_type = 'message')
                OR (m.role = 'assistant' AND m.agent = 'Confucius'
                    AND m.event_type IN ('message', 'token')))
               AND COALESCE(m.run_id, '') = ''
               AND COALESCE(m.agent_instance_id, '') = '')
    ) matched
    WHERE matched.match_rank = 1
      AND (NULLIF($3, '') IS NULL
           OR matched.update_time < NULLIF($4, '')::timestamptz
           OR (matched.update_time = NULLIF($4, '')::timestamptz AND matched.session_id < $3))
    ORDER BY matched.update_time DESC, matched.session_id DESC
    LIMIT $5
) page
INNER JOIN messages representative ON representative.id = page.message_id
LEFT JOIN titles t ON t.session_id = page.session_id
ORDER BY page.update_time DESC, page.session_id DESC;

EXPLAIN (ANALYZE, BUFFERS)
EXECUTE session_search(:'user_id', :'q', :'after_id', :'after_time', :'limit');