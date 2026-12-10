# turn-run-lifecycle Specification

## Purpose

定义与发起 SSE 连接解耦的服务端 turn 生命周期能力：run 身份签发与下发（trace_id 即 run id，经 `X-Run-Id` 响应头与 `meta.run_id` 下发）、session 单活动 run 互斥（Redis 原子认领，忙时 409 SESSION_BUSY 或按 session-message-queue 入队）、按 run id 的取消端点与事件流恢复端点（重放 + live 续传）、Redis Stream 事件日志 + run 元数据 + 心跳的运行状态保存、进程崩溃的中断语义（心跳过期 → interrupted），以及终局后的保留窗口资源清理与优雅关闭取消。
## Requirements
### Requirement: Turn 执行独立于发起连接的生命周期

系统 SHALL 在与发起 HTTP 请求解耦的服务端上下文中执行 turn：SSE 连接断开（页面关闭、网络中断、客户端主动断流）SHALL NOT 取消或暂停 turn。turn SHALL 仅因以下原因终止：正常完成（done）、orchestrator 错误（error）、显式取消（cancel）或进程终止。

#### Scenario: 客户端断开后生成继续

- **WHEN** turn 流式输出进行中，发起 SSE 连接断开
- **THEN** turn 继续执行直到终局（done/error），断开后产生的事件继续写入该 run 的事件日志
- **AND** 该 turn 的消息持久化（`SaveMessagesBatch`）照常发生

#### Scenario: 断开后重连可看到全部输出

- **WHEN** 客户端断开后通过恢复端点重新 attach 同一 run
- **THEN** 客户端可回放断开期间错过的事件并继续接收 live 输出

### Requirement: Run 身份签发与下发

系统 SHALL 为每个被接受的消息请求签发 run id，其值 SHALL 等于该请求的 trace_id。run id SHALL 通过 `X-Run-Id` 响应头与首个 `agent_start` 事件的 `meta.run_id` 下发。

#### Scenario: 发起请求获得 run id

- **WHEN** 用户发送 POST /api/v1/sessions/:session_id/messages 且该 session 无运行中 turn
- **THEN** SSE 响应携带 `X-Run-Id` 头，值为该请求的 trace_id
- **AND** 首个 `agent_start` 事件的 `meta.run_id` 携带相同值

### Requirement: Session 单活动 run 互斥

系统 SHALL 以 Redis 原子认领（`SET session:{sid}:run {rid} NX`，带 TTL）保证一个 session 同时至多一个运行中 turn——该单槽不变量 SHALL NOT 因消息排队能力而改变（排队只改变忙时请求的去向，不改变互斥本身）。认领 TTL SHALL 固定为 30 分钟，由独立常量（`SessionClaimTTL`）定义，SHALL NOT 随 run-key 家族的兜底 TTL 调整而联动。运行期间系统 SHALL 随心跳周期性重臂认领 TTL（仅当认领仍指向本 run 时续期），使互斥存续跟随 turn 心跳：合法长 turn SHALL NOT 因 TTL 到期而提前失去互斥，认领 TTL 的兜底语义 SHALL 为「最后一次心跳后 30 分钟」。

认领失败（已有 holder）时：`messages.queue.enabled` 为 false（默认）SHALL 返回 409 `SESSION_BUSY` 且 body 携带当前运行中 turn 的 `run_id`；为 true SHALL 按 session-message-queue 能力将消息入队（无队列可用时不产生 409）。

认领 SHALL 在 turn 终局的**终局消息批次持久化完成后**释放（而非终局即刻释放）：终局批次指该 turn 的用户消息行（当发送时批次失败时）与全部 assistant 事件消息批。终局持久化 SHALL 在 turn goroutine 内同步执行，带有界超时与进程内退避重试；重试期间心跳 SHALL 持续维持（run 不得因持久化耗时被存活检测误判为死 run）。持久化预算耗尽后系统 SHALL 记录 ERROR 并继续终局释放（不得无限锁死 session）。认领 SHALL 在 turn 启动失败路径（如 orchestrator 构建失败）同样释放（该路径无消息批次，立即释放语义不变）。终局释放之后、turn goroutine 结束之前，系统 SHALL 按 session-message-queue 能力的接续驱动要求尝试接续队列队头（优雅停机时跳过，认领被占则推回队首）。

