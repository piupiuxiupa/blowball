## MODIFIED Requirements

### Requirement: Usage JSON shape is authoritative

`turn_usage.usage_json` 与 done 事件 `Meta.usage` SHALL 持有相同的对象形状，作为 per-agent 成本归因与当轮上下文观测的权威定义。形状为：`{total: {prompt_tokens, completion_tokens, total_tokens, reasoning_tokens?}, by_agent: {<agent-label>: {...}}, meta: {sub_agent_invocations: [...], parallel: bool, context_tokens?, max_context_tokens?, input_budget_tokens?}}`。`by_agent` 的 key SHALL 为动态实例标签（实例 id 或 `name` 参数派生的展示名），跨续跑的同一实例 SHALL 累计到同一 key；`sub_agent_invocations` 的每一项 SHALL 记录实例 id、父实例（根派发为空）与派发顺序。

`meta.context_tokens` SHALL 继续记录最后一个 LLM round 的 provider `prompt_tokens + completion_tokens`，非正值时可省略。`meta.max_context_tokens` SHALL 记录当轮请求解析出的模型硬窗口，`meta.input_budget_tokens` SHALL 记录当轮 `NewRequestBudget(max_context_tokens, max_completion_tokens).InputTokens`；二者仅在各自为正值时记录。新增字段 SHALL 来自当轮 ModelOverride 与实际预算计算，不得在读取历史 usage 时按当前模型目录重建。它们 SHALL NOT 改变 total、by_agent、累计成本或既有 context_tokens 的计算。

#### Scenario: Shape matches done event exactly

- **WHEN** 系统构造 turn 的 usage 对象
- **THEN** 落库的 `usage_json` 与 done 事件 `Meta.usage` 是同一个对象的不同序列化（内容一致）

#### Scenario: Reasoning tokens included when present

- **WHEN** 某 agent 产生了 reasoning tokens（`thinking: true`）
- **THEN** 该 agent 在 `by_agent` 下的对象包含 `reasoning_tokens` 字段，`total` 也包含聚合的 `reasoning_tokens`

#### Scenario: Parallelism metadata recorded

- **WHEN** 一个 turn 中存在某个 assistant 轮次同时调度了 ≥2 个 tool_call
- **THEN** `usage_json.meta.parallel` 为 `true`
- **AND THEN** `usage_json.meta.sub_agent_invocations` 按派发顺序列出全部 spawn 派发，每项含实例 id 与父实例

#### Scenario: Resumed instance accumulates into one entry

- **WHEN** 同一子 Agent 实例在本 turn 内被派发两次（初始 + 续跑）
- **THEN** 其两次执行的 usage 累计到 `by_agent` 的同一 key 下

#### Scenario: 当轮窗口和输入预算随 usage 持久化

- **WHEN** 一个 turn 以 max_context_tokens=200000、max_completion_tokens=36000 完成，并得到正 input budget
- **THEN** done.usage.meta 与 turn_usage.usage_json.meta 均包含 max_context_tokens=200000
- **AND** input_budget_tokens 等于同一 NewRequestBudget 计算结果
- **AND** 既有 context_tokens 仍是最后一个 LLM round 的 provider prompt+completion，而非累计 total_tokens

#### Scenario: 没有有效 provider 上下文观测

- **WHEN** 一个 turn 没有产生正的最后 round context_tokens
- **THEN** usage meta 可以保留正当轮窗口字段，但省略 context_tokens
- **AND** 不伪造 context_tokens 或修改累计成本字段

