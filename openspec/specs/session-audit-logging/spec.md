# session-audit-logging Specification

## Purpose

为 agent 的交互式与 scheduled turn 提供默认常开、与主执行路径隔离的统一会话审计事件记录，完整保留用户输入、上下文变化、LLM 请求与终态、工具执行、时间与 token 指标以及 turn 结果。事件按配置永久写入本地 JSONL，或经 Redis Streams 可靠缓冲写入 Doris 4.1.0，并保持业务消息、工具调用、用量和会话删除语义不变。

## Requirements

### Requirement: 后端配置与服务边界

系统 SHALL 提供 agent 专用的 `session_logging` 配置节，`backend` 仅接受 `local` 或 `doris`，省略整个配置节或 backend 时默认 `local`。Doris 后端 SHALL 要求 FE HTTP(S) endpoint、database、username 和 password 完整且非空，表名固定为 `session_event_log`。系统 MUST NOT 提供正式日志启用开关、保留期或自动清理配置。

该配置节 SHALL 遵循现有 per-service ownership：api 配置中出现时拒绝加载。配置语法或 backend 错误 SHALL 在启动前失败并脱敏秘密；Doris 暂时不可达 SHALL NOT 阻止 agent 启动，后续记录进入 Redis 待写缓冲。

#### Scenario: 无新配置使用本地后端

- **WHEN** 既有 agent 配置不含 `session_logging`
- **THEN** 配置加载成功，会话审计日志默认写入 local 后端

#### Scenario: Doris 配置不完整

- **WHEN** `session_logging.backend=doris` 但 endpoint、database、username 或 password 任一缺失
- **THEN** agent 配置加载失败，错误指出缺失字段且不泄露 password

#### Scenario: API 配置出现 agent 专用节

- **WHEN** api 配置包含 `session_logging`
- **THEN** 配置加载按现有 role-section 规则失败，而不是静默接受

#### Scenario: Doris 启动时不可达

- **WHEN** Doris 配置合法但 FE 在 agent 启动时不可达
- **THEN** agent 仍可启动并接收 turn，审计记录进入 Redis Streams 等待后续写入

### Requirement: 统一事件身份与执行层级

系统 SHALL 为 local 与 Doris 后端使用同一版本化事件合同。每条事件 MUST 包含 `schema_version`、UUID `event_id`、`event_type`、UTC `event_time`、`event_seq`、`user_id`、`session_id`、`trace_id` 和 `source`，并按适用性携带 `agent`、`agent_run_id`、`parent_run_id`、`round_no`、`step_no`、`call_seq`、`call_id` 与 `tool_call_id`。

`event_seq` SHALL 由并发安全的 turn recorder 单调分配；`call_seq` SHALL 标识 turn 内 LLM 调用顺序，同一调用的请求与终态事件共享 `call_id` 和 `call_seq`。`round_no` 与 `step_no` SHALL 仅在各自 agent run 内解释，动态子 Agent 并行时不得伪造全局 round 顺序。

#### Scenario: 一次 LLM 调用的事件关联

- **WHEN** 某 Agent 发起一次 LLM 请求并收到终态
- **THEN** 请求与终态事件具有相同 `trace_id`、`call_id` 和 `call_seq`，但具有不同且唯一的 `event_id` / `event_seq`

#### Scenario: 并行子 Agent 的层级归属

- **WHEN** 一个 turn 并行执行多个子 Agent，各自存在 round 1
- **THEN** 事件通过不同 `agent_run_id` 区分，各自 round 1 不被合并为全局同一轮，且保留 `parent_run_id`

#### Scenario: 两个后端语义一致

- **WHEN** 同一事件分别由 local 与 Doris 后端处理
- **THEN** 两者的身份、顺序、状态、指标和全文载荷字段具有相同语义，不以后端差异改变事件含义

### Requirement: Turn、用户提问与最终回答记录

