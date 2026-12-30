-- 044_model_catalog_entry_efforts.sql
-- Per-model reasoning-effort capabilities and optional model-level defaults.
-- thinking remains the wire-family capability. Each thinking entry lists its
-- supported effort values in model_catalog_entry_efforts; non-thinking entries
-- have no rows and no model-level default. Existing thinking entries are
-- backfilled with the previous closed effort set; operators can then narrow
-- each model's set and set a model default where the deployment default is
-- unsupported.
--
-- Existing databases must apply this migration manually. Roll back only after
-- API/Agent binaries no longer read the new relation/column; older binaries
-- ignore both, so a binary rollback can keep this additive schema.

ALTER TABLE `model_catalog_entries`
    ADD COLUMN `default_reasoning_effort` VARCHAR(16) NOT NULL DEFAULT ''
        COMMENT 'Optional model-level default reasoning effort; empty uses the deployment default' AFTER `thinking`;

CREATE TABLE `model_catalog_entry_efforts` (
    `model_name` VARCHAR(128) NOT NULL COMMENT 'model_catalog_entries.name',
    `effort`     VARCHAR(16)  NOT NULL COMMENT 'Supported effort: none|low|medium|high|xhigh|max',
    PRIMARY KEY (`model_name`, `effort`),
    CONSTRAINT `fk_model_catalog_entry_efforts_model`
        FOREIGN KEY (`model_name`) REFERENCES `model_catalog_entries` (`name`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='Supported reasoning effort values per model catalog entry';

INSERT INTO `model_catalog_entry_efforts` (`model_name`, `effort`)
SELECT e.`name`, s.`effort`
FROM `model_catalog_entries` e
JOIN (
    SELECT 'none' AS `effort`
    UNION ALL SELECT 'low'
    UNION ALL SELECT 'medium'
    UNION ALL SELECT 'high'
    UNION ALL SELECT 'xhigh'
    UNION ALL SELECT 'max'
) s
WHERE e.`thinking` = 1;