#### Scenario: 运行中 session 再发消息被拒（队列禁用）

- **WHEN** session 已有运行中 turn，`messages.queue.enabled` 为 false（默认），用户再向该 session POST 消息
- **THEN** 系统返回 HTTP 409，body 为 `{"error": {"code": "SESSION_BUSY", "message": ..., "run_id": "<当前 run id>"}}`
- **AND** 运行中 turn 不受影响

#### Scenario: 运行中 session 再发消息入队（队列启用）

- **WHEN** session 已有运行中 turn，`messages.queue.enabled` 为 true，用户再向该 session POST 消息
- **THEN** 消息按 session-message-queue 能力入队（认领单槽仍由运行中 turn 持有，请求不被 409 拒绝）

#### Scenario: turn 终局后 session 解锁

- **WHEN** 运行中 turn 到达终局（done/error/cancel）且终局消息批次持久化完成
- **THEN** `session:{sid}:run` 认领被释放；队列禁用时后续向该 session 的消息请求被正常接受，队列启用时队头消息被接续为下一轮
- **AND** 客户端观察到 `generating` 翻为 false 时（无接续或接续尚未认领的间隙），该 turn 的消息批次已 durable

#### Scenario: 终局持久化完成前认领不释放

- **WHEN** turn 已到达终局但终局消息批次尚未持久化（如存储退避重试中）
- **THEN** `session:{sid}:run` 认领仍被持有，新消息请求不得认领该会话的 run 槽（队列禁用时返回 409 `SESSION_BUSY`，启用时入队）
- **AND** persist 期间 run 心跳持续，attach 端不将该 run 判定为死 run

#### Scenario: 持久化预算耗尽后有界释放

- **WHEN** 终局持久化在有界预算（`turnPersistBudget` = 30s，至多 `turnPersistAttempts` = 3 次，退避 `turnPersistRetryBackoff` = 1s）内始终失败
- **THEN** 系统记录含批次规模的 ERROR 日志，随后执行终局释放（终态写入、claim 释放、retire）
- **AND** session 不会因存储故障被无限锁死

#### Scenario: turn 启动失败释放认领

- **WHEN** 消息请求已认领 session 但 turn 未成功启动（orchestrator 构建失败等）
- **THEN** 认领被释放，session 不会因失败请求被锁死
- **AND** 队列启用时释放后照常尝试接续队头

#### Scenario: Redis 认领不可达时降级放行

- **WHEN** 认领操作因 Redis 故障无法执行
- **THEN** 系统 WARN 后无锁执行该 turn（不拒绝请求），与消息持久化的直写降级一致；该 turn 的取消/恢复能力降级但生成不受影响
- **AND** 队列启用时入队原子操作同样不可用，按同一降级语义直接起轮

#### Scenario: 认领 TTL 独立于 run-key 兜底 TTL

- **WHEN** run-key 家族的 TTL 兜底基准值被调整（如本次提升至 1 小时）
- **THEN** 认领 TTL 保持 30 分钟不变，崩溃后的 session 兜底解锁时长不随之变化

#### Scenario: 长 turn 不因 TTL 到期提前失去互斥

- **WHEN** turn 运行超过 30 分钟且心跳持续（每 5 秒一次）
- **THEN** 认领 TTL 随心跳持续重臂，期间向该 session 的新消息不得认领 run 槽（队列禁用时返回 409 `SESSION_BUSY`，启用时入队）；turn 到达终局且终局批次持久化完成后认领被主动释放（不等待 TTL）

#### Scenario: 心跳重臂不延长他人认领

- **WHEN**某 run 的心跳重臂执行时，认领 key 已不指向该 run（已被释放、强制清除或被新 run 认领）
- **THEN** 重臂为 no-op，不延长其他 run 的认领

### Requirement: 按 run id 取消运行中 turn

