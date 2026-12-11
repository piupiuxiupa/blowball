## Context

会话执行集中在 agent 服务。当前 `OpenAIClient` / `ResponsesClient` 已在实发参数和流终态处产生 raw capture，`TurnEventTap` 已观察 turn 事件，`Registry.Call` 已统计普通注册表工具耗时；但数据分散，且 raw capture 的 Redis LIST 在 LPOP 后写 MySQL 失败会丢批次。

本设计面向 Doris 4.1.0，不引入 Kafka。用户已确认内部 LLM 调用、工具参数和工具结果均保存全文。正式日志不自动清理；Redis 仅保存尚未确认写入 Doris 的缓冲记录，不属于正式日志保留层。

## Goals / Non-Goals

**Goals:**

- 用同一事件合同支持本地 JSONL 与 Doris，完整还原 turn 的输入、上下文变化、模型轮次、工具步骤和终态。
- 同时记录 turn 级与 LLM call 级状态、配置、工具次数和 token 用量。
- 为每次 LLM call 提供统一的开始时间、总时长、TTFT、生成耗时和吞吐量口径。
- 全文保存工具输入/输出与所有经共享 LLM 边界的内部调用，不记录逐 token/SSE chunk 日志。
- 日志故障不改变模型请求、SSE、消息、工具或成本业务行为。
- Doris 临时故障不丢已成功进入 Redis Streams 的记录；重试不产生重复逻辑事件。

**Non-Goals:**

- 不替换 zap 应用日志及其滚动配置。
- 不迁移或替换 `messages`、`tool_calls`、`turn_usage`，不改变其会话删除语义。
- 不回填历史 MySQL `llm_raw_log`，不提供日志查询 HTTP/gRPC API。
- 不建设 Kafka、独立日志服务、前端回放页面或通用 metrics 平台。
- 不承诺进程崩溃、Redis 灾备和磁盘故障下绝对不丢日志。
- 不记录认证失败、JSON 参数错误等尚未形成有效 turn 的 HTTP 请求；这些仍由应用日志负责。

## Decisions

### D1：独立 recorder，复用采集边界而非复用存储格式

新增 `pkg/sessionlog`，拥有事件合同、turn 作用域 recorder、采集元数据和后台生命周期。共享事件类型放在 `pkg/model`；本地与 Doris 持久化分别放在 `pkg/store/local` / `pkg/store/doris`，Redis Streams 操作放在 `pkg/store/redis`。

现有 `RawCaptureSink` 的实发请求捕获位置保留，但记录转换为统一事件后交给 session recorder。zap 调试日志继续输出摘要，不承担全文或审计责任。

采集点按职责分开：

- `turn.Executor`：turn 开始/结束、用户提问、有效 turn 配置和最终回答。
- turn preamble、prompt/memory/runtime-status/compaction 等实际修改模型上下文的位置：注入来源、动作、内容和目标消息位置。
- 根 Agent 与子 Agent 的 LLM 循环：agent run、round、step 和调用用途元数据。
- `OpenAIClient` 与 `ResponsesClient`：实发请求、缝合响应/错误、首有效输出时间及 provider usage。
- Agent 的工具派发边界：普通注册表工具、动态子 Agent 和被拦截的内部工具的最终输入、结果、状态与耗时。现有 `Registry.Call` 摘要日志保留，但不以它代替全文审计。

审计事件通过独立 recorder 传递，不向 SSE hub 添加隐藏上下文或全文事件。一个 turn 的 recorder 必须并发安全，因为子 Agent 和工具可以并行执行。

### D2：统一事件与层级标识

每条事件包含：

- `schema_version`、`event_id`（创建时生成 UUID）、`event_type`、`event_time`、`event_seq`。
- `user_id`、`session_id`、`trace_id`。
- `source`（interactive/scheduled）、`agent`、`agent_run_id`、`parent_run_id`。
- 可空的 `round_no`、`step_no`、`call_seq`、`call_id`、`tool_call_id`。

