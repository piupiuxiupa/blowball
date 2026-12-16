-- Candidate A + pg_textsearch query.
-- Drive sessions in (update_time DESC, session_id DESC) order; each session's
-- latest matching message is found via a LATERAL lookup (exact store semantics:
-- one latest row per session, session ordering, keyset cursor, limit+1).
-- Parameters: user_id, q, after_id, after_time, limit (limit+1 is passed).

PREPARE session_search(text, text, text, text, integer) AS
SELECT s.session_id AS session_id, s.update_time AS update_time,
       COALESCE(t.title, '') AS title,
       representative.id AS message_id, representative.trace_id AS trace_id,
       representative.msg_index AS msg_index, representative.msg_time AS msg_time,
       representative.role AS role, representative.content AS content
FROM sessions s
CROSS JOIN LATERAL (
    SELECT p.message_id AS message_id
    FROM message_search_projection p
    WHERE p.user_id = $1
      AND p.session_id = s.session_id
      AND p.content <@> to_bm25query($2, 'public.idx_projection_bm25') < 0
    ORDER BY p.msg_time DESC, p.message_id DESC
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