系统 SHALL 提供取消端点（JWT 鉴权），接收 run id 并取消对应运行中请求、释放其资源。取消 SHALL 复用现有 interrupted-turn 持久化路径持久化部分输出。取消 SHALL 先校验 run 归属（meta 中的 user_id/session_id 与调用者匹配），不匹配返回 404。四种取消情形 SHALL 分别成立：本进程运行中（registry 直接 cancel）、其他副本运行中（写取消标志，运行侧在心跳周期内观察到并取消）、进程已死（心跳过期且状态仍为 running → 标记 interrupted 并强制清理、解锁 session）、排队中（状态为 queued → 按 session-message-queue 能力出队取消，终态 cancelled）。排队中的 run SHALL NOT 落入死 run 强清路径（其无心跳属正常状态）。取消运行中 turn SHALL NOT 终止该会话队列中的其余排队条目。

#### Scenario: 取消本进程运行中 turn

- **WHEN** 用户对运行中 turn 调用取消端点，且该 run 在当前进程 registry 中
- **THEN** turn 被取消，部分输出按 interrupted-turn 路径持久化
- **AND** run 状态置为 cancelled，session 认领释放

#### Scenario: 取消其他副本上的 turn

- **WHEN** 取消端点所在进程 registry 未命中该 run，但 run 心跳仍存活
- **THEN** 系统写入取消标志，运行该 turn 的进程在心跳周期内取消 turn，终态为 cancelled

#### Scenario: 清理死 run

- **WHEN** 取消端点发现 run 心跳已过期且状态仍为 running
- **THEN** run 状态标记为 interrupted，session 认领释放，相关 Redis key 清理

#### Scenario: 取消排队中的消息

- **WHEN** 用户对状态为 queued 的 run 调用取消端点
- **THEN** 队列条目被移除，run 状态置为 cancelled（不标记 interrupted）
- **AND** 该会话队列中其余条目不受影响

#### Scenario: 取消他人 run

- **WHEN** 用户调用的 run id 其 meta 归属（user_id/session_id）与调用者不匹配
- **THEN** 系统返回 HTTP 404，且 run 状态不变

### Requirement: 恢复端点重放并续传运行中 turn 的事件流

系统 SHALL 提供恢复端点 `GET /api/v1/sessions/:session_id/turns/:run_id/events`（JWT + 归属校验），以 SSE 返回该 run 的事件：先重放已有事件日志（从头，或从 `Last-Event-ID` 指定的事件之后），再追 live 输出直至终局。SSE 的 `id:` 行 SHALL 等于事件在 Redis Stream 中的 entry id。多个并发订阅（多标签页）SHALL 互不干扰。事件日志 SHALL 只含 agent 事件——用户消息行不进事件日志（`message` 为持久化 sentinel，不上 SSE）；重连侧的完整视图 SHALL 由历史读取（含该 turn 发送时已持久化的用户消息行，见 session-management / message-write-behind 能力）与事件重放共同构成。

#### Scenario: 重开会话自动恢复

- **WHEN** 用户重开一个存在运行中 turn 的 session 并 attach 其 run
- **THEN** 端点回放自开始以来的全部事件，随后继续推送 live 事件直到终局
- **AND** 客户端经历史读取可见该 turn 的用户消息行（发送时已持久化），与事件重放共同构成含用户提问与 agent 输出的完整视图

#### Scenario: Last-Event-ID 断点续传

- **WHEN** 客户端携带 `Last-Event-ID` attach
- **THEN** 端点从该事件之后继续推送，无事件丢失且无重复

#### Scenario: attach 已终局的 run

- **WHEN** run 已终局但仍处保留窗口内
- **THEN** 端点回放全部事件（含终局事件）后关闭流

#### Scenario: attach 超出保留窗口的 run

- **WHEN** run 的 Redis key 已被清理（保留窗口已过或从未存在）
- **THEN** 端点返回 HTTP 410，客户端回落普通历史读取

### Requirement: Run 事件日志与状态保存于 Redis

