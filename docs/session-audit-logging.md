# 会话审计日志

Agent 将一次 turn 的模型调用、上下文变化、工具执行和终态写成语义事件。该链路独立于 zap 应用日志，也不替换 `messages`、`tool_calls` 或 `turn_usage`。

## 后端与配置

`session_logging` 仅属于 `blowball-agent`。省略时默认 `local`，日志始终启用，不提供关闭、保留期或自动清理开关。

### local（默认）

```yaml
session_logging:
  backend: local
```

每次 turn 写入一个 JSONL 文件：

```text
<data-dir>/logs/sessions/<user_id>/<session_id>/<trace_id>.jsonl
```

一行一个完整事件。目录/文件权限分别为 `0700` / `0600`；ID 使用规范 UUID 路径段，拒绝路径穿越。文件不使用 lumberjack，不按年龄、大小或备份数滚动删除。

### Doris 4.1.0

```yaml
session_logging:
  backend: doris
  doris:
    endpoint: ${DORIS_FE_HTTP_URL}       # 例如 http://doris-fe:8030
    database: ${DORIS_AUDIT_DATABASE}   # 已手工创建的数据库
    username: ${DORIS_SESSION_LOG_USER}
    password: ${DORIS_SESSION_LOG_PASSWORD}
```

表名固定为 `session_event_log`。Agent 不自动建表、改表或在启动时 ping Doris。事件先 `XADD` 到 Redis Streams `session_log:events`，consumer group `session-log-doris-writers` 以 5 秒、500 条或 32 MiB 先到者组批，再经 Stream Load 写入。单条超批事件单独发送且不截断。

事件内部及 local JSONL 使用 UTC；Doris 的 `event_time`、`start_time`、`first_output_time`、`end_time` 在 Stream Load 编码时转换为固定 UTC+8 墙钟时间，不依赖容器本地时区。

Doris 4.1.2 的 BE 默认 `string_type_length_soft_limit_bytes=10485760`（10 MiB），且该配置不可在线修改。要支持 32 MiB 批次及更大的单条全文，应在启用前为每个 BE 设置更高的上限并重启，例如 `be.conf` 中 `string_type_length_soft_limit_bytes=67108864`（64 MiB）。上限不足时 Doris 会拒绝该批次，记录按永久错误保持 pending，不会被截断或静默跳过。

## 事件内容

公共身份字段包括 `event_id`、`event_type`、`event_time`、`event_seq`、`user_id`、`session_id`、`trace_id`、`source`，以及适用的 `agent_run_id`、`parent_run_id`、`round_no`、`step_no`、`call_id` 和 `tool_call_id`。

主要事件：

- `turn_started` / `turn_finished`：有效配置、用户提问、最终回答、状态、轮次/步骤、工具次数和聚合 token。
- `context_injected` / `context_compacted`：来源、动作、全文内容、目标消息位置和 token 估算。
- `llm_request` / `llm_response` / `llm_error`：实发完整请求、缝合响应或错误，包括内部调用。
- `tool_call` / `tool_result`：完整参数、最终返回给模型的结果、状态和耗时。

不记录逐 token 或逐 SSE chunk 事件。`purpose` 区分 main、retry、length continuation、round-cap wrap-up、compaction、title、artifact intent、follow-ups、webfetch digest 和 unspecified。

### 指标口径

- `duration_ms = end_time - start_time`
- `ttft_ms = first_output_time - start_time`
- `generation_ms = end_time - first_output_time`
- `tokens_per_second = output_tokens / (generation_ms / 1000)`

首输出是首个非空 content、reasoning 或 tool-call delta，不是 keepalive 或 role-only 帧。没有有效输出、没有 provider usage 或分母为零时，派生指标为 `NULL`。cached tokens 未上报也是 `NULL`；聚合存在缺失时 `usage_complete=false`。

`request_status` 与 `finish_reason` 分离：`tool_calls` 是正常 LLM 终态，`length` 也不等于网络失败。turn 的工具调用数和执行成功数分别记录。

## 全文数据安全

请求、响应、工具参数和工具结果均保存全文。唯一内容级例外沿用 raw capture：`image_url` base64 数据替换为包含 mime、字节数、SHA-256 和 attachment ID 的结构化占位。

API key、Authorization、DSN、Redis/Doris 密码、用户 LLM token 不进入日志。配置通过显式允许列表生成，不序列化整个进程配置。

工具结果可能包含用户文件、个人数据或外部服务秘密。local 权限必须保持最小；Doris 应使用独立 writer 账号，并仅给受控查询身份授权。不要把该表暴露给普通业务账号。

## Doris 建表与验收