系统 SHALL 为每个已接纳并开始执行的交互式或 scheduled turn 产生 `turn_started` 与至多一个 `turn_finished` 事件，并记录完整用户提问、最终回答、turn 状态、非敏感有效配置、模型轮次/步骤、工具调用次数和聚合 token 用量。尚未形成有效 turn 的认证或请求解析失败 SHALL 继续由应用日志处理，不伪造 session 审计事件。

`turn_finished` 的 `request_status` SHALL 区分 `completed`、`failed`、`cancelled` 和 `timeout`。turn 的工具统计 SHALL 区分模型返回调用数与实际执行成功数；没有最终正文或没有有效 usage 时 SHALL 保留真实空值/缺失误差，不补造回答或 token。

#### Scenario: 正常 turn

- **WHEN** 用户提问后模型直接给出最终回答且没有工具调用
- **THEN** 日志依次包含 turn 开始、完整用户消息、LLM 请求/响应和 turn 完成事件，完成事件包含最终回答、`completed` 状态和为零的工具次数

#### Scenario: 多轮工具 turn

- **WHEN** 一个 turn 经历多个模型轮次与工具调用后完成
- **THEN** turn 完成事件记录总轮次、步骤、模型返回工具调用总数、执行成功数和各已上报 token 的聚合值，同时每个中间过程仍可独立关联

#### Scenario: 取消或失败

- **WHEN** turn 被取消、超时或以错误结束
- **THEN** 系统尝试写入唯一 `turn_finished`，状态分别为 `cancelled`、`timeout` 或 `failed`，并保留已产生的部分内容与用量，不伪报 completed

### Requirement: 上下文注入与压缩轨迹

系统 SHALL 在实际改变模型上下文的位置产生 `context_injected` 或 `context_compacted` 事件，记录来源、动作、完整注入/摘要内容、目标消息位置和可用的 token 估算。来源 SHALL 至少覆盖 system prompt、恢复历史、memory recall、runtime status、工具结果、compaction summary 与隐藏纠正/指令。

每次 LLM 请求的完整实发 messages SHALL 作为最终上下文事实来源；注入轨迹 SHALL 解释其来源与变化，而不是仅通过相邻请求 diff 猜测。隐藏上下文 MUST 只进入审计后端，不得因此进入客户端 SSE。

#### Scenario: Memory recall 注入

- **WHEN** turn preamble 注入 memory recall 工具对
- **THEN** 日志记录来源为 memory recall 的完整注入内容、顺序和目标位置，后续实发 LLM 请求也包含相同内容

#### Scenario: Turn 中 compaction

- **WHEN** 上下文压力触发 mid-turn compaction 并重建消息
- **THEN** 日志记录压缩动作、触发原因、完整摘要和保留/替换范围，压缩后的下一次实发请求可与该轨迹关联

#### Scenario: 隐藏运行时状态

- **WHEN** runtime status 或隐藏纠正指令被注入模型上下文
- **THEN** 审计日志记录其全文和来源，但客户端事件序列不新增该内容

### Requirement: 全部 LLM 调用与内部用途全文记录

系统 SHALL 对所有经过共享 `LLMClient.StreamChat` 边界的调用产生 `llm_request` 以及一个 `llm_response` 或 `llm_error` 事件，包括主循环、重试、length continuation、round-cap wrap-up、根/子 Agent、compaction、title、artifact intent、follow-ups 和 webfetch digest。

请求事件 MUST 在网络调用前捕获实发完整参数；终态事件 MUST 保存完整聚合正文、reasoning、工具调用或错误 payload。系统 MUST NOT 为 token/SSE chunk 产生独立事件，MUST NOT 截断内部调用或其全文载荷。每次调用 SHALL 带 `purpose`；无法分类的内部调用使用 `unspecified`，不得因未分类而省略记录。

这些审计记录 SHALL NOT 改变临时步骤不写入 `messages` / `tool_calls`、不进入后续模型上下文的既有规则。

#### Scenario: 主模型调用不记录 chunk