系统 SHALL 将 turn 的全部事件（含 `done` 终局事件）逐事件追加到 Redis Stream `run:{rid}:events`，并将 run 元数据（session_id、user_id、status、model、created_at）保存于 `run:{rid}:meta`。运行期间系统 SHALL 周期性刷新 run 心跳（`run:{rid}:alive`，短 TTL）。`run:{rid}:events` / `run:{rid}:meta` / `run:{rid}:cancel` SHALL 有 TTL 兜底，基准值为 1 小时，每次写入 SHALL 施加 ±10% 的随机抖动（实际 TTL 落在 54–66 分钟），以避免 key 齐步失效；活跃 run 的 TTL SHALL 由心跳周期性重臂（同样带抖动）使长 turn 不中途过期。Stream SHALL 有长度上限，事件追加失败 SHALL 仅告警、SHALL NOT 阻塞或中断 turn。心跳 key（`run:{rid}:alive`）的短 TTL SHALL 保持不变（15 秒），SHALL NOT 参与抖动。

#### Scenario: 事件逐条入日志且含终局

- **WHEN** turn 产生事件（token/tool_call/tool_result/agent_*/done）
- **THEN** 每个事件作为一条 Stream entry 追加到 `run:{rid}:events`，`done` 事件同样入日志

#### Scenario: Redis 追加失败不阻断 turn

- **WHEN** XADD 失败（Redis 暂不可用）
- **THEN** 系统记录 WARN 并继续 turn；turn 的消息持久化不受影响（该 turn 不可恢复续传）

#### Scenario: run key TTL 带抖动且不早于一小时基准的下限

- **WHEN** 任一写入点设置 `run:{rid}:events` / `run:{rid}:meta` / `run:{rid}:cancel` 的 TTL
- **THEN** 实际 TTL 为 1 小时基准叠加 ±10% 均匀抖动（54–66 分钟），同批创建的 key 过期时间相互错开

#### Scenario: 心跳重臂维持长 turn 存活

- **WHEN** turn 运行超过 TTL 基准值（>1 小时）
- **THEN** 心跳周期性重臂 events/meta 的 TTL，run 中途不过期；心跳 key 自身 TTL 保持 15 秒

### Requirement: 进程崩溃的中断语义

进程死亡时该进程上的运行中 turn SHALL 视为中断：事件日志保留可回放，run 状态 SHALL 由存活检测方（attach 端点或取消端点）在心跳过期后标记为 interrupted 并释放 session 认领；TTL 到期 SHALL 作为最终兜底解锁。

#### Scenario: attach 检测到死 run

- **WHEN** 客户端 attach 一个状态仍为 running 但心跳已过期的 run
- **THEN** 端点回放已入日志的事件后，合成携带 interrupted 错误信息的终局 `done` 事件并关流
- **AND** run 状态标记为 interrupted，session 认领释放

### Requirement: Run 资源清理与优雅关闭

turn 到达终局时系统 SHALL：先在 turn goroutine 内完成终局消息批次持久化（见 Session 单活动 run 互斥的时序要求，可含有界同步 drain 使 MySQL 在 claim 释放前持有该批），再将终态写入 meta、释放 session 认领、在固定保留窗口（60 秒）后清理 run 的事件日志与 meta（崩溃残留时由 1 小时基准 ±10% 抖动的 TTL 兜底）。进程优雅关闭时 SHALL 在有界时间内取消全部运行中 turn（各 turn 走 interrupted-turn 持久化路径），且停机等待 SHALL 覆盖各 turn 的终局持久化完成——不得依赖固定 sleep 启发式估测持久化 goroutine 的完成。

#### Scenario: 终局后的保留窗口与清理

- **WHEN** turn 到达终局且终局消息批次持久化完成
- **THEN** session 认领释放；run 事件日志保留 60 秒供晚到 attach，随后被清理

#### Scenario: 终局 drain 保证 MySQL 可见性

- **WHEN** 终局消息批次双写 Redis 成功后、claim 释放前
- **THEN** 系统执行一次有界（`turnEndDrainTimeout` = 5s）同步 drain，使该批在 MySQL 中落地
- **AND** drain 失败仅 WARN 并继续终局释放，由 flusher 周期兜底，不无限持锁

#### Scenario: 优雅关闭取消运行中 turn

- **WHEN** 进程收到关闭信号且存在运行中 turn
- **THEN** 系统在有界时间内逐个取消这些 turn，部分输出被持久化
- **AND** 停机等待持续到各 turn 的终局持久化完成（或停机上限），不使用固定 sleep 估测

