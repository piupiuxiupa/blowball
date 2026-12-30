# Scheduled agent tasks (standalone Scheduler)

Blowball supports persistent user-owned one-shot (`at`) and standard five-field
`cron` tasks. As of **extract-scheduler-service** the scheduling runtime is no
longer embedded in the main service:

```
API (api/all) ──gRPC(mTLS)──> Scheduler <──gRPC(mTLS)── Agent runtime (agent/all)
    │                           │                          │
    │ task resources,           │ scheduled_tasks,         │ scheduled_* sessions,
    │ task sessions,            │ scheduled_task_runs      │ execution receipts
    │ execution receipts        │                          │
    └──────────── shared MySQL / shared workspace ─────────┘
```

* **Scheduler** owns `scheduled_tasks`, `scheduled_task_runs`, time-rule
  materialization, claims, start authorization and the scheduling projection.
  It never constructs an Agent, loads an LLM key or mounts a user workspace.
* **Main service** owns task sessions (`scheduled_sessions` + child tables),
  `.cron` resource versions and the authoritative execution receipts. The API
  role serves task/resource/session management; the agent role accepts and runs
  scheduled executions through the same turn engine as interactive chat.
* **`all` never embeds a scheduler.** `scheduled_tasks.enabled: true` now fails
  config load with a migration error.

## Deploy or upgrade

Existing databases must apply migrations manually; the Docker initdb mount only
runs on a fresh volume. A brand-new empty database can instead run the one-shot
bootstrap snapshot for its backend (`migrations/bootstrap/mysql.sql` or
`migrations/bootstrap/postgres.sql`, see
[postgres-backend.md](postgres-backend.md)); the numbered commands below are the
incremental upgrade path for existing databases.

1. **Apply the migrations first** (026–029, 031, 032, 034 and 035):

   ```bash
   for f in migrations/mysql/026_scheduled_agent_tasks.sql \
            migrations/mysql/027_scheduled_service_fields.sql \
            migrations/mysql/028_scheduled_session_store.sql \
            migrations/mysql/029_scheduled_execution_control.sql \
            migrations/mysql/031_scheduled_subagent_run_timestamps.sql \
            migrations/mysql/032_scheduled_session_conversion.sql \
            migrations/mysql/034_conversion_attachment_archive.sql \
            migrations/mysql/035_time_filtered_list_pagination.sql; do
     mysql -h 127.0.0.1 -u blowball -p blowball < "$f"
   done
   # PostgreSQL：040 基线包含 026–040 的最终形态，按轨道应用全部 PG 迁移
   for f in migrations/postgres/*.sql; do
     psql -h 127.0.0.1 -U postgres -d blowball -v ON_ERROR_STOP=1 -f "$f"
   done
   ```

   027 marks every pre-existing occurrence `session_source=legacy_interactive`
   and pauses `session.mode=existing` tasks with
   `SESSION_POLICY_MIGRATION_REQUIRED`. It does not move or copy any ordinary
   session data.

   031 adds the missing scheduled sub-agent run `create_time` and `update_time`
   columns with the same millisecond precision, defaults, and automatic update
   behavior as ordinary sub-agent runs. Existing rows are backfilled from
   `started_at` and `finished_at`; those original fields and the transcript are
   unchanged.

   032 adds the nullable scheduled-source mapping on ordinary live/archived
   sessions. Only live `sessions` has a unique index, so ordinary NULL rows are
   unrestricted and deleting a converted copy releases its mapping. Existing
   rows remain NULL. Apply it before deploying either API or Agent binaries that
   contain this change (the shared session read includes the new column). Older
   binaries tolerate the additive column, so no simultaneous role restart or
   destructive migration is needed.

   034 changes the `attachments_deleted` primary key to `(id, deletion_id)`, so
   successive converted copies can reuse attachment IDs without colliding in the
   archive. **Existing databases must apply it before deploying this change.**
   Otherwise, deleting a second converted copy with attachments fails with MySQL
   1062 and rolls back. Docker initdb does not apply it to an existing volume.

   035 replaces shorter history indexes and adds the matching create/update
   indexes used by filtered, paginated lists. It changes no row data. Existing
   databases must apply it manually; evaluate online DDL duration and replication
   delay before opening the new query traffic.

   Scheduled content search adds `migrations/mysql/042_scheduled_content_search.sql`
   (MySQL ngram FULLTEXT indexes on `scheduled_tasks`, `scheduled_titles`,
   `scheduled_messages`; PostgreSQL search projections, triggers, backfill and
   BM25 indexes under `migrations/postgres/042_scheduled_content_search.sql`).
   Apply it after the migrations above and before deploying binaries that serve
   the search routes. See
   [scheduled-content-search.md](scheduled-content-search.md) for apply order,
   verification queries, performance gate and rollback.

   Task-session final-result viewed tracking adds
   `migrations/mysql/043_scheduled_session_result_viewed.sql` (nullable `result_viewed`
   on `scheduled_sessions` and `scheduled_sessions_deleted`; PostgreSQL equivalent
   under `migrations/postgres/043_scheduled_session_result_viewed.sql`). Existing
   rows stay `NULL`; do not backfill them. Apply it before deploying API/Agent
   binaries that read or write the column (older binaries tolerate the additive
   column), then deploy the new API/Agent binaries before clients start calling
   the acknowledgement endpoint. Older Runtime binaries keep writing succeeded
   receipts without marking a session, so plan an enablement boundary if needed:
   let executions finishing under the old Runtime settle first.

   Databases already upgraded through 030 must apply **031 once**, rather than
   editing or rerunning 028 (its `CREATE TABLE IF NOT EXISTS` cannot upgrade an
   existing table). Pause scheduled execution and let active executions settle
   before applying the ALTER and backfill:

   ```bash
   mysql -h 127.0.0.1 -u blowball -p blowball < migrations/mysql/031_scheduled_subagent_run_timestamps.sql
   # PostgreSQL 轨道以 040 基线起步，已包含 031 的 create_time/update_time 列
   psql -h 127.0.0.1 -U postgres -d blowball -v ON_ERROR_STOP=1 -f migrations/postgres/040_baseline.sql
   ```

