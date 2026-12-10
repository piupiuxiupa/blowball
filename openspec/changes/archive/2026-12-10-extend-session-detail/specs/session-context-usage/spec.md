## ADDED Requirements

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