#### Scenario: 崩溃残留 run 的事件可回放窗口不少于一小时

- **WHEN** 进程崩溃导致终局清理（Retire）未执行，`run:{rid}:events`/`run:{rid}:meta` 仅靠 TTL 兜底存续
- **THEN** 事件日志与 meta 至少存活约 54 分钟（抖动下限），期间 `GET turns/:run_id/events` 仍可回放、attach 仍可合成 interrupted 终局

### Requirement: Transport-independent shared Turn submission

系统 SHALL 提供不依赖 Gin、HTTP response writer 或 SSE 订阅者的内部 Turn 提交入口，使 HTTP 直接发起、会话队列接续和定时任务共用完整执行链路。共享链路 SHALL 包括会话及模型校验、历史恢复、记忆召回、上下文压缩、Run 生命周期、Agent/工具执行、事件消费、增量和终局持久化、用量、产物与取消。HTTP 解析、响应头和事件订阅 SHALL 留在传输适配层，不复制第二套 Agent 执行实现。

#### Scenario: Submit without an HTTP connection
- **WHEN** 受信任后台入口提交合法的用户、会话、文本和模型选择
- **THEN** Turn 可以完成整个生命周期，不需要构造 HTTP 请求或 SSE 客户端
- **AND** Hub 有独立 drainer，事件和终局持久化不会因无人订阅而阻塞

#### Scenario: Preserve interactive and queued behavior
- **WHEN** 重构后由 HTTP 直接发起或会话队列接续同一输入
- **THEN** 既有输入/附件校验、模型选择、FIFO、历史、标题、记忆、压缩、用量及持久化时序保持原有契约
- **AND** HTTP 的 trace_id、X-Run-Id 及事件重放语义保持不变

### Requirement: Stable headless Run identity and admission

后台提交 SHALL 接受持久化预留的稳定 Run 身份，并以相同身份写入 Run 状态、事件、消息关联及用量，不重新签发第二个 Run ID。后台 admission SHALL 原子尊重 session 活动认领和等待队列，忙时返回明确的未启动结果，SHALL NOT 套用交互请求在 Redis 故障时的无锁降级。后台执行 SHALL 使用任务启动 fence 阻止失效或已撤权的领取者启动。

#### Scenario: Submit a preallocated Run identity
- **WHEN** 定时触发携带已保存的 Run ID 提交
- **THEN** 执行、事件及用量使用该稳定身份，用户可经既有 Run 取消/事件端点访问已发布的 Run

#### Scenario: Reject busy or unconfirmed admission
- **WHEN** 后台目标会话有运行/等待消息，或 Redis 互斥无法确认
- **THEN** 不启动 Agent，不抢占队列；忙时返回未启动结果，存储故障仅允许安全的有界重试
- **AND** HTTP 交互请求的既有 admission 和故障降级不变

#### Scenario: Startup fence is revoked
- **WHEN** 后台领取 token 失效、任务撤权或停机 gate 在启动 fence 前生效
- **THEN** 入口拒绝启动并清理已取得的临时认领，不写入执行消息或调用模型

### Requirement: Headless terminal completion and cancellation

无传输 Turn SHALL 与普通 Turn 共用事件、终局消息持久化及 session 认领释放时序，并提供有界的终局通知供后台任务保存运行事实。后台时限或显式取消 SHALL 走既有部分输出持久化和取消机制，不新增一套 Redis Run 终态。进程优雅关闭 SHALL 将已启动后台 Turn 纳入现有 Run registry 的取消和等待。

#### Scenario: Persist a headless terminal result
- **WHEN** 后台 Turn 到达 done、error 或取消
- **THEN** 先按现有规则完成终局消息持久化，再通知后台记录执行终态并释放认领
- **AND** 终局通知失败使用有界处理，不无限锁住会话

#### Scenario: Cancel or shut down a headless Run
- **WHEN** 用户取消、后台运行超时或进程优雅关闭
- **THEN** 部分输出按既有中断持久化规则保存，Run 终态和资源清理沿用现有机制
- **AND** 停机等待覆盖已启动后台 Turn 的有界收尾

