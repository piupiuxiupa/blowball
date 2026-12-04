# Repository Guidelines

## Project Structure & Module Organization

Blowball is a Go backend for a multi-agent chat workspace, organized as a single-module monorepo: the service binaries live under `services/` (`apiserver` → blowball-api, `agent` → blowball-agent, `scheduler` → blowball-scheduler, `officevers` → the office file version service), each with its own `cmd/` entry, private `internal/`, exported assembly package, and per-service config file; there is no development monolith (split-service-configs removed `cmd/blowball` and `--role`; the binaries run bare, `blowball-api -f cfg`, and `seed` is a `blowball-api` subcommand). Shared bootstrap lives in `pkg/boot`; reusable cross-service logic lives under `pkg/`. Major backend layers include `pkg/agent` (orchestration and OpenAI integration), `pkg/turn` (transport-independent full-turn execution shared by HTTP, queue continuation, and scheduled tasks), `services/scheduler/` (the standalone Scheduler binary: task CRUD, materialization, claims, start authorization, reconciliation), `pkg/scheduledruntime/` (the agent-service execution Runtime: receipts, start grants, watchdog, terminal facts), `pkg/resource/` (the `.cron` draft/publication/guard service), `pkg/rpcx/` (shared gRPC error codes, mTLS and service-identity middleware), `pkg/schedule` (pure at/cron rules), `pkg/modelselect` (neutral model-catalog resolution), `handler` (Gin routes), `service` (business logic), `model`, `store` (MySQL, Redis, and filesystem persistence), `middleware`, `config`, `run`, `stream`, and `tool`. Internal gRPC contracts live in `api/proto/` with generated code in `api/gen/go/` (regenerate with `make proto`). Cross-cutting helpers belong in focused `pkg/` packages. HTTP contracts are documented in `api/openapi.yaml`; SQL migrations use sequential names in `migrations/`. Unit tests are colocated with packages, while end-to-end scenarios live in `test/integration/`. Deployment material is under `deploy/` and `scripts/`; scheduled-task rollout/rollback is documented in `docs/scheduled-tasks.md`.

OpenSpec change proposals live under `openspec/changes/`. Keep each change's proposal, design, delta specs, and task list synchronized with the implemented behavior; update `api/openapi.yaml` when implementation work introduces or changes a client-visible HTTP contract.

Configuration source selection lives in `pkg/configsource`: local files by default, or one Nacos startup fetch when `BLOWBALL_NACOS_ENABLED=true`. API/Agent boot and API seed share `boot.LoadConfig`; Scheduler uses the same source with its private byte parser. Preserve role validation and `${ENV_VAR}` semantics for either source. Never add listeners, snapshots, merges, automatic local fallback or SDK types to business config packages; keep errors/logs free of credentials and YAML values. `officevers` and configuration-free `seed --dry-run` are outside this path. The root `go.mod` explicitly replaces Nacos SDK v2.3.6 with `third_party/nacos-sdk-go` for synchronized shutdown/late-reconnect cleanup; preserve that patch and its regression tests when updating the SDK. Rollout/rollback and coordinated API/Agent shared-field restarts are documented in `docs/nacos-config.md`.

## Runtime Context Conventions

Keep durable canonical history (MySQL and `msgs:{session_id}`) separate from the active model transcript. Root `<current_status>` and root/SubAgent `<tool_budget>` messages are cache-only synthetic user messages: they never enter MySQL, SubAgent transcripts, SSE, titles, or real user ordinals. The root status log lives in `runtime_status:{session_id}` (with its id registry), is immutable and append-only, and replays only when every after-user/after-tool anchor is valid. Legacy before-user entries invalidate the whole log and start a fresh cache epoch, as do Redis misses and other invalid anchors; successful compaction clears old status and builds a fresh status on the new projection, while a stable `ContextCompacted` checkpoint does not clear or reset status. Replayed messages carry the real `RuntimeStatusSeq`; continue from the log's maximum sequence, never from its entry count. Candidate planning reserves one conservative fresh status, including any concrete artifact-preference block, in `RequestOverheadTokens` before accepting retained tail. Cache failures degrade with WARN logs and never fail a turn.

`max_rounds` counts outer tool-calling rounds, not individual tool invocations. Parallel calls in one response consume one round; retries and length continuations do not increment it. Append one new countdown after each complete tool-result group without mutating older status. `current_status` follows the real current user message, whose persisted/title/memory content remains the unmodified request text. Context-remaining values are conservative estimates that include system prompt, tools, existing status, the new status itself, and any concrete artifact-preference block.

Interactive root Confucius synthesizes root-only `clarification` and `suggest_follow_ups` outside the registry and independently of configured tool names; sub-agents and scheduled turns never receive them. Clarification requires an exclusive assistant tool round, emits canonical question/options between its ordinary tool_call and normalized tool_result, then terminates successfully without another LLM request. Its only additive done marker is top-level `done.meta.awaiting_clarification=true`; the session claim is released and the next option/custom answer is an ordinary user message. Valid follow-up calls overwrite the current turn's list, with one `follow_ups` event after successful final tokens and before agent_end/done; clarification, errors, cancellation, and abnormal endings suppress it. Both interaction events resume through the run event stream but never create extra MySQL/LLM messages — durable history uses their existing normalized `tool_calls` pairs.

Compaction Tool Activity keeps the parent `mcp_call` count and nested per-`(server, tool)` call/success/error counts. Merge nested activity deterministically without double-counting children in top-level totals. Legacy or malformed calls stay in an unattributed residual; never invent old server/tool details or drop high-cardinality pairs with a Top-N cap.

