# Spec Delta

## ADDED Requirements

### Requirement: Filter and count scheduled-session search

`GET /api/v1/scheduled-sessions/search` SHALL support optional `time_field=create_time|update_time` (default `update_time`), RFC3339 `start_time`/`end_time`, and `result_viewed=true|false|null` filters. The date range SHALL be half-open `[start_time,end_time)` and support either boundary independently. Results SHALL include the matching session's tri-state `result_viewed`. The response SHALL include an exact count of distinct matching sessions after all filters and before cursor pagination.

#### Scenario: Combine owner, task, time, and viewed filters

- **WHEN** an owner searches a scope with a task, time range, and `result_viewed=false` filter
- **THEN** only owned live scheduled sessions matching every supplied condition are returned, and their count uses those same conditions

#### Scenario: Apply half-open date boundaries

- **WHEN** a search uses `time_field=create_time` with both date bounds
- **THEN** sessions at the start boundary are included and sessions at the end boundary are excluded

#### Scenario: Preserve all three viewed states

- **WHEN** a search filters with `result_viewed=true`, `false`, or `null`
- **THEN** only sessions with the exact requested state are returned; omitting the filter leaves all three states eligible

#### Scenario: Count distinct sessions independently of the cursor

- **WHEN** multiple messages in one session match and a client requests any cursor page
- **THEN** `count` includes that session once and remains the total matching-session count independent of the cursor position

#### Scenario: Reject invalid search filters before storage access

- **WHEN** a search contains an unsupported time field, malformed timestamp, invalid range, or invalid `result_viewed` value
- **THEN** the API returns HTTP 400 and performs no search-store call

## MODIFIED Requirements

### Requirement: Stable deduplicated results and query-bound cursors

任务搜索 SHALL 按 `(update_time DESC, task_id DESC)` 排序，任务会话搜索 SHALL 按 `(update_time DESC, session_id DESC)` 排序。正文搜索 SHALL 按 session_id 去重，并选择 `(msg_time DESC,id DESC)` 最新的匹配消息作为代表；标题搜索每个 session 最多返回一次。搜索 SHALL NOT 使用相关性浮点分作为分页顺序。

两个接口 SHALL 使用 limit+1 探测下一页并返回 opaque `next_cursor`，末页为空字符串。task cursor SHALL 绑定规范化 q 和排序位置；session cursor SHALL 绑定规范化 q、scope、task_id、所有时间/查看过滤条件和排序位置。任务会话 search 响应 SHALL 返回精确 `count`，其值为忽略 cursor 后符合全部条件的不同 session 数。

#### Scenario: Multiple message hits produce one session

- **WHEN** 一个任务会话的三条可搜索消息都匹配关键词
- **THEN** 结果只包含一个会话条目，其 content match 来自最新匹配消息，count 对该会话只计一次

#### Scenario: Cursor continues without duplicates

- **WHEN** 第一页达到 limit 且存在更多匹配项，客户端携带 next_cursor 请求下一页
- **THEN** 下一页严格从对应稳定排序 tuple 之后继续，不重复第一页条目，末页 next_cursor 为空字符串

#### Scenario: Cursor cannot cross query or scope

- **WHEN** 客户端把 q=A、scope=title 或 task=A 得到的 session cursor 用于不同 q、scope=content 或 task=B，或把 task cursor 用于不同 q
- **THEN** 返回 400 `INVALID_SEARCH_CURSOR`，且不执行搜索存储调用

#### Scenario: Cursor cannot cross session filters

- **WHEN** 客户端把带有时间或 `result_viewed` 条件的 session cursor 用于不同过滤条件
- **THEN** 返回 400 `INVALID_SEARCH_CURSOR`，且不执行搜索存储调用

#### Scenario: Search count is independent of cursor

- **WHEN** 客户端使用相同查询条件请求不同 cursor 页面
- **THEN** 每页返回相同的精确 count，表示全部符合条件的不同任务会话数
