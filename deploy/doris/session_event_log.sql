-- Session audit event log for Doris 4.1.0.
-- Run manually after selecting/creating the configured database. The agent never
-- creates or alters this table. There is deliberately no TTL, historical
-- partition drop, foreign key, or cleanup job: formal audit logs are permanent.

CREATE TABLE IF NOT EXISTS `session_event_log` (
    -- Unique-key columns must be first. Redelivery of the same event is idempotent.
    `session_id`          VARCHAR(64)  NOT NULL COMMENT 'Owning session UUID',
    `event_time`          DATETIME(3)  NOT NULL COMMENT 'Event occurrence time, UTC+8 milliseconds',
    `event_id`            VARCHAR(64)  NOT NULL COMMENT 'Event UUID; stable across Stream Load retries',

    `schema_version`      INT          NOT NULL COMMENT 'Canonical event schema version',
    `event_type`          VARCHAR(32)  NOT NULL COMMENT 'turn/llm/tool/context semantic event type',
    `event_seq`           BIGINT       NOT NULL COMMENT 'Monotonic sequence within trace_id',
    `user_id`             VARCHAR(64)  NOT NULL COMMENT 'Owning user UUID',
    `trace_id`            VARCHAR(64)  NOT NULL COMMENT 'User turn / run UUID',
    `source`              VARCHAR(32)  NOT NULL COMMENT 'interactive | scheduled | legacy_interactive',

    `agent`               VARCHAR(128) NULL COMMENT 'Agent display label',
    `agent_run_id`        VARCHAR(128) NULL COMMENT 'Per-agent invocation identity',
    `parent_run_id`       VARCHAR(128) NULL COMMENT 'Parent invocation identity',
    `round_no`            INT          NULL COMMENT 'Round within agent_run_id',
    `step_no`             INT          NULL COMMENT 'Step within agent_run_id',
    `purpose`             VARCHAR(40)  NULL COMMENT 'main/retry/compaction/title/follow_ups/etc.',
    `call_seq`            BIGINT       NULL COMMENT 'LLM call sequence within trace_id',
    `call_id`             VARCHAR(64)  NULL COMMENT 'One LLM request identity',
    `tool_call_id`        VARCHAR(128) NULL COMMENT 'One model-to-tool pairing identity',
    `tool_name`           VARCHAR(256) NULL COMMENT 'Tool/function name',

    `request_status`      VARCHAR(16)  NULL COMMENT 'completed | failed | cancelled | timeout',
    `finish_reason`       VARCHAR(64)  NULL COMMENT 'Provider-owned raw finish_reason',
    `http_status`         INT          NULL COMMENT 'Provider HTTP status when applicable',
    `model`               VARCHAR(256) NULL COMMENT 'Requested/resolved model name',
    `protocol`            VARCHAR(32)  NULL COMMENT 'chat_completions | responses',
    `reasoning_effort`    VARCHAR(32)  NULL COMMENT 'Effective reasoning effort',
    `output_format`       VARCHAR(32)  NULL COMMENT 'Effective turn output format',
    `config_json`         STRING       NULL COMMENT 'Allowlisted non-secret effective configuration JSON',

    `start_time`          DATETIME(3)  NULL COMMENT 'Call/tool start time, UTC+8',
    `first_output_time`   DATETIME(3)  NULL COMMENT 'First non-empty content/reasoning/tool delta, UTC+8',
    `end_time`            DATETIME(3)  NULL COMMENT 'Terminal outcome time, UTC+8',
    `duration_ms`         BIGINT       NULL COMMENT 'End-to-start duration in milliseconds',
    `ttft_ms`             BIGINT       NULL COMMENT 'First-output-to-start latency in milliseconds',
    `generation_ms`       BIGINT       NULL COMMENT 'End-to-first-output duration in milliseconds',
    `tokens_per_second`   DOUBLE       NULL COMMENT 'Provider output tokens / generation seconds',

    `input_tokens`        BIGINT       NULL COMMENT 'Provider prompt/input tokens',
    `cache_read_tokens`   BIGINT       NULL COMMENT 'Provider cache-read input tokens; NULL means unreported',
    `output_tokens`       BIGINT       NULL COMMENT 'Provider completion/output tokens',
    `reasoning_tokens`    BIGINT       NULL COMMENT 'Provider reasoning tokens',
    `total_tokens`        BIGINT       NULL COMMENT 'Provider total tokens',
    `tool_call_count`     INT          NULL COMMENT 'Model-returned or turn-total tool call count',
    `tool_success_count`  INT          NULL COMMENT 'Successfully executed tool calls',
    `usage_complete`      BOOLEAN      NULL COMMENT 'FALSE when any required provider usage is missing',

    `content`             STRING       NULL COMMENT 'Full user/model/context content without truncation',
    `request_json`        STRING       NULL COMMENT 'Exact as-sent LLM request JSON with image redaction',
    `response_json`       STRING       NULL COMMENT 'Full stitched LLM response JSON',
    `tool_input_json`     STRING       NULL COMMENT 'Full tool arguments, including invalid JSON text',
    `tool_output`         STRING       NULL COMMENT 'Full final tool result returned to the model',
    `payload_json`        STRING       NULL COMMENT 'Event-specific context/round/step payload JSON',
    `error_message`       STRING       NULL COMMENT 'Full provider/tool/turn error detail'
)
UNIQUE KEY(`session_id`, `event_time`, `event_id`)
AUTO PARTITION BY RANGE (date_trunc(`event_time`, 'day')) ()
DISTRIBUTED BY HASH(`session_id`) BUCKETS AUTO
PROPERTIES (
    "enable_unique_key_merge_on_write" = "true"
);
