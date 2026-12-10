# session-context-usage Specification

## Purpose

定义普通会话最近已持久化 turn 的上下文观测查询：从 MySQL turn_usage 读取当轮 provider 用量与保存的窗口/输入预算，返回非负剩余量和明确的 run/time 时点，不依赖 Redis 或实时模型上下文重建。

## Requirements

### Requirement: 会话上下文快照来自最新持久化 turn usage

系统 SHALL 为普通会话提供 `GET /api/v1/sessions/{session_id}/context-usage`。通过鉴权和会话归属校验后，接口 SHALL 只读取该 session 最新一条 `turn_usage`（按 id 倒序取一行），解析其 `usage_json.meta`，不得读取 Redis runtime status、调用 agent 实时重算或扫描更早 usage 行。

最新行同时包含正 `context_tokens`、正 `max_context_tokens`、正 `input_budget_tokens` 以及对应 model/run 信息时，接口 SHALL 返回 HTTP 200 和 `available:true`，并包含：

- `session_id`
- `run_id`（来自该行的 trace_id）
- `model`
- `context_tokens`
- `max_context_tokens`
- `input_budget_tokens`
- `remaining_tokens`
- `measurement_basis:"last_turn_provider_usage"`
- `measured_at`（来自该行的 created_at）

该快照 SHALL 表示最近一次已持久化 turn 的最后 LLM round 观测，不得被描述为下一次请求的实时完整渲染估算。

#### Scenario: 返回最新 turn 的完整快照

- **WHEN** 会话最新 turn_usage 行具有有效 context_tokens、max_context_tokens、input_budget_tokens、model、trace_id 和 created_at
- **THEN** 接口返回 HTTP 200、available:true 和全部快照字段
- **AND** measurement_basis 为 last_turn_provider_usage

#### Scenario: 运行中的 turn 尚未持久化

- **WHEN** 一个新 turn 正在运行而最新 turn_usage 行仍属于上一轮
- **THEN** 接口继续返回上一轮的持久化快照
- **AND** run_id 与 measured_at 指向上一轮，而不是伪装成正在运行的 turn

#### Scenario: Redis 生命周期不影响读取

- **WHEN** 会话的 runtime status 和消息缓存已因 TTL 被清除，但最新 turn_usage 行仍存在
- **THEN** 接口根据 MySQL 返回同样的 durable 快照
- **AND** 读取过程不依赖 Redis 中的 current_status

### Requirement: 剩余空间根据当轮输入预算计算

可用快照的 `remaining_tokens` SHALL 按 `max(input_budget_tokens - context_tokens, 0)` 在读取时计算，不得使用累计 `total_tokens`，也不得单独保存第二份可能不一致的 remaining 值。`input_budget_tokens` SHALL 是当轮由模型硬窗口扣除输出预留和安全边际后的实际输入预算；`max_context_tokens` 仅表示模型硬窗口。

`context_tokens` SHALL 保持最后一个 LLM round 的 provider `prompt_tokens + completion_tokens` 含义。上一轮 completion 已成为后续历史输入，因此剩余量以该观测扣除当轮输入预算。`remaining_tokens` 为 0 时 SHALL 仍显式包含在响应中。

#### Scenario: 正常计算非负剩余量

- **WHEN** 最新快照的 input_budget_tokens 为 159904、context_tokens 为 90000
- **THEN** remaining_tokens 为 69904

#### Scenario: 超出输入预算时钳制到零

- **WHEN** 最新快照的 context_tokens 大于或等于 input_budget_tokens
- **THEN** remaining_tokens 为 0
- **AND** 响应仍包含 remaining_tokens 字段

#### Scenario: 累计成本不参与计算

- **WHEN** 同一 turn 的 total_tokens 因多轮调用显著高于 context_tokens
- **THEN** 接口仍只使用 context_tokens 计算剩余量
- **AND** 不使用 total_tokens 代替当前上下文大小

### Requirement: 不可用快照不伪造或回退数值

