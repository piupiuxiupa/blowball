-- Prepare the pg_search candidate.
-- pg_search declares vector as a required extension; CASCADE installs it when
-- the image provides the vector extension files.

CREATE EXTENSION IF NOT EXISTS vector CASCADE;
CREATE EXTENSION IF NOT EXISTS pg_search CASCADE;