# Spec Delta

## MODIFIED Requirements

### Requirement: Filter and count scheduled session history

定时任务会话列表 SHALL 在既有 owner-only、可选 task_id 和独立 scheduled 表组读取之上支持 `time_field=create_time|update_time`（默认 update_time）、可选 RFC3339 start_time/end_time，以及可选 `result_viewed=true|false|null`。时间范围 SHALL 为半开区间 `[start_time,end_time)` 并允许单侧边界；time_field SHALL 同时控制时间过滤和降序排序，以 session_id DESC 作为第二排序键。响应 SHALL 返回精确 count，表示相同 owner、task、时间和查看状态条件下分页前的总数。现有默认 limit 20、最大 100 和 offset 语义 SHALL 保持不变。

#### Scenario: Default scheduled session page includes count

- **WHEN** 用户有超过 20 个任务会话且不传过滤或分页参数
- **THEN** 第一页按 update_time DESC、session_id DESC 返回 20 项，响应 count 为该用户全部任务会话数，limit=20、offset=0

#### Scenario: Combine owner task and time filters

- **WHEN** 用户按 task_id、time_field 和时间范围查询，且其他任务及其他用户在同时间范围内也有任务会话
- **THEN** 页面和 count 只统计当前 owner 且属于指定 task 的匹配 scheduled_sessions 行
- **AND** 不过滤或计数普通 sessions、其他任务或其他用户的记录

#### Scenario: Creation time filter is ordered and half-open

- **WHEN** 用户使用 time_field=create_time 及双边时间范围查询任务会话
- **THEN** 开始边界记录被包含、结束边界记录被排除，结果按 create_time DESC、session_id DESC 排列
- **AND** count 与相同过滤条件下的页面数据来源一致且不受 limit/offset 缩减

#### Scenario: Scheduled session offset beyond count

- **WHEN** 过滤条件存在匹配记录，但 offset 已到达或超过 count
- **THEN** 响应 sessions 为空数组并保留真实 count、limit 和 offset

#### Scenario: Reject invalid scheduled session time filters

- **WHEN** 请求包含未知 time_field、非法 RFC3339 时间、无效区间，或运行记录式 time_field=scheduled_for
- **THEN** 系统返回 HTTP 400，且不读取会话存储；未知字段使用 INVALID_TIME_FIELD，非法时间或区间使用 INVALID_TIME_RANGE

#### Scenario: Filter by result-viewed state

- **WHEN** 用户按 `result_viewed=true`、`false` 或 `null` 查询任务会话
- **THEN** 页面和 count 只包含该 owner 与其他过滤条件都匹配且状态与参数完全相同的记录；省略该参数时三种状态均可返回
