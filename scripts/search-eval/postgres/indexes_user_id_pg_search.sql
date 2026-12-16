-- BM25 partial index for candidate B with pg_search (ParadeDB).
-- The WHERE predicate keeps non-searchable rows out of the index.

DROP INDEX IF EXISTS public.idx_messages_bm25;
CREATE INDEX idx_messages_bm25
    ON messages
    USING paradedb ((user_id::pdb.literal_normalized), (session_id::pdb.literal_normalized), id, (content::pdb.jieba))
    WHERE (((role = 'user' AND agent = 'user' AND event_type = 'message')
            OR (role = 'assistant' AND agent = 'Confucius'
                AND event_type IN ('message', 'token')))
           AND COALESCE(run_id, '') = ''
           AND COALESCE(agent_instance_id, '') = '');