- **WHEN** 一次成功流式调用收到多个正文与工具参数分片
- **THEN** 日志仅包含一个请求事件和一个缝合后的响应事件，不含逐 token/chunk 事件，响应保留全部聚合内容

#### Scenario: Follow-ups 内部调用

- **WHEN** 回合末运行 follow-ups 模型步骤
- **THEN** 审计后端保存该请求和响应全文并标记 `purpose=follow_ups`，但 `messages`、`tool_calls` 与后续模型上下文仍无该临时工具对

#### Scenario: 内部摘要或标题调用

- **WHEN** compaction、title 或其他内部功能调用共享 LLM 边界
- **THEN** 请求/响应全文、归属 ID、模型和用途均被记录，不因不是用户可见回答而省略

### Requirement: LLM 时间指标与吞吐量

系统 SHALL 为每次 LLM 调用记录 `start_time`、`end_time`、`duration_ms`，并在出现有效输出时记录 `first_output_time`、`ttft_ms`、`generation_ms` 和 `tokens_per_second`。

首个有效输出 SHALL 指首个非空 content、reasoning 或 tool-call delta，不得使用 keepalive、空帧或 role-only 帧。指标 SHALL 按以下口径计算：`duration_ms=end-start`、`ttft_ms=first_output-start`、`generation_ms=end-first_output`、`tokens_per_second=output_tokens/(generation_ms/1000)`。耗时计算 SHALL 使用单调时钟差，事件内部与 local JSONL 的序列化时间使用 UTC 毫秒；Doris `DATETIME` 字段 SHALL 写入同一时刻的固定 UTC+8 墙钟时间。

没有有效输出、provider 未提供输出 token 或生成分母为零时，对应不可计算字段 SHALL 为 `NULL`，不得写零冒充观测值。Chat Completions 与 Responses SHALL 使用相同口径。

#### Scenario: 正常正文流

- **WHEN** 请求开始 1 秒后出现首个正文 delta，并在开始 5 秒后正常结束，provider 报告 800 输出 token
- **THEN** `ttft_ms=1000`、`duration_ms=5000`、`generation_ms=4000`，吞吐量为 200 token/s

#### Scenario: Tool-only 响应

- **WHEN** 模型没有正文但发出非空 tool-call 参数 delta
- **THEN** 首个工具参数 delta 确定首输出时间，调用仍具有 TTFT、生成耗时和可计算时的吞吐量

#### Scenario: 无有效输出的失败

- **WHEN** 网关在返回任何有效输出前失败
- **THEN** 日志保留开始/结束时间和总时长，TTFT、生成耗时与吞吐量为 NULL，错误事件记录真实失败状态

### Requirement: 请求状态、配置与 token 用量

每次 LLM 终态事件 SHALL 记录 `request_status`、原始 `finish_reason`、HTTP 状态（适用时）、模型、协议、reasoning effort、输出/上下文预算、output format、工具名称和重试/超时等非敏感有效配置。系统 MUST NOT 将 `finish_reason=tool_calls` 误判为整个 turn 完成，也不得把 `length` 等同于网络失败。

用量字段 SHALL 包含输入、缓存读取、输出、reasoning 和总 token，优先取 provider 实际返回值。Chat Completions 与 Responses 的缓存读取详情 SHALL 映射到统一 `cache_read_tokens`。provider 未上报的指标 SHALL 为 NULL；turn 聚合存在任何缺失时 SHALL 标记 `usage_complete=false`，不得把缺失缓存读取误报为零。

#### Scenario: 带缓存读取的 Chat Completions 调用

- **WHEN** provider 返回 prompt tokens、prompt cached tokens、completion tokens 和总 token
- **THEN** 日志分别记录输入、缓存读取、输出和总量，且不改变既有 `turn_usage` 的权威 JSON 形状

#### Scenario: Responses 用量映射

- **WHEN** Responses 协议返回 input/output 及 cached input details
- **THEN** 统一事件中的输入、输出和缓存读取与 Chat Completions 具有相同语义

#### Scenario: 网关省略缓存指标

