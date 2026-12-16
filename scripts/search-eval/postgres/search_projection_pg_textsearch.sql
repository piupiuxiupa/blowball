-- Candidate A + pg_textsearch query (single statement, store SQL shape).
-- pg_textsearch does not support owner filters inside the BM25 index; this
-- evaluates the natural store-equivalent query with the user's rows filtered
-- before BM25 scoring. Parameters: user_id, q, after_id, after_time, limit+1.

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
        SELECT p.session_id AS session_id, s.update_time AS update_time,
               p.message_id AS message_id,
               ROW_NUMBER() OVER (PARTITION BY p.session_id ORDER BY p.msg_time DESC, p.message_id DESC) AS match_rank
        FROM message_search_projection p
        INNER JOIN sessions s ON s.session_id = p.session_id AND s.user_id = $1
        WHERE p.user_id = $1
          AND p.content <@> to_bm25query($2, 'public.idx_projection_bm25') < 0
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