The api-only session context-usage endpoint reads exactly the newest MySQL `turn_usage` row by id, never Redis or the current model catalog. Done usage and `usage_json` share the turn's positive `max_context_tokens`/`input_budget_tokens` metadata; `context_tokens` remains the last-round provider prompt+completion, not cumulative cost. Incomplete latest rows return `available:false` without older-row fallback; available snapshots always serialize `remaining_tokens`, including zero.

The message request's `output_format` is a conditional current-turn preference (`auto|html|docx|pptx|pdf|xlsx|md`; empty/omitted = auto), never a document-generation trigger or session default. Validate before queue writes/attachment claims, snapshot the semantic value in the queue, and pass it through turn-scoped context to root `Confucius`. The real model user message remains raw; the following latest `current_status` carries the controlled preference block. Only that latest block is active; no block means auto even if older replayed statuses contain concrete choices. Canonical storage, history, titles, and memory use raw `content`; compaction preserves the turn preference in the rebuilt latest status and reserves its tokens. Auto has no fixed HTML default.

For concrete formats, a natural successful root turn runs the artifact service's side-effect-free `Inspect` before finalization. A valid case-insensitive target extension passes; declared but invalid/wrong links mismatch directly; completely undeclared output gets one 128-token, 30s, no-tools `needs_artifact` classification. Intent/validator failure is WARN + fail-open with top-level `done.meta.artifact_validation_skipped=true`. One mismatch emits `agent_error{error_code:artifact_format_mismatch,retry:true}` and appends one hidden synthetic correction without resetting round/context/retry/cancellation budgets; another mismatch is terminal and sets `done.meta.usage.error`. FinalizeTurn runs once after the final decision, including actual valid artifacts on terminal failure. The hidden correction creates no MySQL user row; the recoverable error row uses existing `messages.status=artifact_format_retry`, and incremental/terminal persistence keeps the draft, tool pairs, and corrected reply in distinct rounds.

`GET /api/v1/sessions/search` is api-only, owner-scoped ngram FULLTEXT search over live ordinary user/root-Confucius body rows. It returns one latest representative match per session with a rune-safe plain-text snippet (maximum 240 runes), stable `(update_time, session_id)` keyset pagination, an always-present empty final `next_cursor`, and no exact count. Validate q/limit/cursor before storage, keep the fixed five-second deadline, and never use `%LIKE%`, Redis, scheduled/deleted tables or per-session N+1 reads.

## Build, Test, and Development Commands

```bash
docker compose -f deploy/compose/mysql-redis.yaml up -d   # Start MySQL and Redis; initializes migrations on a fresh volume
cp services/apiserver/config.example.yaml config.yaml     # api service config (per-service files)
cp services/agent/config.example.yaml agent-config.yaml   # agent config (share mysql/redis/jwt/any_output_schema; models live in MySQL)
make build-all             # Build blowball-api, blowball-agent, blowball-scheduler (bare-run CLIs, no serve subcommand)
make run-api               # Run the api service
make run-agent             # Run the agent service
make test                  # Run all Go tests with race detection
make lint                  # Run go vet ./...
go test ./pkg/agent/ -run TestName
go test ./test/integration/...
```

For existing databases, apply new SQL migrations manually; the Docker initdb mount only runs on first initialization. Session content search requires manual 036 application and a real-MySQL 8.0 `EXPLAIN ANALYZE` performance gate before rollout; see `docs/session-content-search.md`.

## Coding Style & Naming Conventions

Use Go 1.26 idioms and standard `gofmt` formatting (tabs, lowercase package/file names). Prefer small, layer-appropriate interfaces and keep HTTP parsing out of services and stores. Name source files `lower_snake.go`, tests `*_test.go`, and migrations `NNN_description.sql`. Keep public identifiers documented when their purpose is not obvious.

## Testing Guidelines

Tests use Go's `testing` package, with Testify and lightweight fakes available. Add focused tests beside the package for bug fixes and new behavior; use `test/integration/` when handler, service, orchestration, and persistence behavior must be exercised together. `make test` must pass before submitting.

Unless absolutely necessary, do not test after writing only part of the code. Instead, write all the code first, and only then run the tests.

## Commit & Pull Request Guidelines

History follows Conventional Commits with imperative, lowercase subjects, for example `feat(agent): ...`, `fix(handler): ...`, or `test(llmraw): ...`. Keep commits scoped to one concern. Pull requests should explain the change and rationale, list tests run, call out API/schema/config migrations, and link related issues. Include logs or screenshots when runtime behavior changes.

Commit immediately after finishing each feature (or self-contained piece of one). Do not leave completed work uncommitted in the working tree; run the relevant tests first, then create a scoped Conventional Commit for the change. Never commit build artifacts such as the `bin/` output of `make build`; commits should contain only source, tests, docs, and config examples.

## Security & Configuration

Never commit `config.yaml`, credentials, runtime data, logs, or build artifacts (e.g. `bin/`). Keep secret examples in the per-service `services/*/config.example.yaml` files and use `${ENV_VAR}` expansion. Duplicated fields (mysql/redis/jwt/openai.any_output_schema) must stay identical across the two service configs; model entries/defaults/title model live only in MySQL `model_catalog_entries`/`model_catalog_settings`. Each catalog entry has a stable `name` (client selection value and provider model ID) and a non-empty `display` label; `display` is presentation-only and must never become a request/task/history reference or LLM wire value. The shared schema flag must match the Agent's actual root/SubAgent `output_schema`; keep schema bodies agent-only. Preserve JWT checks and per-user workspace path scoping when changing handlers or tools.
