# Phase 1 dialect seam audit

Migration period: MySQL remains the default backend and keeps its SQL text
where behaviour must not change. The audit below records every dialect
difference point touched by tasks 4.1–4.8.

## Upsert / insert-ignore conflict columns (task 4.5)

The store keeps one SQL source and asks `pkg/store/dialect` for the conflict
clause. MySQL returns the original `ON DUPLICATE KEY UPDATE` / `INSERT IGNORE`
text; PostgreSQL will use `ON CONFLICT (...) DO UPDATE/DO NOTHING`.

| Site | Table | Conflict columns | MySQL clause | PostgreSQL clause |
| --- | --- | --- | --- | --- |
| `attachment.RestoreStagedAttachment` | `attachments` | `id` (PK) | `ON DUPLICATE KEY UPDATE id = VALUES(id)` | `ON CONFLICT (id) DO NOTHING` |
| `message.appendMessageSQL` (`AppendMessage`) | `messages` / `scheduled_messages` | `client_msg_id` (unique, NULL allowed) | `INSERT IGNORE` | `ON CONFLICT (client_msg_id) DO NOTHING` |
| `message.appendMessages` (per-row since 4.7) | `messages` / `scheduled_messages` | `client_msg_id` | `INSERT IGNORE` | `ON CONFLICT (client_msg_id) DO NOTHING` |
| `resource.EnsureResourceDraft` | `scheduled_resource_drafts` | `task_id` (PK) | `ON DUPLICATE KEY UPDATE task_id = task_id` | `ON CONFLICT (task_id) DO NOTHING` |
| `session.CreateScheduledSession` | `scheduled_sessions` | any unique: `session_id` PK, `uk_scheduled_sessions_occurrence`, `uk_scheduled_sessions_run` | `ON DUPLICATE KEY UPDATE session_id = session_id` | `ON CONFLICT DO NOTHING` (multi-unique idempotency) |
| `scheduled_receipt.AcceptScheduledExecution` session insert | `scheduled_sessions` | same three unique keys as above | `ON DUPLICATE KEY UPDATE session_id = session_id` | `ON CONFLICT DO NOTHING` |
| `subagent_run.upsertSubAgentRunSQL` | `subagent_runs` / `scheduled_subagent_runs` | `(session_id, run_id)` (`uk_subagent_runs_session_run` / `uk_scheduled_subagent_runs_session_run`) | `ON DUPLICATE KEY UPDATE <all delta columns>` | `ON CONFLICT (session_id, run_id) DO UPDATE SET ... EXCLUDED.*` |
| `title.upsertTitleSQL` | `titles` / `scheduled_titles` | `session_id` (PK) | `ON DUPLICATE KEY UPDATE title/trace_id CASE` | `ON CONFLICT (session_id) DO UPDATE SET ...` |
| `title.upsertTitleManualSQL` | `titles` / `scheduled_titles` | `session_id` (PK) | `ON DUPLICATE KEY UPDATE title/trace_id/is_manual` | `ON CONFLICT (session_id) DO UPDATE SET ...` |
| `tool_call.insertToolCallsSQL` | `tool_calls` / `scheduled_tool_calls` | `(session_id, tool_call_id)` (`uk_tool_calls_session_call` / `uk_scheduled_tool_calls_session_call`) | `INSERT IGNORE` | `ON CONFLICT (session_id, tool_call_id) DO NOTHING` |
| `user_llm_credential.UpsertUserLLMCredential` | `user_llm_credentials` | `user_id` (PK) | `ON DUPLICATE KEY UPDATE api_key = VALUES(api_key)` | `ON CONFLICT (user_id) DO UPDATE SET api_key = EXCLUDED.api_key` |
| `materialize.MaterializeTasks` run insert | `scheduled_task_runs` | `(task_id, scheduled_for)` (`uk_scheduled_task_slot`) | `ON DUPLICATE KEY UPDATE occurrence_id = occurrence_id` | `ON CONFLICT (task_id, scheduled_for) DO NOTHING` |

## `LastInsertId` sites (task 4.5 / 4.7)

Original sites (4) all now go through the handle's `InsertIDContext` /
`NamedInsertIDContext`: MySQL uses `ExecContext` + `LastInsertId`; PostgreSQL
uses `RETURNING id` (with `sql.ErrNoRows` mapped to `(0, nil)` for ignored
conflict inserts).