2. **Stop the old embedded scheduler** (`scheduled_tasks.enabled: true` on the
   previous binary) and let its non-terminal occurrences settle. Then apply the
   data-only quiesce:

   ```bash
   mysql -h 127.0.0.1 -u blowball -p blowball < migrations/mysql/030_legacy_scheduled_quiesce.sql
   # PostgreSQL 是新库轨道，没有 embedded-scheduler 遗留数据需要 quiesce；新库直接应用 040/041
   psql -h 127.0.0.1 -U postgres -d blowball -v ON_ERROR_STOP=1 -f migrations/postgres/040_baseline.sql
   ```

   030 cancels unstarted legacy occurrences, marks started/unknown ones
   `interrupted`/`RESULT_UNKNOWN`, and gives their tasks a persistent
   `execution_hold_occurrence_id`. The hold blocks later occurrences until an
   operator supplies a stop proof; nothing is replayed.

3. **Deploy the main service** with `internal_rpc` enabled (both service
   configs carry the block: `services/apiserver/config.example.yaml` and
   `services/agent/config.example.yaml`). The service starts even when the Scheduler is
   offline; task HTTP endpoints then return 503, the scheduled-task agent tools
   are not registered, and `.cron` resource writes fail closed. Ordinary chat,
   sessions and workspace behavior are unaffected.

4. **Deploy the Scheduler** (`make build-scheduler` →
   `bin/blowball-scheduler -f services/scheduler/config.yaml -d /var/lib/blowball`) with
   execution **off** (`scheduler.execution_enabled: false`). Task management and
   history work; no materialization/submission happens.

5. **Validate** with a disabled test task, a resource publication, a manual
   trigger (enable a future `at`), history reads, cancellation, a restart and
   the rollback drill. Then set `scheduler.execution_enabled: true`.

6. **Legacy `existing` tasks** are paused. The owner must submit an update
   (which always migrates the task to one dedicated session per occurrence);
   its historical ordinary conversation is untouched and remains readable.

### Time-filtered list upgrade (035)

For this specific upgrade, deploy in dependency order; do not mix the new API
with an old Scheduler:

1. Apply `migrations/mysql/035_time_filtered_list_pagination.sql` and verify the
   expected indexes with the representative `EXPLAIN ANALYZE` query matrix.
2. Deploy Scheduler first. Old API callers keep the same default list behavior;
   old clients ignore the new response `count` field.
3. Deploy API, then the frontend generated from the updated `api/openapi.yaml`.
   The ordinary session list is intentionally **BREAKING**: no query parameters
   now means the first 20 entries, so the frontend pager must ship with it.

Rollback in reverse: frontend/API first, then Scheduler. The 035 indexes may
stay in place safely. If an index-level rollback is ever required, perform it as
a separate database operation only after new-query traffic has stopped.

## Configuration

API/Agent/Scheduler may optionally fetch their complete YAML from Nacos at
startup; local `-f` remains the default. See [nacos-config.md](nacos-config.md) for
environment bootstrap and explicit rollback. Publishing does not update running
processes: restart after changes, with no listener, snapshot or automatic local
fallback. Coordinate API/Agent shared fields and restarts; `officevers` is not
part of this configuration source.

Main service (`config.yaml`):

