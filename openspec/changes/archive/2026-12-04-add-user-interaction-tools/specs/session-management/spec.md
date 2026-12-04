## MODIFIED Requirements

### Requirement: Send message and stream response

系统 SHALL 接受用户消息并通过 SSE 流式返回 Agent 响应。发送消息前，系统 SHALL 校验 session 存在且属于当前用户。该 session 已有运行中 turn 时：`messages.queue.enabled` 为 false（默认）SHALL 返回 409 `SESSION_BUSY` 并携带当前 run id（互斥与恢复语义见 turn-run-lifecycle 规格）；为 true SHALL 接受请求并将消息入队，SSE 流以 `queued` 事件开始，接续起轮后事件在同一流上继续（排队、接续与持久化语义见 session-message-queue 规格）。系统 SHALL 为被接受的请求签发 run id，并通过 `X-Run-Id` 响应头与首个 `agent_start` 事件的 `meta.run_id` 下发（排队消息的 `agent_start` 在其接续起轮后出现）。

`clarification` 与 `follow_ups` 事件的 content、顺序和持久化语义 SHALL 遵循 `user-interaction-tools` 能力。接受 clarification 的 turn 仍为正常终态，但其顶层 done.meta SHALL 携带 `awaiting_clarification:true`；该标志 SHALL NOT 替代 run 的最终状态或阻止既有 session claim 释放。

#### Scenario: Successful message streaming

- **WHEN** 用户发送 POST /api/v1/sessions/:session_id/messages，body 包含 {"content": "..."}，且 session_id 属于当前用户
- **THEN** 系统返回 Content-Type: text/event-stream，逐个推送 StreamEvent

#### Scenario: Session busy

- **WHEN** 用户发送 POST /api/v1/sessions/:session_id/messages，但该 session 已有运行中 turn，且 `messages.queue.enabled` 为 false（默认）
- **THEN** 系统返回 HTTP 409，body 为 `{"error": {"code": "SESSION_BUSY", "message": ..., "run_id": "<当前运行中 turn 的 run id>"}}`

#### Scenario: Session busy with queueing enabled

- **WHEN** 用户发送 POST /api/v1/sessions/:session_id/messages，但该 session 已有运行中 turn，且 `messages.queue.enabled` 为 true 且队列未满
- **THEN** 系统返回 Content-Type: text/event-stream，携带 `X-Run-Id` 头，流上首事件为 `queued`
- **AND** 该消息在其上一轮终局后被接续为下一轮，`agent_start` 起的事件在同一流上继续

#### Scenario: Run id 下发

- **WHEN** 消息请求被接受并开始流式响应
- **THEN** 响应携带 `X-Run-Id` 响应头（值为该请求的 trace_id），且首个 `agent_start` 事件的 `meta.run_id` 携带相同值

#### Scenario: Session not found

- **WHEN** 用户发送 POST /api/v1/sessions/:session_id/messages，但 session_id 不存在或属于其他用户
- **THEN** 系统返回 HTTP 404，body 为统一错误格式 {"error": {"code": "NOT_FOUND", "message": "session not found"}}

#### Scenario: SSE event format

- **WHEN** 系统推送流式事件
- **THEN** 每个 SSE 事件格式为 "event: <type>\ndata: <json>\n\n"，type 为 agent_start | token | tool_call | tool_result | agent_end | agent_error | done | clarification | follow_ups，队列启用时另有 queued

#### Scenario: Awaiting clarification is a successful terminal stream

- **WHEN** root Agent 接受 clarification 并结束当前 turn
- **THEN** 流按 user-interaction-tools 契约发出 clarification 事件，done.meta.awaiting_clarification 为 true
- **AND** HTTP/SSE 正常结束，session 不保留运行中或等待中 claim，下一条用户消息按普通 turn 接收