- **WHEN** 响应没有 cached-token details
- **THEN** 该 LLM 事件的缓存读取为 NULL，turn 聚合标记用量不完整，而不是记录确定的零缓存读取

#### Scenario: 工具调用响应状态

- **WHEN** LLM 正常结束且 `finish_reason=tool_calls`
- **THEN** 该请求 `request_status=completed`，其工具调用数按响应实际调用记录，turn 是否完成由后续执行结果单独决定

### Requirement: 工具调用全文、结果与耗时

系统 SHALL 为根/子 Agent 的普通注册表工具、动态子 Agent 和被拦截内部工具产生关联的 `tool_call` 与 `tool_result` 审计事件，记录完整参数、最终返回给模型的完整结果、工具名、开始/结束时间、耗时和成功/失败/取消/超时状态。全文保存 SHALL NOT 使用现有 zap `args_preview` 的截断规则。

耗时 SHALL 覆盖实际派发、超时包装和子 Agent 执行的完整区间。并行工具 SHALL 各自计时并共享 turn/recorder 身份，不得互相覆盖结果。工具不存在、参数错误、执行错误和超时 SHALL 记录真实结果或错误，不得伪报成功。

#### Scenario: 注册表工具成功

- **WHEN** 普通工具接收 JSON 参数并返回完整 JSON 结果
- **THEN** 审计日志保存未截断的参数与结果、独立耗时、tool_call_id 和成功状态，现有 zap 摘要日志行为不变

#### Scenario: 并行工具调用

- **WHEN** 同一模型响应并行派发多个工具
- **THEN** 每个工具具有独立开始/结束时间、结果和状态，事件可按 event_seq 排序且不会丢失对应关系

#### Scenario: 动态子 Agent 与内部工具

- **WHEN** 调用 spawn、clarification、cite_sources 或其他被 Agent 层拦截的工具
- **THEN** 审计后端仍保存其完整输入和最终工具结果及耗时，不要求它们经过 `Registry.Call`

#### Scenario: 工具超时或失败

- **WHEN** 工具返回错误、被取消或达到执行超时
- **THEN** 终态审计事件包含真实错误/结果、完整已确定输出和耗时，状态分别反映失败、取消或超时

### Requirement: 本地 JSONL 文件布局与永久保留

local 后端 SHALL 将每个 turn 写入 `<data-dir>/logs/sessions/<user_id>/<session_id>/<trace_id>.jsonl`，一行一个完整 JSON 事件。同一 turn 重试写入时 SHALL 使用追加模式，不覆盖既有事件；不同 turn MUST NOT 共享一个持续增长的 session 文件。

路径段 SHALL 经过现有 UUID 约束验证或安全的单段编码，拒绝路径分隔符、`.` 和 `..`。目录权限 SHALL 为 `0700`，文件权限 SHALL 为 `0600`。正式本地日志 MUST NOT 使用 lumberjack、TTL、压缩归档、滚动删除或后台清理。

后台 writer SHALL 批量写入并 Sync，优雅停机执行有界 final drain。写入失败或磁盘满 SHALL 输出错误并计入丢弃/失败计数，不得改变 turn 结果。

#### Scenario: 同一会话两个 turn

- **WHEN** 同一用户同一会话依次执行两个 turn
- **THEN** 两个 trace 各自形成独立 JSONL 文件，均位于该 user/session 目录，内容按 event_seq 可重放

#### Scenario: 路径穿越输入

- **WHEN** 日志身份包含路径分隔符或 `..` 且不满足安全 ID 约束
- **THEN** writer 拒绝该路径并记录错误，不得在 logs/sessions 外创建文件

#### Scenario: 长期运行

- **WHEN** 本地正式日志跨越应用日志滚动周期并长期积累
- **THEN** session JSONL 不因大小、年龄或备份数量被自动删除

### Requirement: Doris 4.1.0 事件表与永久保留