```yaml
internal_rpc:
  enabled: true
  security_mode: mtls
  listen: ":9092"
  timeout: 5s
  tls: {cert_file: /etc/blowball/tls/main.crt, key_file: ..., ca_file: ...}
  scheduler_endpoint: "scheduler.internal:9091"
  scheduler_tls: {cert_file: ..., key_file: ..., ca_file: ..., server_name: blowball-scheduler}

scheduled_runtime:        # per-instance admission guard, not a CPU/memory quota
  poll_interval: 5s
  lease_duration: 30s
  max_concurrent: 4
  max_prepare_attempts: 3
  scan_batch: 50

scheduled_resources:      # `.cron` publication + pinned-context bounds
  max_files: 1000
  max_total_bytes: 104857600
  max_file_bytes: 104857600
  max_context_files: 100
  max_context_bytes: 4000
```

Scheduler (`services/scheduler/config.example.yaml`): MySQL DSN, its own mTLS
listener, main-service API/agent endpoints, and
`scheduler.execution_enabled` / `poll_interval` (5s) / `max_concurrent` (4) /
`max_run_duration` (10m). Every bound must be positive; non-positive values fail
startup. `max_run_duration` becomes the grant deadline enforced by the Runtime.

Internal service identities are certificate CommonNames: `blowball-scheduler`
on the Scheduler side and `blowball-main` / `blowball-api` / `blowball-agent` on
the main side. Per-method allowlists and deadline enforcement are in
`pkg/rpcx`; external clients cannot forge an actor.

### Explicit RPC security modes

`internal_rpc.security_mode` (main service) and `rpc.security_mode` (Scheduler)
select one profile for the process's internal listener and outgoing connections.
Omitting the field keeps `mtls`; `plaintext_token` must be explicit. Unknown
profiles fail startup. There is no anonymous mode, protocol negotiation, automatic
certificate generation, or fallback when TLS material/handshakes fail.

With `mtls`, existing `tls`, `scheduler_tls`, and `main_service.tls` paths and
CA/hostname validation remain mandatory. With `plaintext_token`, TLS files are
not loaded, but both sides require service tokens. The receiving `peer_tokens`
map binds each distinct token to one of the existing service identities;
outgoing `client_token` is sent in authentication metadata. Claimed identity
headers cannot override the binding, and method/actor/model/resource/start
authorization still applies. Health RPCs require authentication but not a
deadline; public HTTP `/healthz` is unchanged.

Plaintext is only recommended for controlled development or isolated testing.
It exposes tokens and request/response data to anyone who can observe the link,
and does not verify the destination server's identity. An internal production
network is not a reason to drop mTLS. Each plaintext process logs a risk WARN
without logging credentials.

### Controlled plaintext example

Generate two different tokens in the operator environment (do not print, commit,
persist in task data, or pass them to an Agent):

```sh
export MAIN_RPC_TOKEN="$(openssl rand -base64 32)"
export SCHEDULER_RPC_TOKEN="$(openssl rand -base64 32)"
```

Main service (`all` role; merge this block into its normal configuration):

```yaml
internal_rpc:
  enabled: true
  security_mode: plaintext_token
  listen: "127.0.0.1:9092"
  timeout: 5s
  scheduler_endpoint: "127.0.0.1:9091"
  peer_tokens:
    blowball-scheduler: "${SCHEDULER_RPC_TOKEN}"
  client_token: "${MAIN_RPC_TOKEN}"
```

Scheduler (merge with its MySQL/logging/scheduler configuration):

```yaml
rpc:
  security_mode: plaintext_token
  listen: "127.0.0.1:9091"
  timeout: 5s
  peer_tokens:
    blowball-main: "${MAIN_RPC_TOKEN}"
main_service:
  api_endpoint: "127.0.0.1:9092"
  agent_endpoint: "127.0.0.1:9092"
  timeout: 5s
  client_token: "${SCHEDULER_RPC_TOKEN}"
```

If API and Agent roles are split, bind their actual identities to separate
tokens at receiving listeners. Empty, duplicate-across-identities, unknown-role,
whitespace/control-character or non-ASCII token configuration is rejected.
The mode must match at both ends. Replace tokens by coordinating Secret/config
updates and restarting; there is no hot rotation. Do not add RPC token variables
to `executor.allowed_env_patterns`, executor `env`, or MCP service environments.
Default bash environment filtering does not forward the example token names.

### Internal mTLS certificates and mounting

A private CA is sufficient; no public certificate purchase is required. The
**client certificate CN** carries the application service identity. The
**server certificate SAN** must match the caller's `server_name`; Go hostname
verification does not use legacy CN. Client leaves need `clientAuth`; server
leaves need `serverAuth`. A development role certificate can contain both EKUs
and be reused for its incoming/outgoing connections; production may keep
separate client/server keys.

The following OpenSSL 1.1.1+/3.x commands create short-lived development material.
They are not a production CA lifecycle or an application startup action:

