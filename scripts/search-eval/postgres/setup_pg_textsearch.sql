-- Prepare the pg_textsearch + zhparser candidate.
-- The server must have been started with shared_preload_libraries containing
-- pg_textsearch (see deploy/postgres/Dockerfile).

CREATE EXTENSION IF NOT EXISTS pg_textsearch;
CREATE EXTENSION IF NOT EXISTS zhparser;

DROP TEXT SEARCH CONFIGURATION IF EXISTS public.chinese CASCADE;
CREATE TEXT SEARCH CONFIGURATION public.chinese (PARSER = zhparser);
ALTER TEXT SEARCH CONFIGURATION public.chinese
    ADD MAPPING FOR n,v,a,i,e,l WITH simple;