### Requirement: Interactive turn maximum execution duration

系统 SHALL 为每个普通交互 running turn 提供总运行时长上限。上限 SHALL 由 agent 的 `messages.max_turn_duration` 配置；省略时默认 `2h`，显式配置 SHALL 为正值。计时 SHALL 从 detached turn 执行上下文创建时开始，不包含 queued 等待或 running 之前的启动准备。Session 的存续时间以及同一 session 内多个 turn 的累计时间 SHALL NOT 受该上限约束。

#### Scenario: 使用默认两小时上限

- **WHEN** agent 配置省略 `messages.max_turn_duration` 且普通交互 turn 已进入 running
- **THEN** 该 turn 的总执行 deadline 为两小时

#### Scenario: 自定义正时长

- **WHEN** agent 配置 `messages.max_turn_duration: 45m`
- **THEN** 后续普通交互 turn 使用 45 分钟总执行 deadline

#### Scenario: 非正配置拒绝加载

- **WHEN** agent 配置显式设置 `messages.max_turn_duration: 0` 或负时长
- **THEN** 配置加载失败并指出该字段必须为正值

#### Scenario: 排队时间不计入执行上限

- **WHEN** 消息在 queued 状态等待后由 queue pump 启动
- **THEN** 该消息的总执行计时从实际 running turn 创建时开始，而不是入队时开始

### Requirement: Interactive turn timeout completion and friendly notification

普通交互 turn 到达总执行 deadline 且尚未终局时，系统 SHALL 取消 turn 根 context，使遵守 context 的模型、工具与子 agent 执行停止，并 SHALL 复用既有部分输出持久化、终态写入、session 释放和队列接续路径。Run 终态 SHALL 为 `cancelled`，部分输出 SHALL 按 interrupted 终局持久化。

系统 SHALL 在 orchestrator 返回后向 run 事件流发送一个 `agent_error`，其 `meta.error_code` SHALL 为 `turn_timeout`，content SHALL 为友好中文提示 `本次处理已超过配置的最长运行时间，系统已自动停止。你可以发送新消息，让我基于已有进度继续。`。发送 SHALL 使用不受已取消 turn context 影响的可靠入队；当 hub 缓冲区已满时 SHALL 等待 drainer 腾出空间，不得丢弃该通知。同一事件 SHALL 加入本次终局持久化事件列表，使在线 SSE 取得 `turn_timeout` 和提示，刷新后的历史通过现有 `event_type=agent_error` 记录取得相同提示内容。历史持久化 SHALL 沿用现有消息字段，不要求保存 `meta.error_code` 或新增数据库列。系统 SHALL NOT 因该超时合成新的 run 状态或 SSE 事件类型。

#### Scenario: 超时停止并提示

- **WHEN** 普通交互 turn 达到配置的总执行 deadline 且 orchestrator 因 context 取消返回
- **THEN** 已有部分输出按 interrupted 持久化
- **AND** run 事件流包含 `error_code=turn_timeout` 的友好 `agent_error`，持久化的 `event_type=agent_error` 消息包含相同提示内容
- **AND** run 终态为 `cancelled`，session 认领随后按既有终局顺序释放

#### Scenario: 正常完成不产生超时提示

- **WHEN** 普通交互 turn 在 deadline 前正常完成
- **THEN** 终局不携带 `turn_timeout` 事件，并停止该 turn 的计时器

#### Scenario: 手动取消不伪装成超时

- **WHEN** 用户取消或进程优雅停机使普通交互 turn 在 deadline 前终止
- **THEN** 保持既有 cancelled/interrupted 行为，不产生 `turn_timeout` 提示

#### Scenario: 定时任务不使用交互上限

- **WHEN** scheduled source turn 执行
- **THEN** 其运行时长继续仅由既有 start grant deadline、`scheduler.max_run_duration` 和 `TASK_TIMEOUT` 语义控制，不应用 `messages.max_turn_duration`

#### Scenario: 外部代码忽略取消

- **WHEN** 某个外部工具完全忽略 context 且永不返回
- **THEN** 系统不承诺在进程内强杀该代码；该边界与既有手动取消一致
