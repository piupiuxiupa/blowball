-- BM25 index for candidate A with pg_search (ParadeDB).
-- Requires setup_pg_search.sql (pg_search extension).

DROP INDEX IF EXISTS public.idx_projection_bm25;
CREATE INDEX idx_projection_bm25
    ON message_search_projection
    USING paradedb ((user_id::pdb.literal_normalized), (session_id::pdb.literal_normalized), message_id, (content::pdb.jieba));