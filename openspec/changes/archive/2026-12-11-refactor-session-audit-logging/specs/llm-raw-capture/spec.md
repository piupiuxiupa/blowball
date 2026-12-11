## MODIFIED Requirements

### Requirement: 每次 LLM 调用的原始记录含请求与终态行

系统 SHALL 在每次 LLM 调用（所有经由 `LLMClient.StreamChat` 的调用方：各 agent 的 tool-calling 主循环（根与动态子代理）、重试、length continuation、round-cap 收尾轮、compaction、title、artifact intent、follow-ups、webfetch digest）产生 `event_type=llm_request` 事件（调用发起前捕获）以及 `event_type=llm_response` 或 `event_type=llm_error` 终态事件。系统 MUST NOT 为 token 或 SSE chunk 产生独立审计事件。

同一调用的事件 MUST 共享 `call_id` 与 turn 内 `call_seq`，并携带 `trace_id`、`session_id`、`user_id`、`agent`、适用的 agent run/round/step、`model` 和调用 `purpose`。事件顺序由统一 `event_seq` 确定；新事件不再依赖旧 MySQL 的 `frame_index` 或进程级 `seq` 进行回放。捕获与持久化可靠性 SHALL 遵循 `session-audit-logging`，不得因存储后端变化补造未发生的终态。

#### Scenario: 成功的流式调用

- **WHEN** 一次 `StreamChat` 调用正常完成，网关发送 N 个 SSE chunk 并正常结束
- **THEN** 产生一个 `llm_request` 与一个完整 `llm_response` 事件，二者共享 `call_id` / `call_seq`，无论 N 为多少都不产生 token/chunk 事件

#### Scenario: 调用中途进程崩溃

- **WHEN** `StreamChat` 发起请求后、流结束前进程崩溃
- **THEN** 已成功交给持久化后端的请求事件按后端可靠性合同保留，系统不补造终态事件，也不为崩溃前已到达的帧产生 chunk 事件

#### Scenario: 调用失败（网关错误）

- **WHEN** 网关返回非 2xx（如 400/500）导致流失败
- **THEN** 产生 `llm_request` 和 `llm_error`；错误事件的 `http_status` 为网关状态码，完整 error payload 为网关原始错误 body（不可得时为 error string）

#### Scenario: 内部调用的归属与用途

- **WHEN** round-cap 收尾、title、compaction、follow-ups 或其他内部步骤调用 LLM
- **THEN** 事件保留触发它们的 session/trace/user/agent 归属，并以 `purpose` 区分用途；未识别用途使用 `unspecified`，不得省略全文记录

### Requirement: 原始 payload 保真入库

`llm_request` 事件的 `request_json` MUST 为实际发送的完整请求 JSON（messages、tools、全部参数），在 params 组装完成后捕获，而非重建近似。唯一例外：`image_url` content part 中的 base64 数据 URL MUST 在捕获前替换为结构化脱敏占位 `{"type":"image_url_redacted","mime":...,"bytes":...,"sha256":...,"attachment_id":...}`，文本 part 与其余字段原样保留。

`llm_response` 事件的 `response_json` MUST 为由流式分片缝合重构的完整响应等价 JSON，保留聚合结构（内容、tool_calls、finish_reason、usage、reasoning 及网关扩展字段）；`llm_error` 保存完整错误 payload。local JSONL 与 Doris `STRING` 字段 MUST NOT 压缩或截断这些全文（图片字段级脱敏不属于截断）。系统 MUST NOT 产生新的 chunk 事件；历史 MySQL `kind=chunk` 行 SHALL 继续按旧结构读取。

#### Scenario: 请求侧为实发全量

- **WHEN** 一次带工具与思维参数的调用被捕获
- **THEN** `request_json` 可解析出与实发协议参数一致的 messages、tools 与参数字段，且正文没有被预览长度截断

#### Scenario: 图片 part 脱敏

- **WHEN** 一次调用的 user 消息携带 `image_url` base64 content part
- **THEN** 请求载荷中的该 part 为 `image_url_redacted` 结构（含 mime、原字节数、sha256、attachment_id），不包含 base64 数据；同消息文本 part 与相邻字段字节原样

