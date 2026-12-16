-- The existing MySQL ngram FULLTEXT index (migration 036) used as the baseline.
ALTER TABLE messages
    ADD FULLTEXT INDEX idx_messages_content_ngram (content) WITH PARSER ngram;