`trace_id` 标识一次用户 turn；`call_id` 标识一次 LLM 请求。`event_seq` 由 turn recorder 分配，提供 turn 内事件顺序；`call_seq` 是 turn 内 LLM 调用序号，同一调用的事件共享它。`round_no` 和 `step_no` 仅在各自 `agent_run_id` 内有意义，不能解释为并行子 Agent 之间的全局轮次。

核心事件类型为：

- `turn_started` / `turn_finished`
- `user_message`
- `context_injected` / `context_compacted`
- `llm_request` / `llm_response` / `llm_error`
- `tool_call` / `tool_result`

`llm_request` 在网络调用前产生，携带完整实发请求与开始时间；终态只产生一个 `llm_response` 或 `llm_error`。模型正文和 reasoning 聚合后写入终态事件，不产生 token/chunk 事件。工具调用和结果共享 `tool_call_id`，全文保存参数与最终返回给模型的结果。

LLM 事件携带 `purpose`，至少区分 `main`、`retry`、`length_continuation`、`round_cap_wrap_up`、`compaction`、`title`、`artifact_intent`、`follow_ups`、`webfetch_digest` 和 `unspecified`。该审计分类不改变 follow-ups 等临时步骤不进入 `messages` / `tool_calls` 的既有业务边界。

### D3：全文采集，但凭据与图片二进制仍受保护

“全文”表示不截断正文、reasoning、工具参数、工具结果、请求 JSON 和响应 JSON。沿用 raw capture 的图片处理：`image_url` 中 base64 数据替换为带 mime、字节数、SHA-256 和 attachment ID 的结构化占位，不把图片二进制写入日志。

配置只记录允许列表中的有效值：模型、协议、reasoning effort、上下文与输出预算、output format、工具名称、重试/超时和重试预算等。禁止记录 API key、Authorization、DSN、Redis/Doris 密码、用户 LLM token 或完整进程配置。

工具全文可能包含用户文件或外部服务秘密，因此本地目录/文件权限分别为 `0700` / `0600`，Doris 使用独立最小权限账号与受控查询权限。该访问控制不通过截断或预览替代。

### D4：时间、状态与 token 口径

- `start_time`：进入具体协议客户端、发起网络流之前。
- `first_output_time`：首个非空 content、reasoning 或 tool-call delta；keepalive、空帧和 role-only 帧不算。
- `end_time`：正常终态、错误、取消或超时确定的瞬间。
- `duration_ms = end_time - start_time`。
- `ttft_ms = first_output_time - start_time`。
- `generation_ms = end_time - first_output_time`。
- `tokens_per_second = output_tokens / (generation_ms / 1000)`。

耗时使用 Go 的单调时钟差计算，序列化墙钟时间统一为 UTC 毫秒。没有有效输出、没有 provider usage 或生成分母为零时，对应派生指标为 `NULL`，不写入伪造的零值。可选 `first_text_time` 留给需要区分可见正文 TTFT 的调用方，首版不以其替代上述统一定义。

`request_status` 使用 `completed`、`failed`、`cancelled`、`timeout`；`finish_reason` 原样另存。`finish_reason=tool_calls` 是正常的 LLM 请求终态，不意味着 turn 已完成；`length` 也不与网络失败混为一谈。

LLM `tool_call_count` 是该响应返回的工具调用数；turn 另记录已接收调用数和执行成功数。token 使用 provider 的输入、缓存读取、输出、reasoning 和总量字段；cached tokens 从 Chat Completions / Responses 各自 details 字段映射。provider 未上报时使用 `NULL`，turn 聚合只累加已上报值并保留 `usage_complete=false` 标记，不把缺失误报为零。

### D5：配置与本地后端

新增独立的 agent-only `session_logging` 配置节，避免改变 `logging.level/format/output` 的应用日志含义。API 角色出现该节时按现有 role-section 规则拒绝。

- `backend`：`local`（默认）或 `doris`。
- `doris.endpoint`：Doris 4.1.0 FE HTTP(S) 地址。
- `doris.database`：目标数据库。
- `doris.username` / `doris.password`：仅支持环境变量占位符等既有秘密注入方式。
- 表名固定为 `session_event_log`；首版不开放保留期、Redis key、批参数等无需求配置。