先创建数据库和最小权限账号，再执行：

```bash
# 客户端使用 Doris MySQL 协议端口；数据库名替换为实际配置值。
mysql -h "$DORIS_FE_HOST" -P 9030 -u "$DORIS_ADMIN_USER" -p \
  -e 'CREATE DATABASE IF NOT EXISTS blowball_observability'
mysql -h "$DORIS_FE_HOST" -P 9030 -u "$DORIS_ADMIN_USER" -p \
  blowball_observability < deploy/doris/session_event_log.sql
```

DDL 使用 Unique Key merge-on-write、`(session_id,event_time,event_id)` 幂等键、按 `event_time` 的日级自动 RANGE 分区和 session HASH 分桶。没有 TTL、历史分区 drop、外键或清理任务。DDL 不放入现有 MySQL migrations。

### Stream Load 冒烟验证

Stream Load 必须使用 **PUT**。准备一条符合目标身份的 NDJSON 事件，然后执行：

```bash
cat > /tmp/session-log-smoke.jsonl <<'EOF'
{"schema_version":1,"event_id":"00000000-0000-4000-8000-000000000001","event_type":"turn_started","event_time":"2026-12-10 08:00:00.000","event_seq":1,"user_id":"11111111-1111-1111-1111-111111111111","session_id":"22222222-2222-2222-2222-222222222222","trace_id":"33333333-3333-3333-3333-333333333333","source":"interactive"}
EOF

curl --fail-with-body --request PUT --user "$DORIS_SESSION_LOG_USER:$DORIS_SESSION_LOG_PASSWORD" \
  -H 'Content-Type: application/x-ndjson' -H 'Expect: 100-continue' \
  -H 'format: json' -H 'read_json_by_line: true' -H 'strict_mode: true' \
  -H 'max_filter_ratio: 0' -H 'label: sessionlog-manual-smoke-1' \
  --data-binary @/tmp/session-log-smoke.jsonl \
  "$DORIS_FE_HTTP_URL/api/$DORIS_AUDIT_DATABASE/session_event_log/_stream_load"
```

响应必须为 JSON 且 `Status=Success`。重复发送同一文件并更换 label 后，以下查询应只返回一行：

```sql
SELECT event_id, COUNT(*) AS n
FROM session_event_log
WHERE session_id = '22222222-2222-2222-2222-222222222222'
  AND event_id = '00000000-0000-4000-8000-000000000001'
GROUP BY event_id;
-- 预期 n = 1
```

### 2026-12-11 Doris 4.1.2 实测

使用本地 `apache/doris:fe-4.1.2` / `apache/doris:be-4.1.2`（ARM64，实际版本 `doris-4.1.2-rc01-aec169d2025`）和单 FE/BE 集群执行了本页 DDL。若 shell 设置了 `DOCKER_DEFAULT_PLATFORM=linux/amd64`，本地启动时必须显式使用 `--platform linux/arm64`；单 BE 集群还需按测试拓扑设置 `force_olap_table_replication_num=1`。DDL 的自动分区表达式使用已在该版本实测的 `date_trunc(event_time, 'day')`。

执行仓库 DDL 后运行真实 Stream Load 集成用例：

```bash
DORIS_TEST_ENDPOINT=http://127.0.0.1:18040 \
DORIS_TEST_MYSQL_DSN='root@tcp(127.0.0.1:19030)/blowball_observability?parseTime=true&loc=UTC' \
DORIS_TEST_DATABASE=blowball_observability \
DORIS_TEST_USERNAME=root \
go test -tags=integration ./test/integration \
  -run '^TestRealDorisSessionLogSchema$' -count=1 -v -timeout=120s
```

这里的 endpoint 是映射到宿主机的 BE HTTP 端口，避免 macOS 无法直接跟随 FE 指向容器私网 BE 的重定向；生产配置仍使用 FE HTTP endpoint。用例跨 2026-12-10 / 2026-12-11 写入两条事件，并用不同 label 重投第一条。实测结果：

- 两次 Stream Load 均为 `Success`，最终 `COUNT(*)=2`、`COUNT(DISTINCT event_id)=2`、`SUM(total_tokens)=14`。
- 自动创建 `p20261210000000` 和 `p20261211000000`，RANGE 分别为对应日期的 `[00:00:00, 次日 00:00:00)`。
- `DATETIME(3)` 读回 `.123` 毫秒；未上报指标为 `NULL`，显式 `output_tokens=0` 仍为 `0`。
- 1,000,000 字节中文/Emoji 全文及其 JSON 载荷逐字节读回一致，没有截断。

### 2026-12-11 Doris 4.1.2 + Redis 8.8 故障实测

