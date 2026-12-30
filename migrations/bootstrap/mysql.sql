-- ============================================================================
-- MySQL one-shot schema bootstrap snapshot.
-- Generated from the ordered incremental track migrations/mysql/001..044.
--
-- Use this file ONLY to initialize an EMPTY MySQL 8.0 database:
--   mysql -h <host> -u <user> -p <database> < migrations/bootstrap/mysql.sql
--
-- Existing databases must keep upgrading with the numbered incremental
-- migrations; do not run this snapshot against an already initialized database.
-- Whenever a new numbered migration is added, regenerate/update this snapshot
-- and run the bootstrap parity test.
-- ============================================================================

/*!40103 SET @OLD_TIME_ZONE=@@TIME_ZONE */;
/*!40103 SET TIME_ZONE='+00:00' */;
/*!40014 SET @OLD_UNIQUE_CHECKS=@@UNIQUE_CHECKS, UNIQUE_CHECKS=0 */;
/*!40014 SET @OLD_FOREIGN_KEY_CHECKS=@@FOREIGN_KEY_CHECKS, FOREIGN_KEY_CHECKS=0 */;
/*!40101 SET @OLD_SQL_MODE=@@SQL_MODE, SQL_MODE='NO_AUTO_VALUE_ON_ZERO' */;
/*!40111 SET @OLD_SQL_NOTES=@@SQL_NOTES, SQL_NOTES=0 */;
/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `attachments` (
  `id` char(36) NOT NULL COMMENT 'UUIDv7; also the on-disk filename stem',
  `user_id` char(36) NOT NULL COMMENT 'Owning user (from the verified JWT)',
  `session_id` char(36) DEFAULT NULL COMMENT 'Owning session; NULL = staged (uploaded, not yet claimed by a session)',
  `filename` varchar(255) NOT NULL COMMENT 'Original client filename, display only (never used in paths)',
  `mime` varchar(64) NOT NULL COMMENT 'MIME sniffed from the file header magic bytes',
  `size` bigint NOT NULL COMMENT 'File size in bytes',
  `message_id` bigint DEFAULT NULL COMMENT 'Best-effort send linkage for orphan cleanup; NULL until backfilled',
  `create_time` timestamp(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  KEY `ix_attachments_session` (`session_id`),
  KEY `ix_attachments_user_session` (`user_id`,`session_id`),
  KEY `ix_attachments_session_created` (`session_id`,`create_time`),
  CONSTRAINT `fk_attachments_session` FOREIGN KEY (`session_id`) REFERENCES `sessions` (`session_id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='Chat image attachment registry (files under data/{user}/attachments/{session})';
/*!40101 SET character_set_client = @saved_cs_client */;
/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `attachments_deleted` (
  `id` char(36) NOT NULL COMMENT 'Original attachments.id',
  `user_id` char(36) NOT NULL COMMENT 'Original attachments.user_id',
  `session_id` char(36) DEFAULT NULL COMMENT 'Original attachments.session_id (NULL when the row was staged)',
  `filename` varchar(255) NOT NULL COMMENT 'Original attachments.filename',
  `mime` varchar(64) NOT NULL COMMENT 'Original attachments.mime',
  `size` bigint NOT NULL COMMENT 'Original attachments.size',
  `message_id` bigint DEFAULT NULL COMMENT 'Original attachments.message_id',
  `create_time` timestamp(3) NOT NULL COMMENT 'Original create_time copied verbatim',
  `deleted_at` timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP COMMENT 'When the row was archived',
  `deletion_id` char(36) NOT NULL COMMENT 'UUID grouping all rows from the same delete operation',
  PRIMARY KEY (`id`,`deletion_id`),
  KEY `idx_attachments_deleted_session` (`session_id`),
  KEY `idx_attachments_deleted_deletion` (`deletion_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='Verbatim archive of deleted attachments rows';
/*!40101 SET character_set_client = @saved_cs_client */;
/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `context_compactions` (
  `id` bigint NOT NULL AUTO_INCREMENT COMMENT 'Surrogate PK; (session_id, id) max row is the stitching source (latest-wins)',
  `session_id` char(36) NOT NULL COMMENT 'FK sessions.session_id (cascades with session deletion)',
  `user_id` char(36) NOT NULL COMMENT 'Owning user (denormalized for queries without a join)',
  `trace_id` char(36) NOT NULL COMMENT 'Request trace that produced the compaction',
  `trigger_kind` varchar(16) NOT NULL COMMENT 'mid_turn | turn_start',
  `trigger_tokens` int NOT NULL COMMENT 'Measured context pressure (prompt+completion of the last round) at trigger',
  `content` mediumtext NOT NULL COMMENT 'Bare checkpoint summary text; the <compacted-summary> framing wraps it at stitch time',
  `boundary_msg_time` timestamp(3) NOT NULL COMMENT 'Composite cursor: msg_time of the last shadowed messages row',
  `boundary_msg_index` int NOT NULL COMMENT 'Composite cursor: msg_index of the last shadowed messages row',
  `boundary_msg_id` bigint NOT NULL COMMENT 'Composite cursor: id of the last shadowed messages row',
  `anchor_json` mediumtext COMMENT 'Bounded first-message agent.Message JSON when the full anchor exceeds its budget',
  `anchor_truncated` tinyint(1) NOT NULL DEFAULT '0' COMMENT '1 when anchor_json supersedes the original first message for model context',
  `shadowed_tokens` int NOT NULL COMMENT 'Approximate size of the shadowed span (the summary call prompt size)',
  `summary_model` varchar(128) NOT NULL COMMENT 'Model that generated the summary (the orchestrating agent model)',
  `summary_prompt_tokens` int NOT NULL DEFAULT '0' COMMENT 'Summary LLM call prompt tokens',
  `summary_completion_tokens` int NOT NULL DEFAULT '0' COMMENT 'Summary LLM call completion tokens',
  `retained_results_json` mediumtext COMMENT 'Deterministic retained-tail tool-result summaries keyed by tool_call_id (JSON)',
  `measurement_basis` varchar(24) DEFAULT NULL COMMENT 'provider_observed | estimated',
  `pre_compaction_tokens` int DEFAULT NULL COMMENT 'Estimated next-request input size before compaction',
  `input_budget_tokens` int DEFAULT NULL COMMENT 'Effective input budget at compaction time',
  `post_compaction_tokens` int DEFAULT NULL COMMENT 'Validated estimated next-request input size after compaction',
  `retained_tail_messages` int DEFAULT NULL COMMENT 'Agent messages retained verbatim or as deterministic summaries',
  `summary_strategy` varchar(32) DEFAULT NULL COMMENT 'one_shot | chunked | fallback',
  `tool_summary_count` int DEFAULT NULL COMMENT 'Retained tool results replaced with deterministic summaries',
  `tool_activity_count` int DEFAULT NULL COMMENT 'Tool calls represented in the checkpoint activity ledger',
  `tool_activity_json` mediumtext COMMENT 'Structured merged tool-activity ledger (JSON)',
  `create_time` timestamp(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) COMMENT 'When the compaction completed (millisecond precision)',
  PRIMARY KEY (`id`),
  KEY `idx_ctx_comp_session` (`session_id`,`id`),
  CONSTRAINT `fk_ctx_comp_session` FOREIGN KEY (`session_id`) REFERENCES `sessions` (`session_id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='Append-only context-compaction checkpoint records (latest row wins for stitching)';
/*!40101 SET character_set_client = @saved_cs_client */;
/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `file_versions` (
  `id` bigint unsigned NOT NULL AUTO_INCREMENT,
  `user_id` varchar(64) NOT NULL COMMENT 'users.user_id (no FK; PK isolation suffices)',
  `path` varchar(1024) NOT NULL COMMENT 'Workspace-relative slash-separated path of the artifact',
  `version_id` varchar(64) NOT NULL COMMENT 'UUID v7; blob address within the version store',
  `size` bigint NOT NULL COMMENT 'Snapshot size in bytes',
  `mime` varchar(255) NOT NULL DEFAULT '' COMMENT 'MIME type inferred at snapshot time',
  `sha256` char(64) NOT NULL COMMENT 'Hex content digest; dedups identical consecutive snapshots',
  `create_time` timestamp(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_version_id` (`version_id`),
  UNIQUE KEY `uk_user_path_version` (`user_id`,`path`(255),`version_id`),
  KEY `idx_user_path_time` (`user_id`,`path`(255),`create_time`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='Per-turn artifact version index';
/*!40101 SET character_set_client = @saved_cs_client */;
/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `llm_raw_log` (
  `id` bigint NOT NULL AUTO_INCREMENT COMMENT 'Surrogate PK (insert order)',
  `call_id` char(36) NOT NULL COMMENT 'LLM call anchor: every row of one call (request/chunks/response/error) shares it',
  `seq` int NOT NULL COMMENT 'Monotonic call sequence; ordering of calls within a trace',
  `frame_index` int NOT NULL DEFAULT '0' COMMENT 'Record ordinal within the call: request=0, kind=chunk 1..N in arrival order, response/error last (ORDER BY seq, frame_index)',
  `trace_id` char(36) NOT NULL COMMENT 'Request trace that produced the call',
  `session_id` char(36) NOT NULL COMMENT 'Session the call belongs to (denormalized; intentionally no FK so rows survive session deletion)',
  `user_id` char(36) NOT NULL COMMENT 'Owning user (denormalized for queries without a join)',
  `agent` varchar(32) NOT NULL COMMENT 'Agent that made the call: Confucius | Chongzhi | Liang | title',
  `kind` varchar(16) NOT NULL COMMENT 'request | chunk | response | error',
  `model` varchar(128) NOT NULL COMMENT 'Model name as requested',
  `finish_reason` varchar(32) NOT NULL DEFAULT '' COMMENT 'finish_reason from the response (redundant with raw)',
  `http_status` smallint NOT NULL DEFAULT '0' COMMENT 'Gateway HTTP status on kind=error; 0 otherwise',
  `duration_ms` int NOT NULL DEFAULT '0' COMMENT 'Stream duration from request-send to completion (redundant with raw)',
  `raw` mediumtext NOT NULL COMMENT 'Raw payload: as-sent request JSON / per-frame wire-bytes chunk JSON / stitched response JSON / gateway error body',
  `msg_time` timestamp(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) COMMENT 'When the record was captured (millisecond precision)',
  `update_time` timestamp(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3) COMMENT 'Row maintenance timestamp',
  PRIMARY KEY (`id`),
  KEY `idx_llm_raw_session_seq` (`session_id`,`seq`,`frame_index`),
  KEY `idx_llm_raw_trace_seq` (`trace_id`,`seq`),
  KEY `idx_llm_raw_time` (`msg_time`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='Raw LLM request/response/error log (llm-raw-capture; no FK, never cleaned)';
/*!40101 SET character_set_client = @saved_cs_client */;
/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `messages` (
  `id` bigint NOT NULL AUTO_INCREMENT COMMENT 'Surrogate PK',
  `session_id` char(36) NOT NULL COMMENT 'FK sessions.session_id',
  `msg_time` timestamp(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) COMMENT 'When the message/event was produced (millisecond precision)',
  `agent` varchar(32) NOT NULL COMMENT 'user | Confucius | Chongzhi | Liang; the producer of this row',
  `msg_index` int NOT NULL COMMENT 'Per-turn sequence number (0 for user message, 1+ for assistant events)',
  `tool_call_id` varchar(64) DEFAULT NULL COMMENT 'Placeholder anchor: joins this row to its tool_calls payload; set only on tool placeholder rows',
  `role` varchar(16) DEFAULT NULL COMMENT 'OpenAI role (user/assistant/tool); NULL for marker events',
  `event_type` varchar(16) NOT NULL DEFAULT 'token' COMMENT 'message | token | tool_call | agent_start | agent_end | agent_error',
  `status` varchar(16) DEFAULT NULL COMMENT 'NULL normal; interrupted on truncated cancel/error finals',
  `content` mediumtext NOT NULL COMMENT 'Message body (text or JSON for tool calls)',
  `attachments_json` mediumtext COMMENT 'JSON array [{id, filename, mime}] of image attachment references',
  `reasoning_content` mediumtext COMMENT 'Merged reasoning on assistant final rows; NULL on legacy event rows',
  `trace_id` char(36) NOT NULL COMMENT 'Request trace that produced this message',
  `client_msg_id` char(64) DEFAULT NULL COMMENT 'Idempotency key: write-behind UUIDs (legacy) or deterministic {trace_id}:{msg_index} for mid-turn-flushed turns; NULL on legacy rows',
  `run_id` char(64) DEFAULT NULL COMMENT 'Sub-agent invocation identity: the parent invoke_* tool_call id; NULL on non-sub-agent events and legacy rows',
  `agent_instance_id` char(24) DEFAULT NULL COMMENT 'Stable dynamic sub-agent instance identity; NULL on top-level and legacy rows',
  `update_time` timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_messages_client_msg_id` (`client_msg_id`),
  KEY `idx_messages_session_index` (`session_id`,`msg_index`),
  KEY `idx_messages_session_time` (`session_id`,`msg_time`),
  FULLTEXT KEY `idx_messages_content_ngram` (`content`) /*!50100 WITH PARSER `ngram` */ ,
  CONSTRAINT `fk_messages_session` FOREIGN KEY (`session_id`) REFERENCES `sessions` (`session_id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='blowball per-session message log';
/*!40101 SET character_set_client = @saved_cs_client */;
/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `messages_deleted` (
  `id` bigint NOT NULL COMMENT 'Original messages.id (preserved, not AUTO_INCREMENT)',
  `session_id` char(36) NOT NULL COMMENT 'Original messages.session_id',
  `msg_time` timestamp(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) COMMENT 'When the message/event was produced (millisecond precision)',
  `agent` varchar(32) NOT NULL COMMENT 'user | Confucius | Chongzhi | Liang; the producer of this row',
  `msg_index` int NOT NULL COMMENT 'Per-turn sequence number (0 for user message, 1+ for assistant events)',
  `role` varchar(16) DEFAULT NULL COMMENT 'OpenAI role (user/assistant/tool); NULL for marker events',
  `event_type` varchar(16) NOT NULL DEFAULT 'token' COMMENT 'message | token | tool_call | agent_start | agent_end | agent_error | reasoning',
  `content` mediumtext NOT NULL COMMENT 'Message body (text or JSON for tool calls)',
  `attachments_json` mediumtext COMMENT 'Original messages.attachments_json copied verbatim',
  `trace_id` char(36) NOT NULL COMMENT 'Request trace that produced this message',
  `update_time` timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP COMMENT 'Original update_time copied verbatim',
  `deleted_at` timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP COMMENT 'When the row was archived',
  `deletion_id` char(36) NOT NULL COMMENT 'UUID grouping all rows from the same delete operation',
  PRIMARY KEY (`id`),
  KEY `idx_messages_deleted_session` (`session_id`),
  KEY `idx_messages_deleted_deletion` (`deletion_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='Verbatim archive of deleted messages rows';
/*!40101 SET character_set_client = @saved_cs_client */;
/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `model_catalog_entries` (
  `name` varchar(128) NOT NULL COMMENT 'Globally unique gateway model ID and client selection value',
  `display` varchar(128) NOT NULL COMMENT 'User-facing display label; not a model identifier',
  `base_url` varchar(2048) NOT NULL DEFAULT '' COMMENT 'Optional model-specific OpenAI-compatible base URL; must be paired with api_key',
  `api_key` varchar(512) NOT NULL DEFAULT '' COMMENT 'Optional model-specific API key; must be paired with base_url',
  `protocol` varchar(32) NOT NULL DEFAULT '' COMMENT 'Optional wire protocol override: chat_completions or responses; empty uses the Agent default',
  `max_context_tokens` int unsigned NOT NULL COMMENT 'Positive context-window quota',
  `max_completion_tokens` int unsigned NOT NULL COMMENT 'Positive per-turn output quota',
  `thinking` tinyint(1) NOT NULL COMMENT 'Whether the model supports reasoning',
  `default_reasoning_effort` varchar(16) NOT NULL DEFAULT '' COMMENT 'Optional model-level default reasoning effort; empty uses the deployment default',
  `vision` tinyint(1) NOT NULL DEFAULT '0' COMMENT 'Whether image attachments are supported',
  `length_continue_expand_step` int NOT NULL DEFAULT '0' COMMENT 'Continuation budget increment; zero siblings use application defaults when enabled',
  `length_continue_max_retries` int NOT NULL DEFAULT '0' COMMENT 'Continuation attempt cap; both zero disables continuation',
  `sort_order` int NOT NULL DEFAULT '0' COMMENT 'Display order; model name breaks ties',
  PRIMARY KEY (`name`),
  KEY `idx_model_catalog_entries_order` (`sort_order`,`name`),
  CONSTRAINT `chk_model_catalog_entries_completion` CHECK ((`max_completion_tokens` > 0)),
  CONSTRAINT `chk_model_catalog_entries_context` CHECK ((`max_context_tokens` > 0)),
  CONSTRAINT `chk_model_catalog_entries_continue_retries` CHECK ((`length_continue_max_retries` >= 0)),
  CONSTRAINT `chk_model_catalog_entries_continue_step` CHECK ((`length_continue_expand_step` >= 0)),
  CONSTRAINT `chk_model_catalog_entries_thinking` CHECK ((`thinking` in (0,1))),
  CONSTRAINT `chk_model_catalog_entries_vision` CHECK ((`vision` in (0,1)))
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='Database-authoritative selectable model catalog';
/*!40101 SET character_set_client = @saved_cs_client */;
/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `model_catalog_entry_efforts` (
  `model_name` varchar(128) NOT NULL COMMENT 'model_catalog_entries.name',
  `effort` varchar(16) NOT NULL COMMENT 'Supported effort: none|low|medium|high|xhigh|max',
  PRIMARY KEY (`model_name`,`effort`),
  CONSTRAINT `fk_model_catalog_entry_efforts_model` FOREIGN KEY (`model_name`) REFERENCES `model_catalog_entries` (`name`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='Supported reasoning effort values per model catalog entry';
/*!40101 SET character_set_client = @saved_cs_client */;
/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `model_catalog_settings` (
  `id` tinyint unsigned NOT NULL DEFAULT '1' COMMENT 'Fixed singleton key; must equal 1',
  `default_model` varchar(128) NOT NULL DEFAULT '' COMMENT 'Empty = first entry ordered by sort_order,name',
  `default_reasoning_effort` varchar(16) NOT NULL DEFAULT '' COMMENT 'Empty = none; otherwise none|low|medium|high|xhigh|max',
  `title_model` varchar(128) NOT NULL DEFAULT '' COMMENT 'Empty = effective default model; need not be selectable',
  PRIMARY KEY (`id`),
  CONSTRAINT `chk_model_catalog_settings_singleton` CHECK ((`id` = 1))
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='Singleton model catalog defaults; missing row means all empty';
/*!40101 SET character_set_client = @saved_cs_client */;
/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `scheduled_attachments` (
  `id` char(36) NOT NULL,
  `user_id` char(36) NOT NULL,
  `session_id` char(36) NOT NULL COMMENT 'Scheduled sessions have no staged-upload state',
  `filename` varchar(255) NOT NULL,
  `mime` varchar(64) NOT NULL,
  `size` bigint NOT NULL,
  `message_id` bigint DEFAULT NULL,
  `create_time` timestamp(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  KEY `ix_scheduled_attachments_session` (`session_id`),
  KEY `ix_scheduled_attachments_user_session` (`user_id`,`session_id`),
  CONSTRAINT `fk_scheduled_attachments_session` FOREIGN KEY (`session_id`) REFERENCES `scheduled_sessions` (`session_id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='Scheduled-task chat image attachment registry';
/*!40101 SET character_set_client = @saved_cs_client */;
/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `scheduled_attachments_deleted` (
  `id` char(36) NOT NULL,
  `user_id` char(36) NOT NULL,
  `session_id` char(36) NOT NULL,
  `filename` varchar(255) NOT NULL,
  `mime` varchar(64) NOT NULL,
  `size` bigint NOT NULL,
  `message_id` bigint DEFAULT NULL,
  `create_time` timestamp(3) NOT NULL,
  `deleted_at` timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `deletion_id` char(36) NOT NULL,
  PRIMARY KEY (`id`),
  KEY `idx_scheduled_attachments_deleted_session` (`session_id`),
  KEY `idx_scheduled_attachments_deleted_deletion` (`deletion_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='Verbatim archive of deleted scheduled_attachments rows';
/*!40101 SET character_set_client = @saved_cs_client */;
/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `scheduled_context_compactions` (
  `id` bigint NOT NULL AUTO_INCREMENT,
  `session_id` char(36) NOT NULL,
  `user_id` char(36) NOT NULL,
  `trace_id` char(36) NOT NULL,
  `trigger_kind` varchar(16) NOT NULL,
  `trigger_tokens` int NOT NULL,
  `content` mediumtext NOT NULL,
  `boundary_msg_time` timestamp(3) NOT NULL,
  `boundary_msg_index` int NOT NULL,
  `boundary_msg_id` bigint NOT NULL,
  `anchor_json` mediumtext,
  `anchor_truncated` tinyint(1) NOT NULL DEFAULT '0',
  `shadowed_tokens` int NOT NULL,
  `summary_model` varchar(128) NOT NULL,
  `summary_prompt_tokens` int NOT NULL DEFAULT '0',
  `summary_completion_tokens` int NOT NULL DEFAULT '0',
  `retained_results_json` mediumtext,
  `measurement_basis` varchar(24) DEFAULT NULL,
  `pre_compaction_tokens` int DEFAULT NULL,
  `input_budget_tokens` int DEFAULT NULL,
  `post_compaction_tokens` int DEFAULT NULL,
  `retained_tail_messages` int DEFAULT NULL,
  `summary_strategy` varchar(32) DEFAULT NULL,
  `tool_summary_count` int DEFAULT NULL,
  `tool_activity_count` int DEFAULT NULL,
  `tool_activity_json` mediumtext,
  `create_time` timestamp(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  KEY `idx_scheduled_ctx_comp_session` (`session_id`,`id`),
  CONSTRAINT `fk_scheduled_ctx_comp_session` FOREIGN KEY (`session_id`) REFERENCES `scheduled_sessions` (`session_id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='Scheduled-task append-only context-compaction checkpoints';
/*!40101 SET character_set_client = @saved_cs_client */;
/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `scheduled_execution_receipts` (
  `occurrence_id` char(36) NOT NULL COMMENT 'One execution receipt per occurrence',
  `task_id` char(36) NOT NULL,
  `user_id` char(36) NOT NULL,
  `run_id` char(36) NOT NULL COMMENT 'Stable turn run identity from the Scheduler',
  `session_id` char(36) NOT NULL COMMENT 'Stable scheduled session identity',
  `attempt_count` int unsigned NOT NULL COMMENT 'Scheduler attempt counter at acceptance',
  `config_fingerprint` char(64) NOT NULL COMMENT 'Non-secret configuration fingerprint; identity, not credentials',
  `receipt_generation` bigint unsigned NOT NULL DEFAULT '1' COMMENT 'Execution identity generation; a new grant requires a new generation',
  `status` varchar(16) NOT NULL COMMENT 'accepted|preparing|start_intent|running|succeeded|error|cancelled|interrupted|skipped|uncertain',
  `reason` varchar(64) NOT NULL DEFAULT '',
  `last_error` text,
  `runtime_attempts` int unsigned NOT NULL DEFAULT '0' COMMENT 'Bounded pre-start preparation retries owned by the Runtime',
  `worker_generation` varchar(96) NOT NULL DEFAULT '' COMMENT 'Runtime worker generation holding the lease',
  `lease_until` datetime(3) DEFAULT NULL,
  `accepted_at` datetime(3) NOT NULL,
  `start_intent_at` datetime(3) DEFAULT NULL,
  `started_at` datetime(3) DEFAULT NULL COMMENT 'Logical start fixed by the start grant',
  `finished_at` datetime(3) DEFAULT NULL,
  `grant_generation` bigint unsigned NOT NULL DEFAULT '0',
  `grant_deadline` datetime(3) DEFAULT NULL,
  `stop_proof_present` tinyint(1) NOT NULL DEFAULT '0',
  `stop_proof_generation` bigint unsigned NOT NULL DEFAULT '0',
  `stop_proof_kind` varchar(32) NOT NULL DEFAULT '',
  `stop_proof_at` datetime(3) DEFAULT NULL,
  `create_time` timestamp(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  `update_time` timestamp(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`occurrence_id`),
  UNIQUE KEY `uk_scheduled_receipt_run` (`run_id`),
  UNIQUE KEY `uk_scheduled_receipt_session` (`session_id`),
  KEY `idx_scheduled_receipt_status` (`status`,`lease_until`,`accepted_at`),
  KEY `idx_scheduled_receipt_task` (`task_id`,`status`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='Authoritative Runtime execution receipts (one per occurrence)';
/*!40101 SET character_set_client = @saved_cs_client */;
/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `scheduled_messages` (
  `id` bigint NOT NULL AUTO_INCREMENT,
  `session_id` char(36) NOT NULL COMMENT 'FK scheduled_sessions.session_id',
  `msg_time` timestamp(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  `agent` varchar(32) NOT NULL,
  `msg_index` int NOT NULL,
  `tool_call_id` varchar(64) DEFAULT NULL COMMENT 'Placeholder anchor joining to scheduled_tool_calls',
  `role` varchar(16) DEFAULT NULL,
  `event_type` varchar(16) NOT NULL DEFAULT 'token',
  `status` varchar(16) DEFAULT NULL COMMENT 'NULL normal; interrupted on truncated cancel/error finals',
  `content` mediumtext NOT NULL,
  `attachments_json` mediumtext,
  `reasoning_content` mediumtext,
  `trace_id` char(36) NOT NULL,
  `client_msg_id` char(64) DEFAULT NULL COMMENT 'Deterministic {trace_id}:{msg_index} idempotency key',
  `run_id` char(64) DEFAULT NULL,
  `agent_instance_id` char(24) DEFAULT NULL,
  `update_time` timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_scheduled_messages_client_msg_id` (`client_msg_id`),
  KEY `idx_scheduled_messages_session_index` (`session_id`,`msg_index`),
  KEY `idx_scheduled_messages_session_time` (`session_id`,`msg_time`),
  FULLTEXT KEY `idx_scheduled_messages_content_ngram` (`content`) /*!50100 WITH PARSER `ngram` */ ,
  CONSTRAINT `fk_scheduled_messages_session` FOREIGN KEY (`session_id`) REFERENCES `scheduled_sessions` (`session_id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='Scheduled-task message finals and structural rows';
/*!40101 SET character_set_client = @saved_cs_client */;
/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `scheduled_messages_deleted` (
  `id` bigint NOT NULL COMMENT 'Original scheduled_messages.id (preserved)',
  `session_id` char(36) NOT NULL,
  `msg_time` timestamp(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  `agent` varchar(32) NOT NULL,
  `msg_index` int NOT NULL,
  `role` varchar(16) DEFAULT NULL,
  `event_type` varchar(16) NOT NULL DEFAULT 'token',
  `content` mediumtext NOT NULL,
  `attachments_json` mediumtext,
  `trace_id` char(36) NOT NULL,
  `update_time` timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `deleted_at` timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `deletion_id` char(36) NOT NULL,
  PRIMARY KEY (`id`),
  KEY `idx_scheduled_messages_deleted_session` (`session_id`),
  KEY `idx_scheduled_messages_deleted_deletion` (`deletion_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='Verbatim archive of deleted scheduled_messages rows';
/*!40101 SET character_set_client = @saved_cs_client */;
/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `scheduled_resource_drafts` (
  `task_id` char(36) NOT NULL,
  `user_id` char(36) NOT NULL,
  `draft_revision` bigint unsigned NOT NULL DEFAULT '0' COMMENT 'CAS fence revision; bumped by every authorized draft mutation',
  `generation` char(64) NOT NULL DEFAULT '' COMMENT 'Opaque generation value used to detect concurrent publication',
  `update_time` timestamp(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  `create_time` timestamp(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`task_id`),
  KEY `idx_scheduled_resource_drafts_owner` (`user_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='Per-task `.cron` draft write fence';
/*!40101 SET character_set_client = @saved_cs_client */;
/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `scheduled_resource_versions` (
  `task_id` char(36) NOT NULL,
  `resource_revision` bigint unsigned NOT NULL,
  `user_id` char(36) NOT NULL,
  `manifest_hash` char(64) NOT NULL COMMENT 'SHA-256 over the sorted manifest entries',
  `file_count` int unsigned NOT NULL,
  `total_bytes` bigint unsigned NOT NULL,
  `manifest_json` mediumtext NOT NULL COMMENT 'Sorted JSON [{path,size,sha256}] of actual copied bytes',
  `request_id` char(64) NOT NULL COMMENT 'Publication idempotency key',
  `create_time` timestamp(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`task_id`,`resource_revision`),
  UNIQUE KEY `uk_scheduled_resource_request` (`task_id`,`request_id`),
  KEY `idx_scheduled_resource_versions_owner` (`user_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='Immutable published task resource versions';
/*!40101 SET character_set_client = @saved_cs_client */;
/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `scheduled_sessions` (
  `session_id` char(36) NOT NULL COMMENT 'UUID primary key, pre-allocated by the Scheduler',
  `user_id` char(36) NOT NULL COMMENT 'Owning user (no FK so history survives account lifecycle)',
  `task_id` char(36) NOT NULL COMMENT 'Owning scheduled task',
  `occurrence_id` char(36) NOT NULL COMMENT 'Materialized occurrence; unique (one session per occurrence)',
  `run_id` char(36) NOT NULL COMMENT 'Stable turn run identity for this occurrence',
  `trace_id` char(36) NOT NULL COMMENT 'request trace that created/last-touched the row',
  `context_compacted` tinyint(1) NOT NULL DEFAULT '0' COMMENT '1 after the first context compaction; never reset',
  `result_viewed` tinyint(1) DEFAULT NULL,
  `update_time` timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  `create_time` timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP,
  PRIMARY KEY (`session_id`),
  UNIQUE KEY `uk_scheduled_sessions_occurrence` (`occurrence_id`),
  UNIQUE KEY `uk_scheduled_sessions_run` (`run_id`),
  KEY `idx_scheduled_sessions_user_update` (`user_id`,`update_time` DESC,`session_id` DESC),
  KEY `idx_scheduled_sessions_user_create` (`user_id`,`create_time` DESC,`session_id` DESC),
  KEY `idx_scheduled_sessions_task_created` (`task_id`,`user_id`,`create_time` DESC,`session_id` DESC),
  KEY `idx_scheduled_sessions_task_updated` (`task_id`,`user_id`,`update_time` DESC,`session_id` DESC)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='Scheduled-task conversation sessions (physically separate from sessions)';
/*!40101 SET character_set_client = @saved_cs_client */;
/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `scheduled_sessions_deleted` (
  `session_id` char(36) NOT NULL,
  `user_id` char(36) NOT NULL,
  `task_id` char(36) NOT NULL,
  `occurrence_id` char(36) NOT NULL,
  `run_id` char(36) NOT NULL,
  `trace_id` char(36) NOT NULL,
  `context_compacted` tinyint(1) NOT NULL DEFAULT '0',
  `result_viewed` tinyint(1) DEFAULT NULL,
  `update_time` timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `create_time` timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `deleted_at` timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `deletion_id` char(36) NOT NULL,
  PRIMARY KEY (`session_id`),
  KEY `idx_scheduled_sessions_deleted_user` (`user_id`),
  KEY `idx_scheduled_sessions_deleted_task` (`task_id`),
  KEY `idx_scheduled_sessions_deleted_deletion` (`deletion_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='Verbatim archive of deleted scheduled_sessions rows';
/*!40101 SET character_set_client = @saved_cs_client */;
/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `scheduled_subagent_instances` (
  `id` bigint NOT NULL AUTO_INCREMENT,
  `session_id` char(36) NOT NULL,
  `agent_instance_id` char(24) NOT NULL,
  `parent_instance_id` char(24) DEFAULT NULL,
  `depth` int unsigned NOT NULL,
  `name` varchar(128) NOT NULL,
  `system_prompt` mediumtext NOT NULL,
  `tools_json` json DEFAULT NULL,
  `latest_run_id` char(64) DEFAULT NULL,
  `create_time` timestamp(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  `update_time` timestamp(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_scheduled_subagent_instances_session_instance` (`session_id`,`agent_instance_id`),
  KEY `idx_scheduled_subagent_instances_session_parent` (`session_id`,`parent_instance_id`),
  CONSTRAINT `fk_scheduled_subagent_instances_session` FOREIGN KEY (`session_id`) REFERENCES `scheduled_sessions` (`session_id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='Scheduled-task dynamic sub-agent instance metadata';
/*!40101 SET character_set_client = @saved_cs_client */;
/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `scheduled_subagent_runs` (
  `id` bigint NOT NULL AUTO_INCREMENT,
  `session_id` char(36) NOT NULL,
  `agent_instance_id` char(24) NOT NULL,
  `run_id` char(64) NOT NULL,
  `previous_run_id` char(64) DEFAULT NULL,
  `run_no` int unsigned NOT NULL DEFAULT '1',
  `parent_instance_id` char(24) DEFAULT NULL,
  `depth` int unsigned NOT NULL,
  `name` varchar(128) NOT NULL,
  `tools_json` json DEFAULT NULL,
  `status` varchar(16) NOT NULL,
  `snapshot_kind` varchar(16) NOT NULL DEFAULT 'delta',
  `resume_eligible` tinyint(1) NOT NULL DEFAULT '1',
  `base_message_count` int unsigned NOT NULL DEFAULT '0',
  `message_count` int unsigned NOT NULL DEFAULT '0',
  `context_message_count` int unsigned NOT NULL DEFAULT '0',
  `context_bytes` int unsigned NOT NULL DEFAULT '0',
  `messages_json` json NOT NULL,
  `started_at` timestamp(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  `finished_at` timestamp(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  `create_time` timestamp(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  `update_time` timestamp(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_scheduled_subagent_runs_session_run` (`session_id`,`run_id`),
  UNIQUE KEY `uk_scheduled_subagent_runs_instance_run_no` (`session_id`,`agent_instance_id`,`run_no`),
  KEY `idx_scheduled_subagent_runs_session_instance_run_no` (`session_id`,`agent_instance_id`,`run_no`),
  CONSTRAINT `fk_scheduled_subagent_runs_session` FOREIGN KEY (`session_id`) REFERENCES `scheduled_sessions` (`session_id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='Scheduled-task per-run sub-agent transcript deltas';
/*!40101 SET character_set_client = @saved_cs_client */;
/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `scheduled_task_runs` (
  `id` bigint NOT NULL AUTO_INCREMENT,
  `occurrence_id` char(36) NOT NULL COMMENT 'UUID occurrence identity',
  `task_id` char(36) NOT NULL,
  `user_id` char(36) NOT NULL COMMENT 'Denormalized owner for scoped history/recovery',
  `revision` bigint unsigned NOT NULL,
  `snapshot_json` mediumtext NOT NULL COMMENT 'Immutable non-secret execution configuration',
  `resource_revision` bigint unsigned NOT NULL DEFAULT '0' COMMENT 'Immutable pinned resource revision for this occurrence',
  `manifest_hash` char(64) NOT NULL DEFAULT '' COMMENT 'SHA-256 manifest digest pinned for this occurrence',
  `scheduled_for` datetime(3) NOT NULL COMMENT 'UTC planned slot',
  `run_id` char(36) NOT NULL COMMENT 'Stable turn Run identity',
  `session_id` char(36) NOT NULL COMMENT 'Reserved new session or existing target',
  `session_mode` varchar(16) NOT NULL COMMENT 'Immutable snapshot session mode: new | existing',
  `session_source` varchar(32) NOT NULL DEFAULT 'scheduled' COMMENT 'scheduled = conversation lives in the scheduled table group; legacy_interactive = pre-split ordinary session',
  `status` varchar(16) NOT NULL COMMENT 'pending|preparing|launching|running|succeeded|error|skipped|cancelled|interrupted',
  `reason` varchar(64) NOT NULL DEFAULT '',
  `claim_token` char(36) NOT NULL DEFAULT '' COMMENT 'Lease/fence token; never a user credential',
  `lease_until` datetime(3) DEFAULT NULL,
  `attempt_count` int unsigned NOT NULL DEFAULT '0' COMMENT 'Persistent safe-not-started attempts',
  `next_attempt_at` datetime(3) DEFAULT NULL,
  `grant_generation` bigint unsigned NOT NULL DEFAULT '0' COMMENT 'Runtime receipt generation bound to the unique start grant; 0 = not granted',
  `grant_started_at` datetime(3) DEFAULT NULL COMMENT 'Logical start time fixed by the grant (authoritative for the Runtime deadline)',
  `grant_deadline` datetime(3) DEFAULT NULL COMMENT 'Fixed execution deadline computed at grant time',
  `runtime_worker_generation` varchar(96) NOT NULL DEFAULT '' COMMENT 'Runtime worker generation bound to the grant for fencing',
  `receipt_generation` bigint unsigned NOT NULL DEFAULT '0' COMMENT 'Runtime execution receipt generation accepted for this occurrence; 0 = not accepted',
  `started_at` datetime(3) DEFAULT NULL COMMENT 'Startup fence crossing time',
  `finished_at` datetime(3) DEFAULT NULL,
  `terminal_receipt_generation` bigint unsigned NOT NULL DEFAULT '0' COMMENT 'Receipt generation whose verified terminal fact projected this occurrence',
  `last_error` text,
  `update_time` timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  `create_time` timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_scheduled_task_occurrence` (`occurrence_id`),
  UNIQUE KEY `uk_scheduled_task_slot` (`task_id`,`scheduled_for`),
  UNIQUE KEY `uk_scheduled_task_run_id` (`run_id`),
  KEY `idx_scheduled_task_due_lease` (`status`,`next_attempt_at`,`lease_until`),
  KEY `idx_scheduled_task_session_status` (`session_id`,`status`),
  KEY `idx_scheduled_task_session_source` (`session_id`,`session_source`),
  KEY `idx_scheduled_task_history` (`task_id`,`user_id`,`scheduled_for` DESC,`id` DESC)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='Durable scheduled occurrences and execution history';
/*!40101 SET character_set_client = @saved_cs_client */;
/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `scheduled_tasks` (
  `task_id` char(36) NOT NULL COMMENT 'UUID task identity',
  `user_id` char(36) NOT NULL COMMENT 'Owner identity; no FK so history survives account lifecycle',
  `name` varchar(255) NOT NULL,
  `prompt` mediumtext NOT NULL,
  `schedule_type` varchar(8) NOT NULL COMMENT 'at | cron',
  `run_at` datetime(3) DEFAULT NULL COMMENT 'UTC one-shot instant',
  `cron_expression` varchar(128) NOT NULL DEFAULT '',
  `timezone` varchar(64) NOT NULL COMMENT 'IANA location',
  `session_mode` varchar(16) NOT NULL DEFAULT 'new' COMMENT 'new | existing',
  `session_id` char(36) DEFAULT NULL COMMENT 'Existing target; NULL for new-per-occurrence',
  `model` varchar(64) NOT NULL DEFAULT '' COMMENT 'Empty = deployment default',
  `reasoning_effort` varchar(16) NOT NULL DEFAULT '' COMMENT 'Empty = deployment default',
  `resource_revision` bigint unsigned NOT NULL DEFAULT '0' COMMENT 'Immutable published resource revision bound to this task; 0 = no resources',
  `manifest_hash` char(64) NOT NULL DEFAULT '' COMMENT 'SHA-256 manifest digest of the bound resource revision',
  `enabled` tinyint(1) NOT NULL DEFAULT '1',
  `next_run_at` datetime(3) DEFAULT NULL COMMENT 'Next unmaterialized UTC slot',
  `revision` bigint unsigned NOT NULL DEFAULT '1',
  `paused_reason` varchar(64) NOT NULL DEFAULT '',
  `execution_hold_occurrence_id` char(36) DEFAULT NULL COMMENT 'Occurrence whose execution may still be running; blocks all later occurrences until a stop proof clears it',
  `blocked_reason` varchar(64) NOT NULL DEFAULT '' COMMENT 'Server-owned read-only reason while execution_hold_occurrence_id is set',
  `deleted_at` datetime(3) DEFAULT NULL COMMENT 'Soft-delete marker',
  `update_time` timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  `create_time` timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP,
  PRIMARY KEY (`task_id`),
  KEY `idx_scheduled_tasks_due` (`deleted_at`,`enabled`,`next_run_at`),
  KEY `idx_scheduled_tasks_owner_history` (`user_id`,`deleted_at`,`create_time` DESC,`task_id` DESC),
  KEY `idx_scheduled_tasks_owner_update_history` (`user_id`,`deleted_at`,`update_time` DESC,`task_id` DESC),
  FULLTEXT KEY `idx_scheduled_tasks_name_prompt_ngram` (`name`,`prompt`) /*!50100 WITH PARSER `ngram` */ 
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='User-owned scheduled agent task definitions';
/*!40101 SET character_set_client = @saved_cs_client */;
/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `scheduled_titles` (
  `session_id` char(36) NOT NULL,
  `title` varchar(128) NOT NULL,
  `trace_id` char(36) NOT NULL,
  `is_manual` tinyint(1) NOT NULL DEFAULT '0',
  `update_time` timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  `create_time` timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP,
  PRIMARY KEY (`session_id`),
  FULLTEXT KEY `idx_scheduled_titles_title_ngram` (`title`) /*!50100 WITH PARSER `ngram` */ ,
  CONSTRAINT `fk_scheduled_titles_session` FOREIGN KEY (`session_id`) REFERENCES `scheduled_sessions` (`session_id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='Scheduled-task session titles';
/*!40101 SET character_set_client = @saved_cs_client */;
/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `scheduled_titles_deleted` (
  `session_id` char(36) NOT NULL,
  `title` varchar(128) NOT NULL,
  `trace_id` char(36) NOT NULL,
  `update_time` timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `create_time` timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `deleted_at` timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `deletion_id` char(36) NOT NULL,
  PRIMARY KEY (`session_id`),
  KEY `idx_scheduled_titles_deleted_deletion` (`deletion_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='Verbatim archive of deleted scheduled_titles rows';
/*!40101 SET character_set_client = @saved_cs_client */;
/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `scheduled_tool_calls` (
  `id` bigint NOT NULL AUTO_INCREMENT,
  `session_id` char(36) NOT NULL,
  `turn_id` char(36) NOT NULL,
  `tool_call_id` varchar(64) NOT NULL,
  `name` varchar(128) NOT NULL,
  `arguments` mediumtext NOT NULL,
  `result` mediumtext,
  `status` varchar(16) NOT NULL DEFAULT 'pending',
  `create_time` timestamp(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  `update_time` timestamp(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_scheduled_tool_calls_session_call` (`session_id`,`tool_call_id`),
  KEY `ix_scheduled_tool_calls_session_turn` (`session_id`,`turn_id`),
  CONSTRAINT `fk_scheduled_tool_calls_session` FOREIGN KEY (`session_id`) REFERENCES `scheduled_sessions` (`session_id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='Scheduled-task canonical tool interactions (call+result paired)';
/*!40101 SET character_set_client = @saved_cs_client */;
/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `scheduled_turn_usage` (
  `id` bigint NOT NULL AUTO_INCREMENT,
  `session_id` char(36) NOT NULL,
  `trace_id` char(36) NOT NULL,
  `user_id` char(36) NOT NULL,
  `usage_json` mediumtext NOT NULL,
  `total_tokens` int NOT NULL,
  `model` varchar(64) DEFAULT NULL,
  `context_tokens` int NOT NULL DEFAULT '0',
  `created_at` timestamp(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  KEY `idx_scheduled_turn_usage_session_time` (`session_id`,`created_at`),
  KEY `idx_scheduled_turn_usage_trace` (`trace_id`),
  CONSTRAINT `fk_scheduled_turn_usage_session` FOREIGN KEY (`session_id`) REFERENCES `scheduled_sessions` (`session_id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='Scheduled-task per-turn token usage';
/*!40101 SET character_set_client = @saved_cs_client */;
/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `sessions` (
  `session_id` char(36) NOT NULL COMMENT 'UUID primary key',
  `user_id` char(36) NOT NULL COMMENT 'Owning user (FK users.user_id)',
  `trace_id` char(36) NOT NULL COMMENT 'request trace that created/last-touched the row',
  `context_compacted` tinyint(1) NOT NULL DEFAULT '0' COMMENT '1 after the first context compaction completed; never reset (stitching gate)',
  `update_time` timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  `create_time` timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `converted_from_scheduled_session_id` char(36) DEFAULT NULL COMMENT 'Scheduled source session for an explicit conversion; NULL for ordinary sessions',
  `last_model` varchar(128) DEFAULT NULL COMMENT 'Raw model request parameter of the most recently started turn; NULL when unspecified',
  `last_reasoning_effort` varchar(16) DEFAULT NULL COMMENT 'Raw reasoning_effort request parameter of the most recently started turn; NULL when unspecified',
  `last_output_format` varchar(8) DEFAULT NULL COMMENT 'Canonical output_format of the most recently started turn; NULL for auto',
  `last_cite_sources` tinyint(1) NOT NULL DEFAULT '0' COMMENT 'Whether the most recently started interactive turn enabled cite_sources',
  PRIMARY KEY (`session_id`),
  UNIQUE KEY `uk_sessions_converted_from_scheduled` (`converted_from_scheduled_session_id`),
  KEY `idx_sessions_user_update` (`user_id`,`update_time` DESC,`session_id` DESC),
  KEY `idx_sessions_user_create` (`user_id`,`create_time` DESC,`session_id` DESC),
  CONSTRAINT `fk_sessions_user` FOREIGN KEY (`user_id`) REFERENCES `users` (`user_id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='blowball chat sessions';
/*!40101 SET character_set_client = @saved_cs_client */;
/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `sessions_deleted` (
  `session_id` char(36) NOT NULL COMMENT 'Original sessions.session_id',
  `user_id` char(36) NOT NULL COMMENT 'Original sessions.user_id',
  `trace_id` char(36) NOT NULL COMMENT 'Original sessions.trace_id',
  `update_time` timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP COMMENT 'Original update_time copied verbatim',
  `create_time` timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP COMMENT 'Original create_time copied verbatim',
  `deleted_at` timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP COMMENT 'When the row was archived',
  `deletion_id` char(36) NOT NULL COMMENT 'UUID grouping all rows from the same delete operation',
  `converted_from_scheduled_session_id` char(36) DEFAULT NULL COMMENT 'Scheduled source session retained for deletion audit; not unique',
  `last_model` varchar(128) DEFAULT NULL COMMENT 'Last started turn raw model selection retained for deletion audit',
  `last_reasoning_effort` varchar(16) DEFAULT NULL COMMENT 'Last started turn raw reasoning_effort selection retained for deletion audit',
  `last_output_format` varchar(8) DEFAULT NULL COMMENT 'Last started turn output_format selection retained for deletion audit',
  `last_cite_sources` tinyint(1) NOT NULL DEFAULT '0' COMMENT 'Last started turn cite_sources selection retained for deletion audit',
  PRIMARY KEY (`session_id`),
  KEY `idx_sessions_deleted_user` (`user_id`),
  KEY `idx_sessions_deleted_deletion` (`deletion_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='Verbatim archive of deleted sessions rows';
/*!40101 SET character_set_client = @saved_cs_client */;
/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `subagent_instances` (
  `id` bigint NOT NULL AUTO_INCREMENT COMMENT 'Surrogate PK',
  `session_id` char(36) NOT NULL COMMENT 'FK sessions.session_id',
  `agent_instance_id` char(24) NOT NULL COMMENT 'Stable dynamic sub-agent instance identity',
  `parent_instance_id` char(24) DEFAULT NULL COMMENT 'Parent dynamic instance; NULL for root dispatch',
  `depth` int unsigned NOT NULL COMMENT 'Tree depth (root dispatch = 1)',
  `name` varchar(128) NOT NULL COMMENT 'Stable dynamic attribution label',
  `system_prompt` mediumtext NOT NULL COMMENT 'Authoritative system prompt for the instance',
  `tools_json` json DEFAULT NULL COMMENT 'Effective tool names after subset narrowing',
  `latest_run_id` char(64) DEFAULT NULL COMMENT 'Linear chain head used by resume',
  `create_time` timestamp(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  `update_time` timestamp(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_subagent_instances_session_instance` (`session_id`,`agent_instance_id`),
  KEY `idx_subagent_instances_session_parent` (`session_id`,`parent_instance_id`),
  CONSTRAINT `fk_subagent_instances_session` FOREIGN KEY (`session_id`) REFERENCES `sessions` (`session_id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='Dynamic sub-agent stable instance metadata';
/*!40101 SET character_set_client = @saved_cs_client */;
/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `subagent_runs` (
  `id` bigint NOT NULL AUTO_INCREMENT COMMENT 'Surrogate PK',
  `session_id` char(36) NOT NULL COMMENT 'FK sessions.session_id',
  `agent_instance_id` char(24) NOT NULL COMMENT 'Stable instance identity, reused across resume',
  `run_id` char(64) NOT NULL,
  `previous_run_id` char(64) DEFAULT NULL COMMENT 'Previous run when this row resumed an instance',
  `run_no` int unsigned NOT NULL DEFAULT '1' COMMENT 'Linear execution number within the instance; starts at 1',
  `parent_instance_id` char(24) DEFAULT NULL COMMENT 'Parent dynamic instance; NULL for root dispatch',
  `depth` int unsigned NOT NULL COMMENT 'Tree depth (root dispatch = 1)',
  `name` varchar(128) NOT NULL COMMENT 'Dynamic attribution label',
  `tools_json` json DEFAULT NULL COMMENT 'Effective tool names after subset narrowing',
  `status` varchar(16) NOT NULL COMMENT 'completed | capped | error',
  `snapshot_kind` varchar(16) NOT NULL DEFAULT 'legacy_full' COMMENT 'legacy_full | delta',
  `resume_eligible` tinyint(1) NOT NULL DEFAULT '1' COMMENT '0 when a snapshot is missing/too large to resume',
  `base_message_count` int unsigned NOT NULL DEFAULT '0' COMMENT 'Non-system messages present before this run started',
  `message_count` int unsigned NOT NULL DEFAULT '0' COMMENT 'Messages in this run delta',
  `context_message_count` int unsigned NOT NULL DEFAULT '0' COMMENT 'Total non-system messages after appending this run',
  `context_bytes` int unsigned NOT NULL DEFAULT '0' COMMENT 'Serialized complete system + stitched-context size',
  `messages_json` json NOT NULL COMMENT 'Full OpenAI-chat []Message snapshot at run end',
  `create_time` timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `update_time` timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  `started_at` timestamp(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) COMMENT 'Dispatch start time',
  `finished_at` timestamp(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) COMMENT 'Terminal run write time',
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_subagent_runs_session_run` (`session_id`,`run_id`),
  UNIQUE KEY `uk_subagent_runs_instance_run_no` (`session_id`,`agent_instance_id`,`run_no`),
  KEY `idx_subagent_runs_session_instance_run_no` (`session_id`,`agent_instance_id`,`run_no`),
  CONSTRAINT `fk_subagent_runs_session` FOREIGN KEY (`session_id`) REFERENCES `sessions` (`session_id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='Dynamic sub-agent instance history snapshots';
/*!40101 SET character_set_client = @saved_cs_client */;
/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `titles` (
  `session_id` char(36) NOT NULL COMMENT 'UUID primary key, FK sessions.session_id',
  `title` varchar(128) NOT NULL COMMENT 'Short human-readable session title',
  `is_manual` tinyint(1) NOT NULL DEFAULT '0' COMMENT 'TRUE when the title was manually set by the user; AI generation skips these rows',
  `trace_id` char(36) NOT NULL COMMENT 'request trace that created/last-touched the row',
  `update_time` timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  `create_time` timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP,
  PRIMARY KEY (`session_id`),
  CONSTRAINT `fk_titles_session` FOREIGN KEY (`session_id`) REFERENCES `sessions` (`session_id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='blowball session display titles';
/*!40101 SET character_set_client = @saved_cs_client */;
/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `titles_deleted` (
  `session_id` char(36) NOT NULL COMMENT 'Original titles.session_id',
  `title` varchar(128) NOT NULL COMMENT 'Short human-readable session title',
  `trace_id` char(36) NOT NULL COMMENT 'Original titles.trace_id',
  `update_time` timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP COMMENT 'Original update_time copied verbatim',
  `create_time` timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP COMMENT 'Original create_time copied verbatim',
  `deleted_at` timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP COMMENT 'When the row was archived',
  `deletion_id` char(36) NOT NULL COMMENT 'UUID grouping all rows from the same delete operation',
  PRIMARY KEY (`session_id`),
  KEY `idx_titles_deleted_deletion` (`deletion_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='Verbatim archive of deleted titles rows';
/*!40101 SET character_set_client = @saved_cs_client */;
/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `tool_calls` (
  `id` bigint NOT NULL AUTO_INCREMENT COMMENT 'Surrogate PK',
  `session_id` char(36) NOT NULL COMMENT 'FK sessions.session_id',
  `turn_id` char(36) NOT NULL COMMENT 'Producing turn identity (messages.trace_id)',
  `tool_call_id` varchar(64) NOT NULL COMMENT 'OpenAI tool_call pairing key',
  `name` varchar(128) NOT NULL COMMENT 'Tool/function name',
  `arguments` mediumtext NOT NULL COMMENT 'Raw JSON arguments',
  `result` mediumtext COMMENT 'Raw result output (NULL until the result arrives)',
  `status` varchar(16) NOT NULL DEFAULT 'pending' COMMENT 'pending | completed',
  `create_time` timestamp(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  `update_time` timestamp(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_tool_calls_session_call` (`session_id`,`tool_call_id`),
  KEY `ix_tool_calls_session_turn` (`session_id`,`turn_id`),
  CONSTRAINT `fk_tool_calls_session` FOREIGN KEY (`session_id`) REFERENCES `sessions` (`session_id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='Canonical tool interaction log (call+result paired)';
/*!40101 SET character_set_client = @saved_cs_client */;
/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `turn_usage` (
  `id` bigint NOT NULL AUTO_INCREMENT COMMENT 'Surrogate PK',
  `session_id` char(36) NOT NULL COMMENT 'FK sessions.session_id (cascades with session deletion)',
  `trace_id` char(36) NOT NULL COMMENT 'Request trace that produced this turn (identifies a single request)',
  `user_id` char(36) NOT NULL COMMENT 'Owning user (denormalized from sessions for cost queries without a join)',
  `usage_json` mediumtext NOT NULL COMMENT 'Full usage object: {total, by_agent, meta} (authoritative shape)',
  `total_tokens` int NOT NULL COMMENT 'Redundant total_tokens from usage_json for fast SUM() aggregation',
  `model` varchar(64) DEFAULT NULL COMMENT 'Model name this turn resolved to (request-selected catalog entry, else the deployment default); NULL on pre-migration rows',
  `context_tokens` int NOT NULL DEFAULT '0' COMMENT 'Last LLM round prompt+completion of the turn (authoritative end-of-turn context size for the turn-start compaction check)',
  `created_at` timestamp(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) COMMENT 'When the turn completed (millisecond precision)',
  PRIMARY KEY (`id`),
  KEY `idx_turn_usage_session_time` (`session_id`,`created_at`),
  KEY `idx_turn_usage_trace` (`trace_id`),
  CONSTRAINT `fk_turn_usage_session` FOREIGN KEY (`session_id`) REFERENCES `sessions` (`session_id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='Per-chat-turn per-agent token usage (turn-cost-tracking)';
/*!40101 SET character_set_client = @saved_cs_client */;
/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `user_llm_credentials` (
  `user_id` varchar(64) NOT NULL COMMENT 'users.user_id (no FK; PK isolation suffices)',
  `api_key` varchar(512) NOT NULL COMMENT 'Plaintext gateway token; replaces openai.api_key for this user',
  `update_time` timestamp(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  `create_time` timestamp(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`user_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='Per-user LLM gateway credentials';
/*!40101 SET character_set_client = @saved_cs_client */;
/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `users` (
  `user_id` char(36) NOT NULL COMMENT 'UUID primary key',
  `username` varchar(64) NOT NULL COMMENT 'Unique login name',
  `password` varchar(255) NOT NULL COMMENT 'bcrypt password hash',
  `status` varchar(16) NOT NULL DEFAULT 'active' COMMENT 'active | disabled',
  `update_time` timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  `create_time` timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP,
  PRIMARY KEY (`user_id`),
  UNIQUE KEY `uk_users_username` (`username`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='blowball user accounts';
/*!40101 SET character_set_client = @saved_cs_client */;
/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `users_deleted` (
  `user_id` char(36) NOT NULL COMMENT 'Original users.user_id',
  `username` varchar(64) NOT NULL COMMENT 'Original users.username (NOT unique here: a username may be reused after deletion)',
  `password` varchar(255) NOT NULL COMMENT 'Original bcrypt password hash',
  `status` varchar(16) NOT NULL DEFAULT 'active' COMMENT 'active | disabled',
  `update_time` timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP COMMENT 'Original update_time copied verbatim',
  `create_time` timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP COMMENT 'Original create_time copied verbatim',
  `deleted_at` timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP COMMENT 'When the row was archived',
  `deletion_id` char(36) NOT NULL COMMENT 'UUID grouping all rows from the same delete operation',
  PRIMARY KEY (`user_id`),
  KEY `idx_users_deleted_deletion` (`deletion_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='Scaffolding archive for a future user-deletion capability; not written by this change';
/*!40101 SET character_set_client = @saved_cs_client */;
/*!40103 SET TIME_ZONE=@OLD_TIME_ZONE */;

/*!40101 SET SQL_MODE=@OLD_SQL_MODE */;
/*!40014 SET FOREIGN_KEY_CHECKS=@OLD_FOREIGN_KEY_CHECKS */;
/*!40014 SET UNIQUE_CHECKS=@OLD_UNIQUE_CHECKS */;
/*!40111 SET SQL_NOTES=@OLD_SQL_NOTES */;

