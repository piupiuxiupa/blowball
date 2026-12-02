## MODIFIED Requirements

### Requirement: Session list

系统 SHALL 返回当前用户的普通会话分页列表，包含 session_id 和标题，并为每个存在运行中 turn 的会话标记 `generating: true`（判据为该会话的活动 run 认领）。`messages.queue.enabled` 为 true 时，列表项 SHALL 为队列深度大于 0 的会话附加携带 `queued_count`（该会话排队条目数；深度为 0 或队列禁用时不携带该字段——additive，旧客户端可忽略）。`sessions.update_time` SHALL 由消息 flusher 在批插入成功后对涉及的会话刷新（滞后不超过 `messages.flush_interval`）。

列表 SHALL 支持 `limit`/`offset`，默认分别为 20/0，limit 最大为 100且超过最大值时钳制为 100；无参数请求 SHALL 同样只返回第一页。响应 SHALL 包含 `sessions`、`limit`、`offset` 和精确 `count`，其中 count 是当前 owner 及时间过滤条件下分页前的总会话数。列表 SHALL 支持 `time_field=create_time|update_time`，默认 `update_time`，并支持可选 RFC3339 `start_time`/`end_time` 半开区间 `[start_time,end_time)` 和单侧边界。time_field SHALL 同时决定过滤列和降序排序列，并以 `session_id DESC` 作为第二排序键。Redis 活跃 run 和队列状态 SHALL 只对当前页条目补充。

#### Scenario: List sessions

- **WHEN** 用户发送 GET /api/v1/sessions
- **THEN** 系统返回 HTTP 200，body 包含 sessions、count、limit=20、offset=0，每项包含 session_id 和 title，并按 update_time DESC、session_id DESC 排列

#### Scenario: Default page and exact count

- **WHEN** 当前用户有 25 个普通会话且不传任何查询参数
- **THEN** sessions 返回最近更新的 20 项，count 为 25，limit 为 20，offset 为 0
- **AND** 系统不在 MySQL 查询后先构造全部 25 项的运行状态再分页

#### Scenario: Generating flag

- **WHEN** 用户发送 GET /api/v1/sessions，且当前页某会话存在运行中 turn
- **THEN** 该会话项携带 `"generating": true` 与 `"run_id": "<当前运行中 turn 的 run id>"`（reload 后前端恢复 attach/cancel 目标的权威渠道）
- **AND** 无运行中 turn 的会话 generating 为 false 且不带 run_id

#### Scenario: Queued count flag

- **WHEN** 用户发送 GET /api/v1/sessions，`messages.queue.enabled` 为 true，且当前页某会话队列深度大于 0
- **THEN** 该会话项携带 `"queued_count": <深度>`
- **AND** 队列深度为 0 或队列禁用的会话不携带该字段

#### Scenario: Session update_time reflects latest message activity

- **WHEN** 用户向一个已存在的会话发送新消息且该 turn 的消息成功持久化
- **THEN** 消息 flusher 在该批消息插入 MySQL 成功后 SHALL 刷新该会话的 `sessions.update_time`
- **AND THEN** 该会话在后续默认 GET /api/v1/sessions 第一页中出现在最前面（刷新滞后不超过 flush_interval）

#### Scenario: Filter by creation time with a half-open range

- **WHEN** 用户使用 `time_field=create_time` 以及 start_time/end_time 查询，且会话分别位于开始边界、范围内和结束边界
- **THEN** 开始边界和范围内会话可见，结束边界会话不可见
- **AND** 结果按 create_time DESC、session_id DESC 排列，count 等于全部匹配记录数而不是当前页长度

#### Scenario: Filter by update time with one boundary

- **WHEN** 用户使用 `time_field=update_time` 且只传 start_time 或只传 end_time
- **THEN** 系统分别应用下界或上界，并按 update_time DESC、session_id DESC 返回匹配页和对应 count

#### Scenario: Empty page retains filtered count

- **WHEN** 过滤条件仍有匹配记录，但 offset 已到达或超过 count
- **THEN** sessions 为空数组，count 仍为过滤后的真实总数

#### Scenario: Reject invalid time filters

- **WHEN** 请求包含未知 time_field、非法 RFC3339 时间或 start_time 大于等于非空 end_time
- **THEN** 系统返回 HTTP 400，未知字段使用 INVALID_TIME_FIELD，非法时间或区间使用 INVALID_TIME_RANGE，且不查询会话存储

#### Scenario: Empty session list

- **WHEN** 用户没有任何会话或过滤条件没有匹配项
- **THEN** 系统返回 HTTP 200，sessions 为空数组，count 为 0，并保留生效的 limit 和 offset
