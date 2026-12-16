-- Candidate B + pg_textsearch query.
-- Parameters: user_id, q, after_id, after_time, limit (limit+1 is passed).

PREPARE session_search(text, text, text, text, integer) AS
SELECT s.session_id AS session_id, s.update_time AS update_time,
       COALESCE(t.title, '') AS title,
       representative.id AS message_id, representative.trace_id AS trace_id,
       representative.msg_index AS msg_index, representative.msg_time AS msg_time,
       representative.role AS role, representative.content AS content
FROM sessions s
CROSS JOIN LATERAL (
    SELECT m.id AS message_id
    FROM messages m
    WHERE m.user_id = $1
      AND m.session_id = s.session_id
      AND m.content <@> to_bm25query($2, 'public.idx_messages_bm25') < 0
      AND (((m.role = 'user' AND m.agent = 'user' AND m.event_type = 'message')
                OR (m.role = 'assistant' AND m.agent = 'Confucius'
                    AND m.event_type IN ('message', 'token')))
               AND COALESCE(m.run_id, '') = ''
               AND COALESCE(m.agent_instance_id, '') = '')
    ORDER BY m.msg_time DESC, m.id DESC
    LIMIT 1
) latest
INNER JOIN messages representative ON representative.id = latest.message_id
LEFT JOIN titles t ON t.session_id = s.session_id
WHERE s.user_id = $1
  AND (NULLIF($3, '') IS NULL
       OR s.update_time < NULLIF($4, '')::timestamptz
       OR (s.update_time = NULLIF($4, '')::timestamptz AND s.session_id < $3))
ORDER BY s.update_time DESC, s.session_id DESC
LIMIT $5;

EXPLAIN (ANALYZE, BUFFERS)
EXECUTE session_search(:'user_id', :'q', :'after_id', :'after_time', :'limit');
