## ADDED Requirements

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