```sh
umask 077
tls_dir="$(mktemp -d)"
cd "$tls_dir"
openssl req -x509 -newkey rsa:3072 -sha256 -nodes -days 30 \
  -keyout ca.key -out ca.crt -subj "/CN=blowball-development-ca" \
  -addext "basicConstraints=critical,CA:TRUE" \
  -addext "keyUsage=critical,keyCertSign,cRLSign"

for identity in blowball-main blowball-scheduler; do
  openssl req -new -newkey rsa:3072 -sha256 -nodes \
    -keyout "$identity.key" -out "$identity.csr" -subj "/CN=$identity"
  cat > "$identity.ext" <<EOF
basicConstraints=critical,CA:FALSE
keyUsage=critical,digitalSignature,keyEncipherment
extendedKeyUsage=clientAuth,serverAuth
subjectAltName=DNS:$identity
EOF
  openssl x509 -req -sha256 -days 30 -in "$identity.csr" \
    -CA ca.crt -CAkey ca.key -CAcreateserial \
    -out "$identity.crt" -extfile "$identity.ext"
done

openssl verify -CAfile ca.crt -purpose sslserver \
  -verify_hostname blowball-main blowball-main.crt
openssl verify -CAfile ca.crt -purpose sslserver \
  -verify_hostname blowball-scheduler blowball-scheduler.crt
openssl verify -CAfile ca.crt -purpose sslclient \
  blowball-main.crt blowball-scheduler.crt
```

For combined `all` deployment, mount only the appropriate role's certificate,
key and `ca.crt` into each process, read-only:

| Configuration | Development file under `/etc/blowball/tls/` |
| --- | --- |
| Main `internal_rpc.tls` | `blowball-main.crt`, `blowball-main.key`, `ca.crt` |
| Main `internal_rpc.scheduler_tls` | same main files; `server_name: blowball-scheduler` |
| Scheduler `rpc.tls` | `blowball-scheduler.crt`, `blowball-scheduler.key`, `ca.crt` |
| Scheduler `main_service.tls` | same Scheduler files; `server_name: blowball-main` |

The CA private key **must not** be mounted into either runtime or committed.
Do not mount the whole development directory: it contains `ca.key`. Restrict
service-key ownership/read permissions to the runtime user; use individual
read-only file mounts or an operator-provided runtime-only certificate directory.
CA trust must cover the counterpart's issuing CA.

For `open /etc/blowball/tls/scheduler-client.crt: no such file or directory`,
check paths **inside the VM/container**, not only on the host:

```sh
ls -l /etc/blowball/tls/ca.crt /etc/blowball/tls/scheduler-client.crt \
  /etc/blowball/tls/scheduler-client.key
```

Mount the issued client pair at those paths or point
`main_service.tls.cert_file`/`key_file` (or `SCHEDULER_CLIENT_TLS_CERT`/
`SCHEDULER_CLIENT_TLS_KEY`) at the actual Scheduler role files. Verify CN, EKU,
CA and server SAN before restarting. Choosing mTLS still requires valid files;
do not disable CA/hostname checks or silently switch to plaintext to hide an
incomplete TLS deployment.

Before rolling back to an older binary, coordinate both sides back to `mtls`
with valid certificate configuration, remove unused Token configuration/Secrets,
then roll back. Older binaries do not support the plaintext profile. No task or
execution data migration is needed.

## Execution lifecycle

1. **Materialize** (Scheduler, one MySQL transaction): claim due tasks with
   `FOR UPDATE SKIP LOCKED`, insert one occurrence per `(task_id, scheduled_for)`
   slot with stable `occurrence_id`/`run_id`/`session_id` and an immutable
   configuration/resource snapshot, then advance `next_run_at` (cron: strictly
   after now; at: cleared). Missed cron slots coalesce to the earliest saved
   slot. A task-level execution hold produces `skipped`/`TASK_EXECUTION_UNCERTAIN`
   rows instead of executable ones; an active occurrence produces
   `skipped`/`TASK_OVERLAP`.
2. **Submit** (Scheduler → Agent RPC): claim with a lease/attempt budget (3
   persistent retries), persist `launching`, submit the stable identity +
   non-secret configuration fingerprint. `SubmitScheduledRun` is idempotent: the
   same identity+fingerprint resolves to the same receipt/session; a different
   one is rejected. The Runtime fetches the authoritative occurrence and
   re-validates owner, model, resources and fingerprint before creating
   anything.
3. **Prepare** (Agent Runtime): CAS/lease the receipt, validate the pinned
   resource revision, and admit through the existing background admission path
   (fail-closed when Redis cannot confirm mutual exclusion). An admitted turn
   persists `start_intent` FIRST, then calls `AuthorizeStart`.
4. **Authorize** (Scheduler): atomically checks task enabled/not-deleted, the
   execution hold, claim/attempt, and the receipt generation; persists the
   unique grant `(generation, logical started_at, fixed deadline)`; pause/delete
   committed first wins. A lost grant response is resolved by `GetStartGrant`;
   if the outcome cannot be confirmed the receipt becomes `uncertain` and the
   turn never starts.
