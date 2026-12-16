-- BM25 index for candidate A with pg_textsearch + zhparser.
-- Requires setup_pg_textsearch.sql (public.chinese text search configuration).

DROP INDEX IF EXISTS public.idx_projection_bm25;
CREATE INDEX idx_projection_bm25
    ON message_search_projection
    USING bm25 (content)
    WITH (text_config = 'public.chinese');