会话没有 turn_usage、最新行缺少新增窗口元数据、最新行没有正 context_tokens 或快照必要字段不完整时，接口 SHALL 返回 HTTP 200、`available:false` 和 `session_id`，并省略所有快照数值。系统 SHALL NOT 将 context_tokens 为 0 解释为全部空间可用。

系统 SHALL NOT 使用当前模型目录倒推历史窗口或输入预算，也 SHALL NOT 在最新行不可用时回退到更早的有效行。功能上线前的历史行可以正常被查询，但其新增元数据缺失 SHALL 按同一不可用规则处理。

#### Scenario: 会话尚无 usage

- **WHEN** 已存在会话从未产生 turn_usage 行
- **THEN** 接口返回 HTTP 200、available:false 和 session_id
- **AND** 不包含 context_tokens、input_budget_tokens 或 remaining_tokens 数值

#### Scenario: 上线前历史行缺少新增元数据

- **WHEN** 最新 turn_usage 是只有既有 context_tokens、没有 max_context_tokens/input_budget_tokens 的旧行
- **THEN** 接口返回 available:false
- **AND** 不根据该模型在当前目录中的配置补全预算

#### Scenario: 最新行无效时不回退旧快照

- **WHEN** 较早 turn_usage 行具有完整快照，但更新一行缺少有效 provider 上下文用量
- **THEN** 接口返回 available:false
- **AND** 不返回较早行的 remaining_tokens、run_id 或 measured_at

#### Scenario: provider 未报告上下文用量

- **WHEN** 最新行的 context_tokens 缺失或为 0，即使窗口元数据存在
- **THEN** 接口返回 available:false
- **AND** 不返回看似满预算的剩余空间

### Requirement: 上下文快照查询遵循统一 API 安全与错误语义

上下文快照端点 SHALL 位于 authenticated api 分区。未认证请求 SHALL 返回 401；session 不存在或不属于当前用户时 SHALL 返回统一 404，且不得泄露 usage 是否存在。归属校验成功后的存储或 usage JSON 解码失败 SHALL 返回统一 500，不得返回部分快照。

#### Scenario: 未认证读取

- **WHEN** 请求未携带有效 JWT
- **THEN** 接口返回 HTTP 401
- **AND** 不执行快照查询

#### Scenario: 跨用户读取

- **WHEN** 已认证用户请求其他用户的 session_id
- **THEN** 接口返回统一 HTTP 404
- **AND** 响应不泄露该会话或 turn_usage 是否存在

#### Scenario: 最新 usage 数据无法解码

- **WHEN** 会话归属有效但最新 usage_json 无法解析
- **THEN** 接口返回统一 HTTP 500
- **AND** 不返回由部分字段拼成的快照

### Requirement: 会话详情内嵌同一上下文快照

`GET /api/v1/sessions/{session_id}` 的响应 SHALL 携带内嵌的 `context_usage`，它与 `GET /api/v1/sessions/{session_id}/context-usage` 使用同一读取（该 session 最新一条 `turn_usage`）、同一可用性判定和同一快照字段；内嵌块 SHALL NOT 重复 `session_id`。

系统 SHALL NOT 为此在 `sessions` 表保存或读取上下文用量的副本。独立端点的响应、错误语义与路由 SHALL 保持不变。

#### Scenario: 内嵌快照与独立端点一致

- **WHEN** 会话最新 `turn_usage` 行构成可用快照
- **THEN** 详情的 `context_usage.available` 为 true
- **AND** 其 `run_id`、`model`、`context_tokens`、`max_context_tokens`、`input_budget_tokens`、`remaining_tokens`、`measurement_basis`、`measured_at` 与独立端点返回的值一致

#### Scenario: 内嵌快照不可用

- **WHEN** 会话没有 `turn_usage`，或最新行不满足可用快照条件
- **THEN** 详情的 `context_usage` 为 `available: false`
- **AND** 不含任何快照数值，也不回退到更早的行

#### Scenario: 独立端点保持不变

- **WHEN** 客户端调用 `GET /api/v1/sessions/{session_id}/context-usage`
- **THEN** 响应形状、`session_id` 字段与错误语义与本能力上线前一致