5. **Run** (Agent Runtime): persist `running` with the grant, then start the
   ordinary turn (`scheduled_sessions` table group). The watchdog is measured
   from the grant deadline and does not depend on the Scheduler being online; on
   timeout it cancels the run, persists partial output and records
   `cancelled`/`TASK_TIMEOUT`.
6. **Finalize**: the terminal message/tool batch is written first; only then is
   the terminal receipt fact written (with a positive stop proof). If the final
   batch is not durable, the receipt records `error`/`RESULT_PERSIST_FAILED`
   instead of claiming success. The Scheduler reconciles by querying
   `GetScheduledExecution`; it never relies on a callback or Redis TTL.
7. **Recovery**: `accepted`/`preparing` executions are safe to reclaim
   (generation bump fences the old worker). `start_intent` or later with an
   unknown outcome becomes `uncertain`; it is never replayed automatically. The
   Scheduler projects `interrupted`/`RESULT_UNKNOWN` and sets the task-level
   hold. Only a generation-bound positive stop proof (normal terminal
   finalization or controlled reconciliation) clears the hold. Late workers
   cannot overwrite a terminal/newer generation.

## Task sessions

Every occurrence gets one physical session in the scheduled table group
(`scheduled_sessions`, `scheduled_messages`, `scheduled_tool_calls`,
`scheduled_titles`, `scheduled_turn_usage`, `scheduled_context_compactions`,
`scheduled_subagent_instances/runs`, `scheduled_attachments` + archives). They
are never visible to ordinary session endpoints, and ordinary session IDs never
resolve on scheduled endpoints (404 both ways). The turn engine, compaction,
sub-agent transcripts, usage and memory behavior are shared; only the storage
adapter differs.

History API (api role; scheduled content stays read-only, with no send-message or manual re-run):

| Method | Path | Notes |
|--------|------|-------|
| GET | `/api/v1/scheduled-sessions?task_id=&time_field=&start_time=&end_time=&result_viewed=&limit=&offset=` | default 20, max 100; `result_viewed=true\|false\|null` |
| GET | `/api/v1/scheduled-sessions/{session_id}` | includes the immutable snapshot + actual model when the Scheduler is reachable |
| GET | `/api/v1/scheduled-sessions/{session_id}/messages` | same cursor/order/`subagent_content` contract |
| PUT | `/api/v1/scheduled-sessions/{session_id}/viewed` | owner-only; explicit acknowledgement after displaying the final result (`204`; `409 RESULT_VIEW_NOT_APPLICABLE` when `result_viewed` is `null`) |
| DELETE | `/api/v1/scheduled-sessions/{session_id}` | 409 until execution stop is proven; never deletes the task/occurrence/`.cron` |
| POST | `/api/v1/scheduled-sessions/{session_id}/convert` | api role; copy a stopped source to an ordinary interactive session |
| POST | `/api/v1/scheduled-sessions/{session_id}/runs/{run_id}/cancel` | agent role; explicit cancel, not a stop proof |
| GET | `/api/v1/scheduled-sessions/search?q=&scope=title\|content&task_id=&time_field=&start_time=&end_time=&result_viewed=&limit=&cursor=` | api role; classified live title/content search; `task_id` optional; exact distinct-session `count` |

### Final result viewed state

Every scheduled-session list entry, search result and detail response always
includes `result_viewed`:

* `null` — tracking does not apply: pre-feature history, a session still
  running/preparing, or a run that failed, was cancelled, timed out, skipped,
  had an unknown result, or whose final batch was not durably persisted.
* `false` — the Runtime committed a succeeded receipt with a durable final
  batch, and the owner has not viewed the result.
* `true` — the owner acknowledged viewing the final result.

Only the Runtime's successful terminal receipt writes `false`, in the same
database transaction as the receipt (`NULL → FALSE`); a failed mark rolls the
receipt back with it. Late, duplicate, or stale-generation terminal callbacks
never reset `true`, and one occurrence's mark never affects another session.
Deletion copies the value verbatim into `scheduled_sessions_deleted`.

The scheduled-session list and search accept an optional `result_viewed`
filter with exact `true`, `false` or `null` (omit to include all three states);
both page results and `count` respect it. Reads never acknowledge: list,
detail, message history, search, preloading and background refresh leave the
state unchanged. The client flow is:

1. List/detail shows an unviewed badge when `result_viewed` is `false`.
2. When the user opens the session, load and display the final result. If the
   page was opened before the task finished, reload the final content before
   acknowledging; do not acknowledge from stale running-page events.
3. After displaying the final result, call
   `PUT /api/v1/scheduled-sessions/{session_id}/viewed` with no request body.
   `204` covers both `false → true` and a repeated call on `true`; treat the
   local state as `true`.
