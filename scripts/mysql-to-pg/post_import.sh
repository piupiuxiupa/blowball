#!/usr/bin/env bash
# Post-import PostgreSQL maintenance: align identity sequences, ANALYZE,
# rebuild the pg_search BM25 index after the bulk COPY, and ensure the search
# projection is backfilled.
#
# Environment: standard libpq variables (or PGHOST/PGPORT/PGUSER/PGPASSWORD/PGDATABASE).

set -euo pipefail
export PGTZ=${PGTZ:-UTC}

psql -X -q -v ON_ERROR_STOP=1 <<'SQL'
SET TIME ZONE 'UTC';

DO $$
DECLARE
    col record;
    seq text;
    max_id bigint;
BEGIN
    FOR col IN
        SELECT c.table_name, c.column_name
        FROM information_schema.columns c
        JOIN information_schema.tables t
          ON t.table_schema = c.table_schema AND t.table_name = c.table_name
        WHERE c.table_schema = 'public' AND c.is_identity = 'YES'
          AND t.table_type = 'BASE TABLE'
        ORDER BY c.table_name, c.ordinal_position
    LOOP
        seq := pg_get_serial_sequence(quote_ident(col.table_name), col.column_name);
        EXECUTE format('SELECT max(%I) FROM %I', col.column_name, col.table_name) INTO max_id;
        IF seq IS NOT NULL AND max_id IS NOT NULL THEN
            PERFORM setval(seq, max_id, true);
        END IF;
    END LOOP;
END;
$$;

-- Ensure any rows written without the projection trigger are present.
INSERT INTO message_search_projection (message_id, session_id, user_id, msg_time, content)
SELECT m.id, m.session_id, s.user_id, m.msg_time, m.content
FROM messages m
INNER JOIN sessions s ON s.session_id = m.session_id
WHERE ((m.role = 'user' AND m.agent = 'user' AND m.event_type = 'message')
       OR (m.role = 'assistant' AND m.agent = 'Confucius'
           AND m.event_type IN ('message', 'token')))
  AND COALESCE(m.run_id, '') = ''
  AND COALESCE(m.agent_instance_id, '') = ''
ON CONFLICT (message_id) DO NOTHING;

ANALYZE;

DROP INDEX IF EXISTS public.idx_projection_bm25;
CREATE INDEX idx_projection_bm25
    ON message_search_projection
    USING paradedb (
        (user_id::pdb.literal_normalized),
        (session_id::pdb.literal_normalized),
        message_id,
        (content::pdb.jieba)
    );
SQL

echo "post-import sequence alignment, ANALYZE and BM25 index rebuild complete"