#### Scenario: 响应侧含扩展字段

- **WHEN** 网关在流中返回 usage 或扩展字段
- **THEN** 缝合响应保留聚合后的该字段，不因现有 `LLMResponse` 结构体未承载而丢失

#### Scenario: 历史 chunk 数据仍可读

- **WHEN** 运维查询旧 MySQL `llm_raw_log` 中的历史 chunk 行
- **THEN** 旧 `kind` / `frame_index` / `raw` 含义保持不变，新链路不重写或删除这些历史行

### Requirement: 零配置默认常开

原始捕获 SHALL 默认启用，MUST NOT 提供启用开关、正式日志保留期或批参数配置项。既有配置不含 `session_logging` 时 SHALL 使用 `session-audit-logging` 的默认 local 后端并保持捕获常开；新增 backend 选择仅决定存储位置，不得关闭采集。批量阈值、stream/group 名称和重试节奏 SHALL 固化在实现中。

#### Scenario: 无配置部署

- **WHEN** 使用不含 `session_logging` 的既有 agent `config.yaml` 启动
- **THEN** 原始捕获自动生效并写入 local 会话日志，既有其他配置校验行为不变

#### Scenario: 选择 Doris 不引入额外开关

- **WHEN** 部署将 backend 配置为 doris
- **THEN** 同一捕获路径保持常开，只切换缓冲与存储后端，不需要也不存在第二个 raw-capture enable 开关

### Requirement: Watchdog abort is captured as an error row

When the LLM stream idle watchdog aborts a captured call, the sink SHALL emit an `event_type=llm_error` terminal audit event (not the partial `llm_response` event reserved for local context cancellation) with `http_status=0` and the typed error message as the full error payload — carrying the configured idle, frames received, and model so the gap remains diagnosable. The event MUST retain the call's `call_id` / `call_seq` and turn attribution. Local context cancellation SHALL continue to produce the partial `llm_response` event, unchanged.

The historical requirement name “error row” refers to the legacy MySQL representation; new deployments store the same terminal semantics as a session audit event in the selected backend.

#### Scenario: Idle-timeout abort produces an error event with diagnostics

- **WHEN** a captured streaming call is aborted by the idle watchdog
- **THEN** the call's terminal audit event is `llm_error` with `http_status=0` and a full error payload naming the idle timeout plus frames received and model; the call emits no token/chunk events

#### Scenario: Client disconnect remains a partial response event

- **WHEN** a captured streaming call ends because the caller's context was canceled
- **THEN** the call's final audit event is the stitched partial `llm_response`, with cancelled request status and no additional `llm_error` event

## REMOVED Requirements

### Requirement: write-behind 缓冲写入

**Reason**: Redis LIST + LPOP 与默认 MySQL 写入已被可配置会话审计日志取代；local 不使用 Redis，Doris 使用可恢复 pending 的 Redis Streams。

**Migration**: 使用 `session-audit-logging` 的后端路由、主路径隔离和可靠性要求。既有 `llm_raw:buffer` 在升级前按旧 flusher 排空；新事件不再写入该 LIST。

### Requirement: 批量落库触发与原子弹出

**Reason**: 原子弹出后写库失败会丢批次，不满足新链路的至少一次重试目标。

**Migration**: Doris 后端按 `session-audit-logging` 使用 Redis Streams consumer group、5 秒/500 条/32 MiB 三触发、Doris 确认后 ack、pending 恢复和事件唯一键幂等；local 后端由本地 writer 批量 Sync。

### Requirement: llm_raw_log 表结构与查询

**Reason**: 新产生的记录由 local JSONL 或 Doris `session_event_log` 承载，不再向 MySQL `llm_raw_log` 写入。

**Migration**: migration 011 与已有 `llm_raw_log` 表保持原样用于历史查询，不删除、不清空、不回填；新查询使用 `<trace_id>.jsonl` 或 Doris 事件表，统一字段与顺序见 `session-audit-logging`。