选择 Doris 时校验连接字段完整性；未知 backend 或不完整配置在启动前失败。Doris 暂时不可达不阻止 agent 启动，记录进入 Redis 等待。配置解析错误继续走秘密脱敏。

本地文件按 turn 隔离：

```text
<data-dir>/logs/sessions/<user_id>/<session_id>/<trace_id>.jsonl
```

三个 ID 必须满足现有 UUID 约束或经单路径段安全编码，拒绝路径分隔符、`.` 与 `..`。文件以追加方式写入，一行一个完整 JSON 事件，不使用 lumberjack，不做压缩、重命名或滚动删除。后台 writer 按批次写并 `Sync`，优雅停机执行有界 final drain；磁盘满或写入失败不得使 turn 失败。

### D6：Doris 4.1.0 一张幂等事件宽表

使用一张 `session_event_log` 宽表，常用筛选与指标为独立列，事件特有内容放入 `content`、`request_json`、`response_json`、`tool_input_json`、`tool_output`、`config_json` 和 `payload_json`。JSON 大字段使用 `STRING`；首版不使用 `VARIANT` 承载任意工具 schema。

字段组如下：

| 组 | 列 |
| --- | --- |
| 事件与关联 | `event_id`、`schema_version`、`event_type`、`event_time`、`event_seq`、`user_id`、`session_id`、`trace_id`、`source` |
| Agent 层级 | `agent`、`agent_run_id`、`parent_run_id`、`round_no`、`step_no`、`purpose` |
| 调用关联 | `call_seq`、`call_id`、`tool_call_id`、`tool_name` |
| 状态与配置 | `request_status`、`finish_reason`、`http_status`、`model`、`protocol`、`reasoning_effort`、`output_format`、`config_json` |
| 时间指标 | `start_time`、`first_output_time`、`end_time`、`duration_ms`、`ttft_ms`、`generation_ms`、`tokens_per_second` |
| 用量与次数 | `input_tokens`、`cache_read_tokens`、`output_tokens`、`reasoning_tokens`、`total_tokens`、`tool_call_count`、`tool_success_count`、`usage_complete` |
| 全文载荷 | `content`、`request_json`、`response_json`、`tool_input_json`、`tool_output`、`payload_json`、`error_message` |

物理设计：

- 采用 **Unique Key + merge-on-write**，唯一键包含 `session_id`、分区列 `event_time` 和 `event_id`。相同 Redis 事件重试时保持相同键，避免至少一次投递造成重复统计；不同事件永不更新已有事件。
- 使用 Doris 4.1 自动 RANGE 分区，按 `date_trunc(event_time, 'day')` 创建日分区；不配置历史分区保留期、TTL 或自动 drop。
- 按 `session_id` HASH 分桶，键顺序优先支持 `session_id + event_time` 的会话回放。只按 `trace_id` 的点查是否需要 inverted index，待实测后决定。
- 时间列用 `DATETIME(3)`，时长/token 用 `BIGINT`，吞吐量用 `DOUBLE`，缺失指标可空。
- Doris 4.1.2 实测默认 BE `string_type_length_soft_limit_bytes=10485760`，会在 Stream Load 阶段拒绝更大的 STRING。部署若允许超过 10 MiB 的全文，必须在每个 BE 提高该不可在线修改的配置并重启；32 MiB 批次与单条超批事件不得靠截断规避。
- DDL 放在独立 Doris 部署 SQL/runbook，不混入现有 MySQL sequential migrations。应用不自动建表或改表。
- 正式表不建立会话外键，不提供清理任务；会话删除不影响日志。

选择 Unique Key 而不是最初考虑的 Duplicate Key，是因为本设计不记录 token chunk，事件量相对可控，而幂等重试能直接保护工具次数与 token 聚合。若未来实测写入瓶颈，再评估 Duplicate + 查询去重，而不是预先拆表。

### D7：Redis Streams + Stream Load 可靠消费

Doris 后端使用固定 stream 与 consumer group。生产者以有界超时 `XADD` 完整事件；消费者按以下顺序工作：

