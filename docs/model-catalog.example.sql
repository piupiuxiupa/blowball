-- Example initial data for migrations/033_model_catalog.sql.
--
-- Review and replace every model name, quota, capability, and default for the
-- target deployment before running this file. These values mirror the two
-- services' historical config.example.yaml files; they are not discovered from
-- a gateway and are not production recommendations.
--
-- This is deliberately INSERT-only: duplicate names fail instead of silently
-- overwriting production rows. Apply migrations/033_model_catalog.sql first.
-- API and Agent refuse to boot while model_catalog_entries is empty. Restart
-- every API/Agent replica after any later SQL change; Scheduler does not load
-- these tables.

START TRANSACTION;

INSERT INTO `model_catalog_entries` (
    `name`,
    `display`,
    `max_context_tokens`,
    `max_completion_tokens`,
    `thinking`,
    `vision`,
    `length_continue_expand_step`,
    `length_continue_max_retries`,
    `sort_order`
) VALUES
    -- name is the gateway model ID and request value; display is the UI label.
    -- Former openai.models[0], including its per-entry length_continue block.
    ('gpt-5', 'GPT 5', 400000, 16384, 1, 1, 8192, 3, 0),
    -- Former openai.models[1]; both zero continuation fields disable it.
    ('glm-4.7', 'GLM 4.7', 200000, 8192, 0, 0, 0, 0, 10);

INSERT INTO `model_catalog_settings` (
    `id`,
    `default_model`,
    `default_reasoning_effort`,
    `title_model`
) VALUES (
    1,
    'gpt-5',
    'none',
    -- Former agent-only openai.title_model; it need not be a selectable entry.
    'gpt-4o-mini'
);

COMMIT;
