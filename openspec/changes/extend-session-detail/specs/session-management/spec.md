## MODIFIED Requirements

### Requirement: Session detail

系统 SHALL 提供已鉴权的单会话详情端点 `GET /api/v1/sessions/:session_id`，仅会话所有者可读。响应 SHALL 为会话列表条目的超集：`session_id`、`title`（无标题时空字符串）、`create_time`、`update_time`（RFC3339 UTC），以及与列表一致的活跃 turn 标记 —— 存在运行中 turn 时 `generating: true` 且携带 `run_id`（活动 run 认领判据，同 "Session list" 需求），否则 `generating: false` 且不携带 `run_id`。`messages.queue.enabled` 为 true 且队列深度大于 0 时 SHALL 携带 `queued_count`（与列表一致；禁用或深度为 0 时不携带）。

响应 SHALL 另外携带两项仅出现在详情中的内容：会话最近启动 turn 的原始请求选择 `model`、`reasoning_effort`、`output_format`（取值语义见 `session-turn-selection`；未指定时为 JSON `null`，字段不省略），以及内嵌的上下文快照 `context_usage`（快照语义见 `session-context-usage`）。这两项 SHALL NOT 加入会话列表条目。

不存在的会话与不属于当前用户的会话 SHALL 返回 404，且不泄露他人会话的存在性。`context_compacted` 等内部标记 SHALL NOT 出现在响应中。

#### Scenario: Retrieve session detail

- **WHEN** 用户发送 GET /api/v1/sessions/:session_id，会话存在且属于当前用户
- **THEN** 系统返回 HTTP 200，body 包含 `session_id`、`title`、`create_time`、`update_time`、`generating`、`model`、`reasoning_effort`、`output_format` 字段

#### Scenario: Generating flag mirrors active run claim

- **WHEN** 该会话存在运行中 turn
- **THEN** 响应携带 `"generating": true` 与 `"run_id": "<当前运行中 turn 的 run id>"`
- **AND** 无运行中 turn 时 `generating` 为 false 且不携带 `run_id`

#### Scenario: Queued count mirrors queue depth

- **WHEN** `messages.queue.enabled` 为 true 且该会话队列深度大于 0
- **THEN** 响应携带 `"queued_count": <深度>`
- **AND** 队列禁用或深度为 0 时不携带该字段

#### Scenario: Selection fields reflect the last started turn

- **WHEN** 会话最近启动的 turn 携带 `model: "glm-5.3"` 与 `output_format: "docx"`，并省略 `reasoning_effort`
- **THEN** 响应包含 `"model": "glm-5.3"`、`"reasoning_effort": null`、`"output_format": "docx"`

#### Scenario: Selection fields stay null without a started turn

- **WHEN** 会话已创建但尚未启动任何 turn
- **THEN** 响应的 `model`、`reasoning_effort`、`output_format` 均为 `null`

#### Scenario: Context usage is embedded when available

- **WHEN** 会话最新 `turn_usage` 行构成可用快照
- **THEN** 响应包含 `context_usage`，其 `available` 为 true 并携带快照字段
- **AND** 该块不包含 `session_id`

#### Scenario: Context usage is unavailable

- **WHEN** 会话没有 `turn_usage`，或最新行不构成可用快照
- **THEN** 响应的 `context_usage` 为 `{"available": false}`，且不含快照数值

#### Scenario: Context usage read failure degrades

- **WHEN** 会话行读取成功，但最新 usage 的存储读取或 JSON 解码失败
- **THEN** 端点仍返回 HTTP 200，省略 `context_usage` 块，选择字段与其余字段照常返回，服务端记录 WARN 日志

#### Scenario: List entries stay unchanged

- **WHEN** 用户发送 GET /api/v1/sessions
- **THEN** 列表项不包含 `model`、`reasoning_effort`、`output_format` 或 `context_usage`

#### Scenario: Active-run read failure degrades

- **WHEN** 活跃 run 认领读取失败（如 Redis 不可用）
- **THEN** 端点仍返回 HTTP 200，`generating` 为 false，服务端记录 WARN 日志

#### Scenario: Unauthorized session access

- **WHEN** 用户请求不属于自己会话的详情
- **THEN** 系统返回 HTTP 404

#### Scenario: Missing session

- **WHEN** 用户请求不存在的 session_id
- **THEN** 系统返回 HTTP 404

#### Scenario: Title read failure degrades

- **WHEN** 会话行读取成功但标题读取失败
- **THEN** 端点仍返回 HTTP 200，`title` 为空字符串，服务端记录 WARN 日志