```text
读取新事件 / 恢复 pending
  → 按时间、条数、字节数形成有序批次
  → NDJSON Stream Load
  → 确认 Doris 已接受且可见
  → XACK + XDEL 已成功的缓冲项
```

初始批参数采用常量：5 秒、500 条或 32 MiB 先到者触发；单个超批事件单独发送且不截断。2026-12-11 在 Doris 4.1.2 + Redis 8.8 上完成三轮真实全文验证后保留上述常量，不能为降低延迟退回逐事件小批次；本地结果不替代生产容量评估。

Stream Load 使用 HTTP PUT、`read_json_by_line`、稳定 label、严格模式和零错误容忍。只有明确成功才 ack。连接失败、5xx、限流和结果未知均保留批次并退避重试；立即重试使用相同 label。Doris 4.1.2 实测中，已提交批次的同 label 重试返回 `Status=Label Already Exists`、`ExistingJobStatus=FINISHED` 且事务状态为 `VISIBLE`；这个结构化组合是已提交可见的明确确认，可以 ack。其他 label 状态和 publish timeout 仍为未知并保持 pending。即使超时后需要重新组批或换 label，Doris 的 `event_id` 唯一键仍负责最终幂等。

消费恢复先处理自身 pending，再通过 `XAUTOCLAIM` 接管其他已退出消费者的超时 pending；pending 未成功前不读取无限新数据。优雅停机停止读取新事件并做有界 final flush，失败项保持 pending，不能在 Close 时丢弃。

Redis 成功缓冲项在 Doris 确认后删除是队列清理，不违反正式日志保留要求。stream 不设置 MAXLEN 自动裁剪；运行 Redis 必须禁用会逐出日志的 maxmemory 策略，并启用与部署风险匹配的 AOF/复制。日志量大时与 run-state Redis 实例隔离。

永久 schema/权限拒绝不自动丢批次或跳过 poison record：保持 pending、退避并持续输出 ERROR，等待修复表/权限或运维介入。这样不会为绕过单条错误而静默扩大丢失窗口。

### D8：可靠性合同与可观测性

本设计的目标是“故障时少丢且可发现”，不是绝对零丢失：

| 阶段/故障 | 结果 |
| --- | --- |
| 事件尚未 `XADD`，进程崩溃或 Redis 有界超时 | 可能丢失；输出 WARN 并增加丢弃计数 |
| 已成功 `XADD`，Doris 临时不可用 | 不主动丢弃；保留 pending/新事件并重试 |
| Stream Load 结果未知或消费者崩溃 | 至少一次重试；Doris 按 event 唯一键去重 |
| Redis 主机在异步持久化/复制窗口内宕机 | 仍可能丢失最近事件；由 AOF、复制与独立实例降低概率 |
| Doris 永久拒绝、表或权限错误 | 不自动丢弃；持续 ERROR，积压等待运维修复 |
| local 队列未落盘、磁盘满或强制 kill | 可能丢失；批量 Sync、final drain 和 ERROR 降低并暴露风险 |
| Redis/本地待写队列达到明确容量边界 | 保护 turn，丢弃新事件并输出高优先级 ERROR；不得静默覆盖旧正式日志 |

不新增外部 metrics 服务。recorder/flusher 维护进程内计数并以结构化 WARN/ERROR 输出 `dropped_events`、`flush_failures`、`pending_entries`、批次 ID、label 和错误分类；runbook 使用 Redis `XINFO` / `XPENDING` 与 Doris load 状态核查积压。告警平台如何采集这些日志属于部署侧配置。

所有 capture/enqueue 使用脱离请求取消的短上下文，避免客户端断开时丢掉已经产生的终态；但超时仍只影响日志，不影响 turn。

## Risks / Trade-offs

