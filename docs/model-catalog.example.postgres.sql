-- PostgreSQL example initial data (same rows as model-catalog.example.sql).
-- Apply migrations/postgres/040_baseline.sql plus later same-numbered migrations
-- (or the fresh-install bootstrap snapshot migrations/bootstrap/postgres.sql)
-- first; identifiers are unquoted and boolean columns use TRUE/FALSE.
--
-- Review and replace every model name, quota, capability, and default for the
-- target deployment before running this file. These values mirror the two
-- services' historical config.example.yaml files; they are not discovered from
-- a gateway and are not production recommendations.
--
-- This is deliberately INSERT-only: duplicate names fail instead of silently
-- overwriting production rows. Apply model catalog migrations 033, 037, 039 and
-- 044 (or the fresh-install bootstrap snapshot) first. The connection and
-- protocol columns default to empty strings, preserving the global gateway and
-- Agent-wide chat_completions default for these rows. Every thinking entry
-- needs at least one supported reasoning effort row; default_reasoning_effort
-- may be empty to inherit the deployment default.
-- API and Agent refuse to boot while model_catalog_entries is empty. Restart
-- every API/Agent replica after any later SQL change; Scheduler does not load
-- these tables.

START TRANSACTION;

INSERT INTO model_catalog_entries (
    name,
    display,
    max_context_tokens,
    max_completion_tokens,
    thinking,
    default_reasoning_effort,
    vision,
    protocol,
    length_continue_expand_step,
    length_continue_max_retries,
    sort_order
) VALUES
    -- name is the gateway model ID and request value; display is the UI label.
    -- Former openai.models[0], including its per-entry length_continue block.
    -- Empty default_reasoning_effort inherits the deployment default ('none').
    ('gpt-5', 'GPT 5', 400000, 16384, TRUE, '', TRUE, '', 8192, 3, 0),
    -- Former openai.models[1]; both zero continuation fields disable it.
    -- Non-thinking entries must not have effort rows or a model default.
    ('glm-4.7', 'GLM 4.7', 200000, 8192, FALSE, '', FALSE, '', 0, 0, 10);

INSERT INTO model_catalog_entry_efforts (model_name, effort) VALUES
    -- Supported reasoning_effort values for the thinking model above.
    ('gpt-5', 'none'),
    ('gpt-5', 'low'),
    ('gpt-5', 'medium'),
    ('gpt-5', 'high'),
    ('gpt-5', 'xhigh'),
    ('gpt-5', 'max');

INSERT INTO model_catalog_settings (
    id,
    default_model,
    default_reasoning_effort,
    title_model
) VALUES (
    1,
    'gpt-5',
    'none',
    -- Former agent-only openai.title_model; it need not be a selectable entry.
    'gpt-4o-mini'
);

COMMIT;

-- Optional per-model connection example. Replace both placeholders together;
-- a half-configured pair fails API/Agent startup. Never use a real key here.
-- UPDATE model_catalog_entries
-- SET base_url = 'https://replace-with-model-gateway.example/v1',
--     api_key = 'REPLACE_WITH_MODEL_KEY'
-- WHERE name = 'glm-4.7';
--
-- Optional Responses override (empty protocol inherits openai.protocol, whose
-- default is chat_completions). Restart every API/Agent replica after changing it.
-- UPDATE model_catalog_entries SET protocol = 'responses' WHERE name = 'gpt-5';
