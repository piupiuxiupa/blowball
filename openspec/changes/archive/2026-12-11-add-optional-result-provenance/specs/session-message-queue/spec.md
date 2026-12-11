## MODIFIED Requirements

### Requirement: 会话消息排队准入

系统 SHALL 在 `messages.queue.enabled: true` 时，对已有运行中 turn 的会话接受消息请求并将消息加入该会话的 FIFO 队列，而非拒绝。全部入口校验（请求体字节上限、输入 token 上限、model/effort 解析、`output_format` 校验、附件校验）SHALL 在入队之前完成：被校验拒绝的请求 SHALL NOT 入队、SHALL NOT 占用队列深度、SHALL NOT 触发任何 LLM 调用。`cite_sources` 为布尔字段，缺省按 false 解析。队列深度达到 `messages.queue.max_depth` 时，请求 SHALL 返回 409 `QUEUE_FULL` 且队列不变。每个队列条目 SHALL 携带该请求的完整已解析快照（content、已解析 model selection、canonical `output_format`、`cite_sources` 布尔值、附件引用、user_id、run_id、入队时间），使接续执行不依赖入队进程的后续状态。队列 SHALL 保存格式与溯源的语义值而非渲染后的提示词；旧条目缺少 `output_format` 时 SHALL 按 `auto` 处理，缺少 `cite_sources` 时 SHALL 按 false 处理。入队 SHALL 与该 run 的可观测初始状态原子发布：meta（queued，含归属与 model 字段）与 queued 事件在 RPUSH 的同一原子步骤内写入——紧跟其后赢得竞争的 pump 永远不会观察到迟到的初始状态覆盖 running 或终态。入队路径因 Redis 故障不可用（admit 原子操作无法执行）时，系统 SHALL 记录 WARN 后按无锁语义直接起轮执行（与既有「认领传输失败降级放行」一致），SHALL NOT 拒绝请求，并保留该请求已解析的溯源开关。

#### Scenario: 运行中发送消息进入队列

- **WHEN** 会话存在运行中 turn 且队列深度未达上限，用户向该会话 POST 消息
- **THEN** 请求被接受，消息追加到队尾
- **AND** 运行中 turn 不受影响

#### Scenario: 队列满时拒绝

- **WHEN** 队列深度已达 `messages.queue.max_depth`，用户再 POST 消息
- **THEN** 系统返回 HTTP 409，错误码 `QUEUE_FULL`
- **AND** 队列内容与深度不变，运行中 turn 不受影响

#### Scenario: 校验拒绝不入队

- **WHEN** `content` 估算 token 数超过上限、`output_format` 非法或任何其他入口校验失败
- **THEN** 请求返回 400，队列不变、深度不被占用
- **AND** 未触发任何 LLM 调用或附件引用变更

#### Scenario: Redis 不可达时降级放行

- **WHEN** 入队原子操作因 Redis 故障无法执行
- **THEN** 系统 WARN 后直接起轮执行该消息（无锁），请求不被拒绝
- **AND** 该行为与既有认领降级约定一致，当前请求的 cite_sources 开关不丢失

#### Scenario: 入队状态与条目原子发布

- **WHEN** 消息入队后，上一轮的终局路径在入队调用返回前立即弹出并接续该条目
- **THEN** 该 run 的 meta 与 queued 事件在条目可被消费前已存在（同一步骤写入）
- **AND** 不会出现后写的初始状态覆盖 running 或终态、或 queued 事件晚于执行事件落日志

#### Scenario: 格式选择随队列条目接续

- **WHEN** 携带 `output_format:"pptx"` 的消息在前一轮运行期间入队，随后由 pump 或 reconciler 接续
- **THEN** 接续请求恢复同一个 canonical pptx 选择
- **AND** 真实用户消息之后的最新 current_status 按该选择渲染格式块，而不是退回 auto 或前一轮格式

#### Scenario: 旧队列条目按自动格式处理

- **WHEN** 接续一个在本功能上线前写入、没有 output_format 字段的队列条目
- **THEN** 条目正常反序列化并执行
- **AND** 该 turn 等价于 output_format 为 auto，不追加具体格式块

#### Scenario: 溯源开关随队列条目接续

- **WHEN** 携带 `cite_sources:true` 的消息在前一轮运行期间入队，随后由 pump 或 reconciler 接续
- **THEN** 接续请求恢复 true，仅该 turn 的交互式 root 获得溯源工具、台账和提示词
- **AND** 前一个 turn 的开关或会话镜像不改变该条目的选择

#### Scenario: 旧队列条目默认关闭溯源

- **WHEN** 接续一个没有 cite_sources 字段的旧队列条目
- **THEN** 条目正常反序列化并按 false 执行，不提供 cite_sources、不注入 Source Citations、不创建台账