4. `409 RESULT_VIEW_NOT_APPLICABLE` means `result_viewed` is `null` (no durable
   successful result yet); do not retry it as a confirmation — an early call
   does not consume a later successful result.
5. `404 NOT_FOUND` means missing, deleted, ordinary, or another user's session;
   unauthenticated calls return `401`.

Neither the `NULL → false` write nor the acknowledgement changes the session's
`update_time`, so list ordering, time-range filters, count and pagination stay
stable (PostgreSQL suppresses the shared update-time trigger only for that
transaction; MySQL pins `update_time` explicitly).

### Scheduled content search

Two authenticated static search routes complement the list endpoints:

* `GET /api/v1/scheduled-tasks/search?q=&limit=&cursor=` searches the current
  user's live task `name`/`prompt` via the Scheduler `SearchTasks` RPC and
  returns complete current `ScheduledTask` objects. Soft-deleted tasks and
  `.cron` resources are excluded; there is no local API fallback (Scheduler
  offline → `503 SEARCH_UNAVAILABLE`).
* `GET /api/v1/scheduled-sessions/search?q=&scope=title|content&task_id=&time_field=&start_time=&end_time=&result_viewed=&limit=&cursor=`
  searches live scheduled titles or searchable scheduled message bodies only.
  `scope` is required (no `all`); `task_id` is optional and empty searches all
  owned tasks. Optional `time_field=create_time|update_time` (default
  `update_time`), half-open RFC3339 `start_time`/`end_time` bounds, and
  `result_viewed=true|false|null` filter the session row while ordering stays
  `update_time DESC, session_id DESC`. Each result includes `result_viewed`;
  the response includes exact distinct matching-session `count` before cursor
  pagination, identical on every cursor page. Title hits have `match.type=title`
  and no message fields; content hits return the latest matching representative
  message per deduplicated session. Tool/sub-agent/reasoning/lifecycle rows,
  ordinary tables and deleted archives never match. Soft-deleting a parent task
  does not hide live history.

Both endpoints trim `q` to 2–100 runes, default `limit=20` (max 100), use
`limit+1` paging with opaque query-bound cursors, use a fixed 5-second storage
deadline and never read Redis. Task search has no exact `count`; session search
returns the exact distinct-session `count` described above. Session cursors bind
trimmed `q`, `scope`, trimmed `task_id`, `time_field`, both time bounds and
`result_viewed`, so a changed filter set returns `INVALID_SEARCH_CURSOR` before
storage access. Errors use `INVALID_SEARCH_QUERY`, `INVALID_SEARCH_LIMIT`,
`INVALID_SEARCH_CURSOR`, `INVALID_SEARCH_SCOPE`, `INVALID_TIME_FIELD`,
`INVALID_TIME_RANGE`, `INVALID_RESULT_VIEWED`, or `SEARCH_UNAVAILABLE`. See
[scheduled-content-search.md](scheduled-content-search.md) for the full
contract, migration apply order (MySQL 8.0 and PostgreSQL 17), backfill/trigger
checks, Scheduler-before-API rollout, rollback and client examples.

### History list filters and counts

`GET /api/v1/scheduled-tasks`, `/api/v1/scheduled-sessions`, and
`/api/v1/scheduled-tasks/{task_id}/runs` all accept `start_time`, `end_time`,
`limit` (default 20, maximum 100) and `offset` (default 0). RFC3339 offsets are
converted to UTC immediately. The range is half-open: start is included and end
is excluded; either side may be omitted. `start_time >= end_time` is invalid.
`/api/v1/scheduled-sessions` additionally accepts
`result_viewed=true|false|null`; omitted includes all three states and the exact
`count` uses the same filter. `/api/v1/scheduled-tasks/search` and
`/api/v1/scheduled-tasks/{task_id}/runs` do not accept `result_viewed`.

| Endpoint | `time_field` values | Default and tie-breaker |
| --- | --- | --- |
| `/scheduled-tasks` | `create_time`, `update_time` | `create_time DESC, task_id DESC` |
| `/scheduled-sessions` | `create_time`, `update_time` | `update_time DESC, session_id DESC` |
| `/scheduled-tasks/{task_id}/runs` | omitted or `scheduled_for` | `scheduled_for DESC, id DESC` |

The selected field controls both the filter and descending sort. Every response
contains exact pre-pagination `count`, plus effective `limit` and `offset`.
For example, a filtered empty page is a valid result, not a missing-count error:

```json
{"tasks": [], "count": 2, "limit": 20, "offset": 2}
```

A scheduled-session default response has the same envelope:

```json
{"sessions": [], "count": 0, "limit": 20, "offset": 0}
```

Troubleshooting:

* HTTP 400 `INVALID_TIME_FIELD` means the field is outside that resource's
  allow-list; `INVALID_TIME_RANGE` covers malformed RFC3339 values and invalid
  interval order; `INVALID_RESULT_VIEWED` means the value is not exactly
  `true`, `false` or `null`; pagination errors remain `INVALID_PAGINATION`.