- `message.AppendMessage` (named insert).
- `message.appendMessages` — rewritten in 4.7 to insert each message and take
  its id individually; the old `firstID + affected` arithmetic is gone.
- `conversion_store.copyConversionMessages` (per copied message).
- `conversion_store.copyConversionCompactions` (named insert).

## JSON function sites (task 4.5)

Original 6 JSON function references across 5 SQL sites:

- `subagent_run.go`: three `COALESCE(tools_json, JSON_ARRAY())` projections →
  `dialect.EmptyJSONArray()` (`JSON_ARRAY()` MySQL, `'[]'::jsonb` PostgreSQL).
- `message.go.subagentPlaceholderFilter`: `JSON_VALID(messages.content)` →
  `dialect.JSONValid`; `JSON_UNQUOTE(JSON_EXTRACT(messages.content,
  '$.tool_call_id'))` → `dialect.JSONExtractText` (MySQL keeps the same text;
  PostgreSQL uses a guarded `jsonb ->> 'tool_call_id'` expression).

## `RowsAffected` audit (task 4.6)

MySQL reports *changed* rows; PostgreSQL reports *matched* rows. All 26
original sites were reviewed:

| # | Original site | Use | Depends on changed-row semantics? | Handling |
| --- | --- | --- | --- | --- |
| 1 | `attachment.go:174` ClaimAttachment | `UPDATE ... WHERE session_id IS NULL` sets non-NULL | No (transition always changes) | unchanged |
| 2 | `attachment.go:337` DeleteStagedAttachment | `DELETE` | No (DELETE count identical) | unchanged |
| 3 | `message.go:131` appendMessages | batch insert count / ID arithmetic | Yes (also ID contiguity) | removed by per-row insert + per-row ID (4.7) |
| 4 | `resource.go:51` BumpResourceDraft | `draft_revision = draft_revision + 1` | No (always changes) | unchanged |
| 5 | `resource.go:143` DeleteResourceVersion | `DELETE` | No | unchanged |
| 6 | `scheduled_receipt.go:223` ClaimScheduledReceipt CAS | status/generation transition | No (status or generation changes) | unchanged |
| 7 | `scheduled_receipt.go:255` RenewScheduledReceiptLease | extend lease | **Yes** (same `lease_until` can be matched but unchanged) | fallback existence check when affected=0 |
| 8 | `scheduled_receipt.go:270` MarkScheduledReceiptStartIntent | preparing → start_intent | No | unchanged |
| 9 | `scheduled_receipt.go:343` CancelScheduledReceiptBeforeStart | accepted/preparing → cancelled | No | unchanged |
| 10 | `scheduled_receipt.go:358` ReleaseScheduledReceiptOnShutdown | preparing/accepted → accepted | **Yes** (already-accepted no-worker row is matched-but-unchanged) | fallback existence check when affected=0 |
| 11 | `scheduled_receipt.go:377` FinishScheduledReceiptStartRejected | start_intent → terminal | No | unchanged |
| 12 | `scheduled_receipt.go:392` MarkScheduledReceiptRunning | start_intent → running | No | unchanged |
| 13 | `scheduled_receipt.go:410` FinishScheduledReceipt | nonterminal → terminal, stop_proof 0→1 | No | unchanged |
| 14 | `scheduled_receipt.go:428` FinishScheduledReceiptBeforeStart | accepted/preparing → terminal, stop_proof 0→1 | No | unchanged |
| 15 | `scheduled_receipt.go:442` MarkScheduledReceiptUncertain | start_intent/running → uncertain | No | unchanged |
| 16 | `scheduled_receipt.go:458` RecordScheduledStopProof | uncertain → interrupted, stop_proof 0→1 | No | unchanged |
| 17 | `scheduler/claims.go:51` ClaimRun | attempt_count+1 / status → preparing | No | unchanged |
| 18 | `scheduler/claims.go:75` MarkLaunching | preparing → launching | No | unchanged |
| 19 | `scheduler/claims.go:99` ScheduleRetry | preparing/launching → pending | No | unchanged |
| 20 | `scheduler/claims.go:114` RequeueRun | pending/preparing/launching → pending | **Yes** (already-pending same values) | fallback existence check when affected=0 |
| 21 | `scheduler/claims.go:176` FinishExhausted | nonterminal → terminal | No | unchanged |
| 22 | `scheduler/claims.go:192` FinishBeforeStart | preparing/launching → terminal | No | unchanged |
| 23 | `scheduler/claims.go:207` FinishOccurrence | nonterminal → terminal | No | unchanged |
| 24 | `scheduler/claims.go:288` ClearHold | hold non-NULL → NULL | No | unchanged |
| 25 | `scheduler/store.go:224` UpdateTask | revision+1 | No (always changes) | unchanged |
| 26 | `scheduler/store.go:269` DeleteTask | deleted_at NULL → now, revision+1 | No | unchanged |