系统 SHALL 提供面向 Doris 4.1.0 的 `session_event_log` 建表 SQL 和手工执行 runbook，应用 MUST NOT 自动建表或改表。该表 SHALL 使用 Unique Key merge-on-write 对 `(session_id, event_time, event_id)` 做幂等，按 `event_time` 自动创建日级 RANGE 分区，并按 `session_id` HASH 分桶；同一事件重投 MUST 最终仅保留一个逻辑行。

表 SHALL 将常用关联、状态、配置、时间、吞吐、token 和工具次数据物化为可空列，并以 `STRING` 保存完整正文及 JSON 载荷。时间精度 SHALL 为毫秒，耗时/token 使用 64 位整数，吞吐量使用浮点列。Doris 的四个时间列 SHALL 使用固定 UTC+8 墙钟时间，不依赖写入进程或容器的本地时区；这只是存储编码转换，不改变事件代表的绝对时刻。首版 MUST NOT 依赖任意工具 JSON 的 VARIANT 子列进行查询。

Doris DDL MUST NOT 配置历史分区自动 drop、TTL 或正式日志清理任务，不得建立会话外键。DDL MUST NOT 混入现有 MySQL sequential migrations。

#### Scenario: 同一事件重试导入

- **WHEN** 具有相同 session_id、event_time 和 event_id 的事件因未知写入结果再次 Stream Load
- **THEN** Doris 最终仅保留一个逻辑事件，工具次数和 token 聚合不因重试翻倍

#### Scenario: 新日期事件自动建分区

- **WHEN** 一条事件携带尚无对应分区的新日期 event_time
- **THEN** Doris 4.1.0 自动创建对应日分区并接收事件，无需应用执行建分区 DDL

#### Scenario: 会话删除与长期保留

- **WHEN** 对应业务会话被删除或日志跨越任何分区管理周期
- **THEN** Doris 正式日志仍保留，没有外键级联、TTL 或自动历史分区删除

### Requirement: Redis Streams 攒批与 Doris 幂等确认

Doris 后端 SHALL 先以有界超时把完整事件 `XADD` 到固定 Redis Stream，再由 consumer group 按时间、条数和字节数三触发组成有序批次，通过 `read_json_by_line` 的 Stream Load 写入。初始常量 SHALL 为 5 秒、500 条或 32 MiB 先到者触发；单个超批事件 SHALL 单独发送且不得截断。

只有 Doris 明确接受并使数据可见后，writer SHALL 才 `XACK` 并删除已成功的缓冲项。连接失败、5xx、限流、publish timeout、结果未知或消费者退出 MUST NOT 导致主动丢弃未确认事件；系统 SHALL 退避重试并保留/恢复 pending。立即重试 SHALL 使用稳定 label，模糊结果不得直接换 label 造成无控制重复；最终幂等由事件唯一键保证。

消费者 SHALL 优先处理 pending，并以 `XAUTOCLAIM` 恢复其他已退出消费者的超时 pending。优雅停机 SHALL 停止读取新事件并执行有界 final flush，失败项保持 pending。stream MUST NOT 使用 MAXLEN 自动裁剪待写记录。

#### Scenario: 定时与批量触发

- **WHEN** 缓冲在 5 秒内未达到条数/字节阈值，或任一阈值提前达到
- **THEN** 前者在 ticker 到期时写入，后者提前写入；单条超批事件独立发送且全文不截断

#### Scenario: Doris 临时故障

- **WHEN** 已 XADD 的事件因 Doris 连接失败或 5xx 写入失败
- **THEN** 记录保持未 ack，flusher 退避后重试，turn 与后续 SSE 不受写库失败影响

#### Scenario: 写入结果未知后恢复

- **WHEN** Stream Load 在 Doris 可能已接受后发生网络超时，消费者随后恢复
- **THEN** 系统保留并重试原事件，Doris 通过事件唯一键避免重复逻辑行

#### Scenario: 消费者崩溃恢复