- [全文与永不清理导致存储持续增长] → 提供 Doris/本地容量估算与监控 runbook；部署侧制定备份和人工扩容策略，不擅自增加 TTL。
- [每个 LLM round 重复完整历史造成写放大] → 不写 token chunk，批写按字节触发；以真实会话测量日增量后再决定是否引入内容寻址去重，首版不增加该复杂度。
- [Redis 积压影响 run 状态] → 大量部署使用独立 Redis、noeviction 和积压告警；达到边界时优先保护 turn 并明确记录丢弃。
- [唯一键 merge-on-write 增加写放大] → 通过不记录 chunk、合理攒批和压测控制；只有实测证明需要时才重新评估 Duplicate。
- [多消费者恢复造成重复导入] → event 唯一键负责最终去重；pending 优先、稳定 label 和有序批次减少重复网络/存储工作。
- [工具全文含秘密或个人数据] → 本地最小文件权限、Doris 独立账号与查询授权；凭据字段和图片 base64 仍禁止入库。
- [两个 LLM 协议指标口径漂移] → 共享事件构造器与协议映射测试，覆盖无正文、tool-only、无 usage、取消和 idle timeout。
- [隐藏注入点遗漏导致轨迹不完整] → 在消息实际变更点埋点，并用实发 request 作为最终 ground truth；集成测试覆盖 memory、runtime status、compaction 和隐藏纠正。
- [永久错误造成队列持续增长] → 不自动跳过错数据；持续 ERROR、明确 pending 数和 runbook 修复步骤，避免静默丢失。

## Migration Plan

1. 在 Doris 4.1.0 手工创建数据库、最小权限账号和 `session_event_log`，验证自动分区、唯一键去重和 Stream Load。
2. 为 Doris 缓冲配置 Redis AOF、复制/noeviction、容量与 pending 检查；大数据量部署使用独立实例。
3. 发布 agent/Nacos `session_logging` 配置并重启。未配置时进入 `local`，新 raw 日志写本地而不再写 MySQL；选择 Doris 前必须完成前两步。
4. 用交互 turn、工具 turn、子 Agent、compaction、内部调用、取消和 Doris 停写恢复做验收，再检查本地文件或 Doris 去重/回放顺序。
5. 历史 `llm_raw_log` 保持只读留存，不回填、不删表。业务表和现有历史接口不变。

回滚时先停止新 turn admission 并尽量排空 Doris pending；随后移除新配置节再回滚二进制，因为旧版本会拒绝未知配置。旧二进制恢复原 MySQL raw capture。未排空的 stream 保留给新版本后续消费；已经写入的本地/Doris 正式日志不删除。紧急回滚可保留 pending 后直接执行，但必须在 runbook 中记录待恢复积压。

## Open Questions

- 需要以预期 turns/day、平均请求/响应大小和工具结果分布形成生产容量基线；这不阻塞提案，但阻塞生产 Doris 后端启用。

### 2026-12-10 实施验证边界

- 单元、race、真实 handler + orchestration 的 local/Doris 链路、并行子 Agent、memory recall 和 mid-turn compaction 集成场景均已覆盖；真实 Redis 7 的一次性容器验证了多消费者、pending 接管、成功后清理和 Doris 首次 503 后恢复。
- 当前环境只有 Doris FE/BE 4.1.2 镜像，且 Docker Hub 拉取 4.1.0 超时。为保持版本合同可信，不把 4.1.2 或 HTTP 假件结果写成 Doris 4.1.0 实测；任务 6.2、6.4、8.2 仍需在目标版本执行 DDL、重复导入、停写恢复和全文压测后才能勾选。

### 2026-12-11 真实环境验证裁定

- 用户明确指定用本地 Doris 4.1.2 镜像完成剩余验证，并确认复用现有 Redis 8.8.0 的 DB 15，而不是另起 Redis 7。实际命令、结果和这个版本边界均记录在 `docs/session-audit-logging.md`，不得表述为 Doris 4.1.0 或本轮 Redis 7 实测。
- 真实用例覆盖 DDL/自动日分区/毫秒/NULL/长全文/重复 event、BE 停写恢复、重复导入、新 consumer 的 30 秒 pending 接管、永久表错误和已提交但结果未知的重试。
- 实测促成四处最小修正：Stream Load 改为 PUT；自动分区改为 `date_trunc(event_time, 'day')`；`Label Already Exists + ExistingJobStatus=FINISHED` 作为明确成功；runbook 增加 BE STRING 软上限要求。三轮全文压测后保留 5 秒 / 500 条 / 32 MiB。