按本次验收的环境选择，复用现有 Redis 8.8.0 的 DB 15；这是一项功能验证，不把结果表述为 Redis 7 或 AOF 持久化验证。测试要求该逻辑库中的 `session_log:events` 为空且没有 pending，不会删除或重建既有 stream。

```bash
export DORIS_TEST_ENDPOINT=http://127.0.0.1:18040
export DORIS_TEST_MYSQL_DSN='root@tcp(127.0.0.1:19030)/blowball_observability?parseTime=true&loc=UTC'
export DORIS_TEST_DATABASE=blowball_observability
export DORIS_TEST_USERNAME=root
export DORIS_TEST_BE_CONTAINER=sessionlog-doris-412-be
export REDIS_TEST_ADDR=127.0.0.1:6379
export REDIS_TEST_DB=15

go test -tags=integration ./test/integration \
  -run '^TestRealDorisSessionLogOutageAndDuplicateImport$' -count=1 -v -timeout=180s
go test -tags=integration ./test/integration \
  -run '^TestRealDorisSessionLogConsumerRestartAndPermanentError$' -count=1 -v -timeout=180s
```

实测结果：

- 停写用例停止真实 BE 后写入 12 条事件，连续失败期间 pending=12；启动 BE 后 90 秒内排空，最终 12 行、84 tokens。同一批事件以新 Redis ID/label 再投递一次，即 24 次缓冲投递，Doris 仍为 12 行、12 个不同 `event_id`、84 tokens。用例耗时 36.06 秒。
- 消费者恢复用例先让 `crashed-real-consumer` 读取 4 条但不 ack，再以生产重启对应的 `restarted-real-consumer` 新名称启动 flusher；真实 30 秒 `XAUTOCLAIM` 路径在 30.20 秒时完成接管和排空，Doris 仅 4 行。
- 永久表错误用例通过 `ALTER TABLE session_event_log RENAME session_event_log_blocked` 隐藏表。新事件经历至少两次失败后仍保持 pending=1，没有 ack 或跳过；恢复原表名后排空并写入 1 行。包含前述 30 秒恢复的总用例耗时 45.44 秒。

### 未知结果与真实全文压测（2026-12-11）

沿用上一节环境，执行：

```bash
go test -tags=integration ./test/integration \
  -run '^TestRealDorisSessionLogUnknownResultRetry$' -count=1 -v -timeout=90s
# 首轮测量，随后独立复跑两轮；每轮使用新的 session/event ID。
go test -tags=integration ./test/integration \
  -run '^TestRealDorisSessionLogFullTextPressure$' -count=1 -v -timeout=300s
go test -tags=integration ./test/integration \
  -run '^TestRealDorisSessionLogFullTextPressure$' -count=2 -v -timeout=600s
```

未知结果用例让真实 Doris 第一次 Stream Load 成功，再向 flusher 隐藏这次成功结果。初次实测发现，同 label 重试会得到 `Status=Label Already Exists`、`ExistingJobStatus=FINISHED`、事务 `VISIBLE`；原实现未识别该确认，pending 无法排空。修复后，保留的两条 pending 经原 consumer 恢复且 Doris 为 2 行、14 tokens；从空队列运行的完整用例也通过，稳定 label 共请求两次，最终 2 个唯一事件、14 tokens，耗时 10.17 秒。RUNNING、CANCELLED 和无任务状态的 label 冲突仍按未知处理，不会 ack。

另在 FE 容器网络内用 PUT 经 FE 执行手工 Stream Load，跟随到 BE 后返回 `Status=Success`、`NumberLoadedRows=1`，验证了生产所用的 FE 重定向形态。

全文压测每轮 529 条混合 `user_message` / `llm_request` / `llm_response` / `tool_result` 事件，总序列化载荷 113.24 MiB，包含 4 KiB 小事件、500 条约 2 KiB 事件、20 条 4 MiB 事件和一条 32 MiB+1 字节工具结果。BE 的 `string_type_length_soft_limit_bytes` 按上文设为 64 MiB。三轮结果：

| 轮次 | 总耗时 | 事件吞吐 | 载荷吞吐（含定时等待） | Stream Load 耗时合计 |
| --- | ---: | ---: | ---: | ---: |
| 1 | 12.958s | 40.8 events/s | 8.7 MiB/s | 2.274s |
| 2 | 12.527s | 42.2 events/s | 9.0 MiB/s | 2.011s |
| 3 | 12.436s | 42.5 events/s | 9.1 MiB/s | 1.763s |

每轮均确认：

