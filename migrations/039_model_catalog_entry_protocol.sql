-- 039_model_catalog_entry_protocol.sql
-- Optional per-model wire protocol. Empty preserves the Agent-wide default;
-- NewSnapshot validates the two supported values before either service boots.

ALTER TABLE `model_catalog_entries`
    ADD COLUMN `protocol` VARCHAR(32) NOT NULL DEFAULT '' COMMENT 'Optional wire protocol override: chat_completions or responses; empty uses the Agent default' AFTER `api_key`;
