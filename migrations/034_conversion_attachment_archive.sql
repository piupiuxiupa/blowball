-- 034_conversion_attachment_archive.sql
-- Converted copies retain the source attachment IDs. Allow the same attachment
-- to be archived once per deletion batch when successive copies are deleted.

ALTER TABLE `attachments_deleted`
    DROP PRIMARY KEY,
    ADD PRIMARY KEY (`id`, `deletion_id`);
