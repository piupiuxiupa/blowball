-- 033_model_catalog.sql
-- MySQL is the sole authority for the selectable model catalog and deployment
-- defaults. Empty entries are intentionally valid DDL but fail API/Agent boot;
-- populate both tables explicitly before starting those services.

CREATE TABLE IF NOT EXISTS `model_catalog_entries` (
    `name`                         VARCHAR(128) NOT NULL COMMENT 'Globally unique gateway model ID and client selection value',
    `display`                      VARCHAR(128) NOT NULL COMMENT 'User-facing display label; not a model identifier',
    `max_context_tokens`           INT UNSIGNED NOT NULL COMMENT 'Positive context-window quota',
    `max_completion_tokens`        INT UNSIGNED NOT NULL COMMENT 'Positive per-turn output quota',
    `thinking`                     TINYINT(1)   NOT NULL COMMENT 'Whether the model supports reasoning',
    `vision`                       TINYINT(1)   NOT NULL DEFAULT 0 COMMENT 'Whether image attachments are supported',
    `length_continue_expand_step`  INT          NOT NULL DEFAULT 0 COMMENT 'Continuation budget increment; zero siblings use application defaults when enabled',
    `length_continue_max_retries`  INT          NOT NULL DEFAULT 0 COMMENT 'Continuation attempt cap; both zero disables continuation',
    `sort_order`                   INT          NOT NULL DEFAULT 0 COMMENT 'Display order; model name breaks ties',
    PRIMARY KEY (`name`),
    KEY `idx_model_catalog_entries_order` (`sort_order`, `name`),
    CONSTRAINT `chk_model_catalog_entries_context` CHECK (`max_context_tokens` > 0),
    CONSTRAINT `chk_model_catalog_entries_completion` CHECK (`max_completion_tokens` > 0),
    CONSTRAINT `chk_model_catalog_entries_continue_step` CHECK (`length_continue_expand_step` >= 0),
    CONSTRAINT `chk_model_catalog_entries_continue_retries` CHECK (`length_continue_max_retries` >= 0),
    CONSTRAINT `chk_model_catalog_entries_thinking` CHECK (`thinking` IN (0, 1)),
    CONSTRAINT `chk_model_catalog_entries_vision` CHECK (`vision` IN (0, 1))
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='Database-authoritative selectable model catalog';

CREATE TABLE IF NOT EXISTS `model_catalog_settings` (
    `id`                       TINYINT UNSIGNED NOT NULL DEFAULT 1 COMMENT 'Fixed singleton key; must equal 1',
    `default_model`            VARCHAR(128)     NOT NULL DEFAULT '' COMMENT 'Empty = first entry ordered by sort_order,name',
    `default_reasoning_effort` VARCHAR(16)      NOT NULL DEFAULT '' COMMENT 'Empty = none; otherwise none|low|medium|high|xhigh|max',
    `title_model`              VARCHAR(128)     NOT NULL DEFAULT '' COMMENT 'Empty = effective default model; need not be selectable',
    PRIMARY KEY (`id`),
    CONSTRAINT `chk_model_catalog_settings_singleton` CHECK (`id` = 1)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='Singleton model catalog defaults; missing row means all empty';