- **WHEN** 消费者在读取批次后、ack 前退出，另一消费者接管
- **THEN** pending 通过恢复机制重新进入写入流程，未确认事件不会因原消费者退出被删除

#### Scenario: 永久拒绝不静默丢弃

- **WHEN** Doris 因表结构、权限或数据合同持续拒绝批次
- **THEN** 系统保持未 ack、持续输出 ERROR 并等待运维修复，不自动跳过、删除或标记成功

### Requirement: 主路径隔离与剩余丢失窗口可观测

日志采集、序列化、入队、文件写入与 Doris 写入 SHALL 作为观测旁路执行，任何失败 MUST NOT 改变模型请求、工具结果、SSE、`messages`、`tool_calls` 或 `turn_usage` 的行为。终态捕获 SHALL 使用脱离客户端取消的短有界上下文，避免客户端断开导致可产生的终态被主动省略。

系统 SHALL 区分并输出以下风险：入队前失败、待写队列容量耗尽、本地写入失败、Doris 临时失败、永久拒绝和 final drain 未完成。recorder/flusher SHALL 维护并输出 `dropped_events`、`flush_failures` 与 `pending_entries` 计数及关联 ID/label/错误分类；不得通过 session logger 自身递归记录这些错误。

系统 MUST NOT 宣称绝对不丢：入队前进程崩溃、Redis 异步持久化/复制窗口、本地未落盘队列和磁盘故障仍可能丢失。成功 XADD 后，在 Redis 仍保留记录的前提下，Doris 临时故障 SHALL 只造成延迟或至少一次重试，不得由 writer 主动丢记录。

#### Scenario: Redis 入队失败

- **WHEN** Doris 后端在有界超时内无法 XADD
- **THEN** 当条事件被丢弃、丢弃计数增加并输出 WARN/ERROR，模型调用和整个 turn 继续，结果与日志写入成功时一致

#### Scenario: 客户端在模型终态附近断开

- **WHEN** 客户端取消请求而模型客户端已聚合出部分响应或错误
- **THEN** 日志捕获使用脱离请求取消的短上下文尝试写入，turn 的取消语义保持不变

#### Scenario: 优雅停机无法排空

- **WHEN** final drain 到期仍有 Redis pending 或本地未写事件
- **THEN** 系统输出包含剩余数量的错误；Redis 未确认项保持待恢复，不伪报已写入

#### Scenario: 待写容量达到边界

- **WHEN** 有界待写队列已满或 Redis 无法继续接收日志
- **THEN** 系统优先保护 turn，丢弃新事件并以高优先级错误暴露数量，不覆盖或删除已经落盘的正式日志

### Requirement: 全文日志安全与业务持久化边界

全文审计 SHALL 保留现有 base64 图片脱敏占位，并禁止写入 API key、Authorization、DSN、Redis/Doris 密码和用户 LLM token。完整工具结果按用户确认保存，不因可能包含用户文件内容而自行截断；部署 SHALL 通过本地权限与 Doris 最小权限账号保护这些敏感日志。

新能力 SHALL 只接管观测与取证日志。`messages`、`tool_calls`、`turn_usage` 的写入、查询、缓存、会话删除和权威 JSON 形状 MUST 保持不变，历史 MySQL `llm_raw_log` MUST 保留且不得自动清理或强制回填。

#### Scenario: 实发请求包含图片和凭据配置

- **WHEN** 捕获带 base64 图片的实发请求且运行配置含模型/Doris 凭据
- **THEN** 日志中图片为既有结构化脱敏占位，配置允许列表不含任何凭据或认证头

#### Scenario: 工具全文含用户文件内容

- **WHEN** 工具结果完整返回用户文件或外部服务正文
- **THEN** 审计后端保存全文，本地文件权限为 0600，Doris 仅授权账号可读，且不因此写回业务消息表之外的任何客户端通道

#### Scenario: 业务会话删除

- **WHEN** 用户删除业务会话
- **THEN** 既有业务表仍按原规则处理，新本地/Doris 审计日志和历史 llm_raw_log 均继续保留