- 5 秒定时触发实际为 5.005–5.008 秒；500 条 notify 触发为 9–13 毫秒，没有退化成逐事件 Stream Load。
- 32 MiB 字节边界把 20 条 4 MiB 事件拆为 7/7/6 条，即 28/28/24 MiB；32 MiB+1 字节事件单独发送，Doris `LENGTH(tool_output)=33554433`，全文未截断。
- 最终均为 `COUNT(*)=529`、`COUNT(DISTINCT event_id)=529`、`SUM(total_tokens)=3703`，积压排空且无重复统计。

因此本地功能与容量冒烟保留 **5 秒 / 500 条 / 32 MiB** 常量，不做调整。这是单 FE/BE 本地结果，不是生产集群吞吐承诺；生产启用仍需按实际全文分布和副本数测容量。

## Redis 持久化与积压

Redis 中只是待写缓冲，不是正式日志。只有 Doris 明确成功后，消费者才 `XACK + XDEL`；这属于缓冲清理，不违反正式日志永久保留。

部署要求：

- 不使用 `MAXLEN` 自动裁剪该 stream。
- 使用 `maxmemory-policy noeviction`，并根据风险配置 AOF 与复制。默认异步持久化仍有故障窗口。
- 大日志量部署使用独立于 run-state 的 Redis 实例，避免日志积压挤占会话状态。
- 多 agent 副本使用不同 consumer 名称；30 秒以上的 abandoned pending 由 `XAUTOCLAIM` 接管。

排查命令：

```bash
redis-cli XLEN session_log:events
redis-cli XPENDING session_log:events session-log-doris-writers
redis-cli XINFO GROUPS session_log:events
```

`pending` 持续增长通常表示 Doris 不可达、表/权限错误或消费者未运行。永久拒绝不会自动跳过 poison record；修复后记录继续重试。不要为“清空积压”直接删除 stream，除非运维明确决定放弃这些未写日志。

### 真实 Redis 7 验证

仓库提供带 `integration` tag 的实 Redis 用例，覆盖多消费者、abandoned pending 接管、成功后清理和 Doris 首次 503 后恢复。用一次性 Redis 7 容器或专用测试实例执行，禁止指向开发/生产库：

```bash
REDIS_TEST_ADDR=127.0.0.1:6379 \
  go test -tags=integration -race ./pkg/store/redis -run RealRedis -timeout=90s
```

## 丢失语义

目标是少丢、可发现、可恢复，不是绝对零丢失：

| 场景 | 行为 |
| --- | --- |
| 入队前进程崩溃、Redis 有界超时或队列满 | 当条可能丢弃，记录 WARN/ERROR 和计数，turn 不受影响 |
| 已 XADD，Doris 临时不可用 | 保留新/pending 记录并重试，不主动丢弃 |
| Stream Load 超时、结果未知或消费者崩溃 | 至少一次重试；Doris 按事件唯一键去重 |
| Redis 异步 AOF/复制窗口内宕机 | 仍可能丢最近记录；通过持久化、复制和实例隔离降低概率 |
| local 未落盘队列、磁盘满或强制 kill | 可能丢失；批量 Sync、final drain 和错误日志暴露风险 |
| Doris 永久 schema/权限拒绝 | 保持 pending、持续 ERROR，等待修复，不自动删除 |

recorder/flusher 通过结构化日志输出 dropped、flush failure 和 pending 计数；部署侧告警平台采集这些信号。该变更不新增独立 metrics 服务。

## 容量与备份

正式日志永不自动清理。启用前至少估算：

```text
日增字节 ≈ 日 turn 数 × 每 turn 平均 LLM 调用数 × 平均完整请求/响应大小
         + 工具全文与上下文事件
         + Doris 副本与索引开销
```

每个 LLM round 的完整请求会重复携带历史，实际容量必须以真实会话测量。扩容、备份和任何人工清理由运维策略决定；不得在未评审的情况下新增 TTL。

## 发布与回滚

1. 先执行 Doris DDL、配置最小权限和 Redis 持久化，再发布 `session_logging.backend=doris` 并重启 Agent。
2. 用直接回答、工具、多轮子 Agent、compaction、内部调用、取消和 Doris 停写恢复验收。
3. 历史 MySQL `llm_raw_log` 保留，不回填、不删表。业务表与历史接口不变。
4. 回滚前先停止新 turn admission 并尽量排空 Doris pending。旧二进制不认识新配置，必须先移除 `session_logging`，再回滚二进制。
5. 紧急回滚可保留 pending；记录剩余数量，后续用新版本恢复消费。已写入的 local/Doris 正式日志不删除。

Nacos 发布仍遵循启动时读取、修改后重启的规则，见 [nacos-config.md](nacos-config.md)。
