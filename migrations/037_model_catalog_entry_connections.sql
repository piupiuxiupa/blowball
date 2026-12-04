-- 037_model_catalog_entry_connections.sql
-- Optional per-model OpenAI-compatible connections. Empty base_url/api_key pairs
-- preserve the deployment-global gateway and credential behavior. NewSnapshot
-- rejects half-configured pairs before either API or Agent becomes ready.

ALTER TABLE `model_catalog_entries`
    ADD COLUMN `base_url` VARCHAR(2048) NOT NULL DEFAULT '' COMMENT 'Optional model-specific OpenAI-compatible base URL; must be paired with api_key' AFTER `display`,
    ADD COLUMN `api_key` VARCHAR(512) NOT NULL DEFAULT '' COMMENT 'Optional model-specific API key; must be paired with base_url' AFTER `base_url`;