## Transaction isolation audit (task 4.8)

Original `BeginTxx` sites: 16 with `nil` options (MySQL server default
REPEATABLE READ) plus 1 explicit read-only `LevelRepeatableRead`
(`model_catalog.LoadModelCatalog`). PostgreSQL runs the 16 at its default READ
COMMITTED; every locking read (`FOR UPDATE`) reads the latest committed row and
the named locks / unique constraints remain the mutual-exclusion arbiters.

| Site | Form | Locking reads / mutual exclusion | Conclusion |
| --- | --- | --- | --- |
| `attachment.go:186` UnclaimAttachment | nil tx inside named lock | `SELECT ... FOR UPDATE`, staged count, update | Locking read + per-user named lock; safe at READ COMMITTED |
| `attachment.go:245` InsertStagedAttachment | nil tx inside named lock | staged count then insert | Per-user named lock serializes count+insert; READ COMMITTED sees committed count; safe |
| `conversion_store.go:90` ConvertScheduledSession | nil tx | source `FOR UPDATE`, non-locking mapping probe (avoids MySQL gap lock), unique `uk_sessions_converted_from_scheduled` | Row lock + unique constraint; PG has no gap locks; conflict handled by unique violation; safe |
| `conversion_store.go:162` resolveConversionCommitOutcome | nil tx | target `FOR UPDATE`, mapping read, rollback-only | Locking read waits out commit; safe |
| `model_catalog.go:66` LoadModelCatalog | explicit `LevelRepeatableRead, ReadOnly` | settings + entries snapshot | Preserved; read-only snapshot consistency retained on PG |
| `scheduled_receipt.go:35` AcceptScheduledExecution | nil tx | session insert then `FOR UPDATE`; receipt probe/insert `FOR UPDATE` | Row locks + unique keys; safe at READ COMMITTED |
| `scheduled_receipt.go:181` ClaimScheduledReceipt | nil tx inside named lock | receipt `FOR UPDATE`, active-count read, CAS update | Named lock serializes admission; locking read sees latest; safe (PG READ COMMITTED avoids stale consistent-read snapshot) |
| `scheduled_receipt.go:283` ReleaseScheduledReceiptForRetry | nil tx | receipt `FOR UPDATE`, update | Row lock; safe |
| `session.go:347` DeleteSession | nil tx | archive inserts + DELETE (FK cascade) | Atomic archive+purge; no read-modify-write race beyond row delete |
| `session.go:392` deleteScheduledSession | nil tx | archive inserts + DELETE | Same as DeleteSession |
| `subagent_run.go:197` AppendSubAgentRun | nil tx | instance `FOR UPDATE`, predecessor/run identity `FOR UPDATE`, upsert | Row locks serialize chain; safe |
| `tool_call.go:52` AppendFinalBatch | nil tx | message + tool-call inserts only | Atomic batch; safe |
| `scheduler/authorize.go:29` AuthorizeStart | nil tx | task `FOR UPDATE` then run `FOR UPDATE`, grant update | Fixed lock order task→occurrence; locking reads latest; safe |
| `scheduler/claims.go:256` SetHold | nil tx | task hold `FOR UPDATE`, update | Row lock; safe |
| `scheduler/materialize.go:27` MaterializeTasks | nil tx | due tasks `FOR UPDATE SKIP LOCKED`, task update, run insert `ON CONFLICT` | Row locks + `uk_scheduled_task_slot`; safe on PG |
| `scheduler/store.go:197` UpdateTask | nil tx | revision-CAS UPDATE, conditional read, cancel unstarted | UPDATE row lock + revision CAS (revision always changes); safe |
| `scheduler/store.go:257` DeleteTask | nil tx | soft-delete UPDATE, cancel unstarted | UPDATE row lock; safe |

Test verification for this phase:

```text
MYSQL_TEST_DSN=... go test -race ./pkg/store/mysql ./services/scheduler/internal/store ./services/apiserver ./pkg/boot ./test/integration
```

`multiStatements=true` is required for the test DSN because two test fixtures
send multiple `CREATE TABLE` statements in one ExecContext call.