* If filters appear ignored or count stays zero after an upgrade, check that the
  Scheduler was deployed before the API. Do not respond by enabling a local API
  fallback; none exists.
* If matching queries become slow on an existing database, confirm 035 was
  applied manually and inspect both the main-table `COUNT(*)` and page query
  with `EXPLAIN ANALYZE`. Counts intentionally do not join title tables. Large
  offsets and large exact counts still scan matching index entries.

Conversion preserves the scheduled source and returns `{"session_id":"<new-uuid-v7>"}`.
The first copy uses the same execution-fact stop guard as DELETE: running,
`uncertain`, `hold`, or any other non-terminal fact returns 409; a fact-read
failure returns 500 and starts no copy. Missing, ordinary, and cross-user IDs all
return 404. Repeated/concurrent calls converge on the one live ordinary mapping;
deleting that copy releases the mapping for a fresh later copy, while its archive
retains the source ID.

The database transaction copies the title, canonical messages/tool calls, usage,
all compaction checkpoints, nested sub-agent instances/runs, and attachment
registrations. Numeric primary keys are newly generated; compaction boundaries
and attachment message links use the old→new message-ID map and fail closed when
inconsistent. Attachment bytes are copied to the new session directory BEFORE
commit. A file failure starts no database copy; a confirmed database rollback or
losing race removes that attempt's new target directory and never touches source
files. A commit error is not assumed to be a rollback: the store re-reads the
locked target/mapping before cleanup, returns an already-committed target intact,
and preserves files when that outcome cannot be read (a retry converges through
the persistent mapping; an unregistered orphan may need manual cleanup).
No source cache, target run claim, event stream, queue, runtime status, workspace
file, or `file_versions` row is copied. Source and copy delete independently, and
subsequent turns use ordinary admission and current request/default model rules.

Task history (`GET /api/v1/scheduled-tasks/{task_id}/runs`) remains readable
after the task is soft-deleted; each occurrence reports its explicit
`session_source` (`scheduled` / `legacy_interactive`) and `content_deleted` when
the associated conversation has been deleted.

## `.cron` resources

Layout inside the user's workspace:

```
.cron/.blowball-managed.json          # namespace ownership marker
.cron/<task_id>/.task.json            # task ownership marker
.cron/<task_id>/draft/...             # editable files (ordinary files only)
.cron/<task_id>/revisions/<rev>/      # immutable published files + manifest.json
.cron/<task_id>/.staging/             # controlled publication staging
```

* Resources are optional. A prompt-only task has an empty reference. To add
  resources: create a disabled task, edit `.cron/<task_id>/draft/` through the
  controlled workspace endpoints/tools, publish, then bind the returned
  `resource_revision` + `manifest_hash` with an expected task revision.
* Existing unmanaged `.cron` content conflicts (`RESOURCE_NAMESPACE_CONFLICT`)
  and is never overwritten.
* Publication walks only regular files, rejects symlinks/devices/FIFOs/escaping
  paths, enforces `scheduled_resources` limits, copies into staging, hashes the
  ACTUAL copied bytes, writes a path-sorted SHA-256 manifest, re-checks the
  draft revision/generation fence, and atomically renames the staging tree into
  `revisions/<rev>/`. The same `request_id` is idempotent; concurrent edits
  return `409 REVISION_CONFLICT`.
* Write protection is shared by REST text/upload/create/delete/rename, the
  Office save callback and the `xizhi_*` write/modify/delete tools: only paths
  strictly below `draft/` are writable (the task root, `revisions/`, `.staging/`
  and markers are read-only). Every bash sandbox mounts `.cron` read-only (an
  empty read-only namespace before initialization). Reads remain allowed.
* Execution pins `resource_revision`/`manifest_hash`: the Runtime re-verifies
  the manifest hash, every file's SHA-256 and the absence of extra files, then
  injects a bounded resource pointer into the turn's model context. The stored
  `Task.prompt` remains the original text; contents are read on demand through
  the ordinary tools and are never auto-executed.

Resource endpoints (api role):

| Method | Path | Notes |
|--------|------|-------|
| GET | `/api/v1/scheduled-tasks/{task_id}/resources` | draft revision/files + version metadata |
| POST | `/api/v1/scheduled-tasks/{task_id}/resources/publish` | `{expected_draft_revision, request_id}`; idempotent |

Agent tools (registered only when the Scheduler is configured):
`scheduled_task_create/list/get/update/pause/resume/delete` and
`scheduled_task_resources_get/publish`. The actor always comes from the trusted
execution context; tools share the same validation/revision/ownership rules as
HTTP and never expose SQL, crontab or arbitrary proxy execution.

## Rollback

Rollback returns to **scheduling disabled**, not to the embedded scheduler:

1. Set `scheduler.execution_enabled: false` and stop the Scheduler process.
   Already accepted Runtime work continues under its own bounded lifecycle;
   restart the agent role first if it is down so receipts can finalize.
2. Keep the main service's new tables, resources and read services. Do not drop
   data, copy rows into ordinary tables, or start the old embedded scheduler
   (`scheduled_tasks.enabled: true` now fails config load).
3. Do not re-submit an uncertain execution or a consumed `at` slot after a
   rollback. Task history remains readable through the scheduled-session APIs.
4. If the main-service binary itself must be rolled back, first disable/drain
   scheduled execution and take SQL/workspace backups; the older binary cannot
   read the scheduled table group.
5. To roll back scheduled-session conversion, remove the new API/frontend entry
   point after restoring the prior binaries. Existing converted copies are valid
   ordinary sessions and remain usable; their scheduled sources are untouched.
   Keep migration 032, its live unique mapping, archive values, and current
   Redis/filesystem state. There is deliberately no destructive down migration.
6. To roll back result-viewed tracking, stop client calls to the acknowledgement
   endpoint and stop calling the task-session delete endpoint (`DELETE
   /api/v1/scheduled-sessions/{session_id}`) during the rollback window, then
   restore the prior API/Agent binaries. Older binaries still delete task
   sessions, but their archive `INSERT … SELECT` does not copy the new
   `result_viewed` column, so a session deleted by an older binary during the
   window archives `NULL` instead of its original `false`/`true` value. Keep the
   compatible nullable `result_viewed` columns and their existing values; older
   binaries ignore them. If deletion must remain available under the older
   binaries, treat those archived rows as losing their original viewed state. If
   tracking is enabled again later, only occurrences successfully finalized by
   the new Runtime afterward receive a new unviewed mark — earlier receipts are
   never backfilled.

## Service identity and database write boundaries

Issue separate MySQL accounts so neither process can write the other's tables:

```sql
-- Scheduler: task definitions/occurrences only.
GRANT SELECT, INSERT, UPDATE ON blowball.scheduled_tasks      TO 'blowball_scheduler'@'%';
GRANT SELECT, INSERT, UPDATE ON blowball.scheduled_task_runs  TO 'blowball_scheduler'@'%';

-- Main service: scheduled conversations, receipts and resource metadata.
-- It also keeps its existing ordinary-session/user/write grants.
GRANT SELECT, INSERT, UPDATE, DELETE ON blowball.scheduled_sessions             TO 'blowball_main'@'%';
GRANT SELECT, INSERT, UPDATE, DELETE ON blowball.scheduled_messages             TO 'blowball_main'@'%';
GRANT SELECT, INSERT, UPDATE, DELETE ON blowball.scheduled_tool_calls           TO 'blowball_main'@'%';
GRANT SELECT, INSERT, UPDATE, DELETE ON blowball.scheduled_titles               TO 'blowball_main'@'%';
GRANT SELECT, INSERT, UPDATE, DELETE ON blowball.scheduled_turn_usage           TO 'blowball_main'@'%';
GRANT SELECT, INSERT, UPDATE, DELETE ON blowball.scheduled_context_compactions  TO 'blowball_main'@'%';
GRANT SELECT, INSERT, UPDATE, DELETE ON blowball.scheduled_subagent_instances   TO 'blowball_main'@'%';
GRANT SELECT, INSERT, UPDATE, DELETE ON blowball.scheduled_subagent_runs        TO 'blowball_main'@'%';
GRANT SELECT, INSERT, UPDATE, DELETE ON blowball.scheduled_attachments          TO 'blowball_main'@'%';
GRANT SELECT, INSERT         ON blowball.scheduled_execution_receipts           TO 'blowball_main'@'%';
GRANT SELECT, INSERT, UPDATE, DELETE ON blowball.scheduled_resource_drafts      TO 'blowball_main'@'%';
GRANT SELECT, INSERT, DELETE ON blowball.scheduled_resource_versions            TO 'blowball_main'@'%';
-- Plus the *_deleted archive mirrors used by session deletion.
```

The Scheduler's `AuthorizeStart` is the only path that writes the start grant;
the Runtime's receipts are the authoritative execution facts, and the
Scheduler never mutates them directly (it reads them through the Runtime RPC).
A systemd unit example lives at
`deploy/scheduler/blowball-scheduler.service`; the binary is `make
build-scheduler` (`bin/blowball-scheduler`).

## Testing prerequisites

* `make test` covers unit/package tests. MySQL-backed Scheduler/receipt/resource
  tests require `MYSQL_TEST_DSN` (point it at a disposable database).
* The bash `.cron` read-only mount is verified with a real `bwrap` on Linux;
  macOS/Windows development does not provide that isolation and skips the
  sandbox test.
* Cross-process fault-matrix tests live in `test/integration/`.
