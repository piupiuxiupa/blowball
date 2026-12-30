# scheduled-content-search Specification

## Purpose

Define authenticated scheduled task and scheduled session full-text search: request validation, Scheduler-backed task search, title/content session search, stable query-bound cursor pagination, bounded plain-text snippets, lifecycle and source isolation, backend index semantics, resource bounds, and real-backend verification gates.

## Requirements

### Requirement: Dedicated authenticated scheduled search interfaces

系统 SHALL 在 API/all 的已鉴权路由中提供 `GET /api/v1/scheduled-tasks/search` 和 `GET /api/v1/scheduled-sessions/search`。两个接口 SHALL 接收 trim 后为 2–100 runes 的 `q`、缺省 20 且范围为 1–100 的整数 `limit`，以及可选 opaque `cursor`；任务会话搜索 SHALL 额外要求 `scope=title|content`，并接收可选 `task_id`。校验失败 SHALL 发生在任何数据库、Redis 或 Scheduler 搜索调用之前。

非法 q、limit、cursor、scope SHALL 分别返回 400 `INVALID_SEARCH_QUERY`、`INVALID_SEARCH_LIMIT`、`INVALID_SEARCH_CURSOR`、`INVALID_SEARCH_SCOPE`。未认证请求 SHALL 返回 401。静态 search 路由 SHALL NOT 被现有 `:task_id` 或 `:session_id` 路由捕获。

#### Scenario: Search with default pagination

- **WHEN** 已认证用户使用合法 q 发起任务搜索，或同时指定 scope=title 或 scope=content 发起任务会话搜索
- **THEN** 系统以 limit=20 执行第一页搜索并返回 200

#### Scenario: Reject missing or mixed session scope

- **WHEN** 任务会话搜索省略 scope，或传入 all、未知值或大小写变体
- **THEN** 返回 400 INVALID_SEARCH_SCOPE，且不读取存储或调用搜索依赖

#### Scenario: Reject invalid common inputs before access

- **WHEN** q 过短/过长/非法 UTF-8、limit 非整数或超出 1–100，或 cursor 无法解码、版本或查询指纹不匹配
- **THEN** 返回对应 400 搜索错误，且不执行搜索 SQL、Redis 读取或 Scheduler 搜索 RPC

#### Scenario: Static search paths remain distinct

- **WHEN** 客户端请求两个 `/search` 路径及正常 task/session ID 详情路径
- **THEN** 搜索和详情分别进入对应 handler，不发生路由冲突或 ID 误解析

### Requirement: Search live task name and prompt through Scheduler

任务搜索 SHALL 只匹配当前可信 actor 所有的未删除 `scheduled_tasks.name` 和 `scheduled_tasks.prompt`，并返回完整当前任务设置。API SHALL 通过带 deadline、服务身份认证和方法授权的 Scheduler `SearchTasks` RPC 完成搜索，SHALL NOT 直接读取 Scheduler 自有任务表或在 Scheduler 不可用时使用本地任务存储 fallback。Scheduler SHALL 独立校验搜索输入，防止绕过 HTTP 校验。

任务搜索 SHALL NOT 匹配其他用户任务、软删除任务、历史 occurrence snapshot、任务会话正文或 `.cron` 资源文件。

#### Scenario: Task name and prompt both locate settings

- **WHEN** 当前用户的一个存活任务只在 name 中命中，另一个只在 prompt 中命中
- **THEN** 两个任务均可返回，结果包含可用于查看和编辑的完整当前 ScheduledTask 字段

#### Scenario: Exclude other users and deleted tasks

- **WHEN** 相同关键词只出现在其他用户任务、当前用户软删除任务或历史 snapshot 中
- **THEN** 搜索不返回对应任务，也不泄露其存在性

#### Scenario: Scheduler is unavailable

- **WHEN** API 无法调用 Scheduler 搜索 RPC
- **THEN** 返回 503 SEARCH_UNAVAILABLE，不直接查询 scheduled_tasks，普通会话和任务会话能力不受影响

### Requirement: Classify scheduled session title and content search

任务会话搜索 SHALL 根据必填 scope 分别搜索 scheduled 当前标题或 scheduled 消息正文。`task_id` trim 后为空 SHALL 表示不限制任务，此时 SHALL 在当前 owner 的全部任务会话中搜索；指定 task_id 时 SHALL 同时施加 owner 和 task 条件。其他用户的 task_id SHALL 只产生空结果，不泄露任务存在性。

`scope=title` SHALL 只匹配 `scheduled_titles` 中存活会话的当前标题，正文相同但标题不匹配时不得命中。`scope=content` SHALL 只匹配用户完整消息及主 Agent 最终/遗留正文行，标题匹配但正文不匹配时不得命中。正文搜索 SHALL 排除工具占位和工具参数/结果、子 Agent、reasoning、lifecycle、普通表组和删除归档。

#### Scenario: Search titles across all owned tasks

- **WHEN** 用户不指定 task_id，以 scope=title 搜索只出现在多个所属任务会话标题中的关键词
- **THEN** 返回当前用户各任务下的匹配会话，不返回其他用户或普通会话

#### Scenario: Narrow either scope by task

- **WHEN** 用户指定 task_id 分别执行 title 和 content 搜索，且同 owner 其他任务也有匹配内容
- **THEN** 两种结果都只包含指定 task 的会话

#### Scenario: Title and content remain independent

- **WHEN** 关键词只出现在会话标题而不在可搜索正文，或只出现在可搜索正文而不在标题
- **THEN** 前一种情况只被 scope=title 命中，后一种情况只被 scope=content 命中

#### Scenario: Other owner's task filter is not disclosed

- **WHEN** 用户把其他用户的 task_id 用作过滤条件
- **THEN** 返回 200 空结果，不返回 404 或该任务的任何会话、标题和正文信息

#### Scenario: Internal content cannot match

- **WHEN** 关键词只出现在工具 JSON、子 Agent、reasoning、lifecycle、普通 messages 或 scheduled 删除归档中
- **THEN** scope=content 不返回对应会话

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

### Requirement: Bounded location fields and plain-text snippets

任务会话搜索结果 SHALL 包含 `session_id/task_id/occurrence_id/run_id/title/update_time` 和判别字段 `match.type`。标题结果的 match.type SHALL 为 title，包含有界当前标题 snippet 且 SHALL NOT 包含消息字段；正文结果的 match.type SHALL 为 content，并包含代表消息的 `message_id/trace_id/msg_index/msg_time/role/snippet`。

snippet SHALL 在服务端以 rune-safe 方式截取，最多 240 runes；能定位原始 q 时显示附近文本，否则使用代表正文开头。snippet SHALL 为纯文本，不包含服务端生成的 HTML 高亮。接口 SHALL NOT 为生成摘要向 service/API 返回整段长正文或执行逐会话额外查询。

#### Scenario: Title hit has no message payload

- **WHEN** scope=title 命中当前标题
- **THEN** 结果包含完整定位字段和 match.type=title，不包含 message_id、msg_index、msg_time 或 role

#### Scenario: Long content produces safe snippet

- **WHEN** 代表消息正文超过 240 runes 且包含关键词，或全文命中但正文无原始 q 子串
- **THEN** snippet 不超过 240 runes、保持合法 UTF-8，并分别显示关键词附近文本或正文开头，不返回 HTML

### Requirement: Lifecycle and source isolation

搜索 SHALL 只返回权威存活数据。任务搜索 SHALL 排除软删除任务；任务会话搜索 SHALL 只读取存活 scheduled_sessions 及其当前标题或可搜索消息。父任务软删除 SHALL NOT 隐藏仍未删除的历史任务会话，会话可见性 SHALL NOT 通过 JOIN 当前 scheduled_tasks 决定。

普通 sessions/titles/messages、scheduled `*_deleted` 归档及其他 source SHALL NOT 参与结果、计数、摘要或跨表 fallback。删除任务会话后，其标题和正文 SHALL 不再被搜索命中。

#### Scenario: Deleted parent task leaves live history searchable

- **WHEN** 一个任务已软删除，但其历史任务会话未删除且标题或正文匹配
- **THEN** 任务搜索不返回该任务，任务会话搜索仍返回该历史会话

#### Scenario: Deleted session leaves no searchable projection

- **WHEN** 任务会话及其消息被删除或归档
- **THEN** title 和 content 搜索均不再返回该会话

### Requirement: Full-text indexes and literal query semantics

MySQL 后端 SHALL 使用参数化自然语言 ngram FULLTEXT 检索任务 `(name,prompt)`、标题 `title` 和消息 `content`。PostgreSQL 后端 SHALL 使用 BM25 检索结构覆盖相同搜索文本，并把 owner 和可选 task 条件作为索引访问输入；scope SHALL 选择对应标题或正文索引。两个后端 SHALL NOT 使用前后通配 LIKE 扫描正文、拼接用户输入为 SQL，或把 q 解释为布尔、字段限定、通配等查询语法。

检索结构 SHALL 覆盖迁移前既有行，并在任务/标题/消息写入、更新、删除、任务软删除/恢复及会话删除后保持同步。不可搜索的消息正文 SHALL NOT 进入 PostgreSQL 正文检索投影。

#### Scenario: Existing rows become searchable

- **WHEN** 在已有任务、标题和消息的数据库应用搜索迁移并完成索引或回填
- **THEN** 既有可搜索行无需改写业务内容即可命中，不可搜索行不进入正文检索投影

#### Scenario: Updates and deletion stay synchronized

- **WHEN** 任务 name/prompt、会话标题或可搜索消息被更新，或对应资源被删除、软删除后恢复
- **THEN** 后续搜索反映最新权威状态，不返回陈旧正文或已删除资源

#### Scenario: Operators are treated as input data

- **WHEN** q 包含引号、加号、减号、星号、括号或 SQL 元字符
- **THEN** 系统仍以绑定参数执行固定 SQL，不改变查询结构或开放查询语法

#### Scenario: PostgreSQL owner and task filters use index access

- **WHEN** PostgreSQL 执行全局 owner 搜索或带 task_id 的 title/content 搜索
- **THEN** 执行计划显示 owner 及实际指定的 task 条件参与对应索引访问，而不是先读取其他用户候选行再在 Go 中过滤

### Requirement: Bounded resource use and controlled failure

搜索 SHALL 使用固定 5 秒存储 deadline，超时或取消 SHALL 返回 503 `SEARCH_UNAVAILABLE` 并记录带 trace_id 的日志；其他存储错误 SHALL 使用统一 500。搜索 SHALL NOT 读取 Redis 消息或标题缓存，一次请求 SHALL 使用固定数量 SQL 获取页面、代表命中、标题和定位字段，禁止 N+1 查询。

#### Scenario: Search deadline expires

- **WHEN** 任一搜索存储调用超过 5 秒或 context 被取消
- **THEN** 返回 503 SEARCH_UNAVAILABLE，取消数据库工作，日志可按 trace_id 定位

#### Scenario: Result enrichment does not add per-row queries

- **WHEN** 一页包含多个会话且需要标题、代表消息和 occurrence/run 定位字段
- **THEN** 固定结果 SQL 一次取得所需字段，不执行逐会话查询或 Redis 读取

### Requirement: Real-backend performance and migration verification

发布前 SHALL 在真实 MySQL 8.0 和 PostgreSQL 17 上以代表性多用户、单用户数据偏斜和大量任务/会话/消息数据验证搜索。验证 SHALL 覆盖中文、英文、代码标识符、常见词、特殊操作符、可选 task 过滤、深页游标、既有行迁移和投影同步，并保存结果查询的 `EXPLAIN ANALYZE`、索引/投影大小、DDL/回填耗时和写入放大证据。fake 或 SQL mock SHALL NOT 作为性能验收。

两个后端暖态搜索延迟目标 SHALL 为 p95 不超过 50 ms、p99 不超过 200 ms；数据库和操作系统页缓存均冷时首次搜索 SHALL 不超过 1 秒。未达到门禁时 SHALL NOT 以近似结果、关闭 owner/task 条件或扩大 5 秒 deadline 代替修复。

#### Scenario: Largest owner and common terms meet the gate

- **WHEN** 数据量最大的用户在冷/暖缓存下搜索常见词，或其他用户也大量包含相同关键词
- **THEN** 实际延迟满足门禁，执行计划保持 owner 隔离和有界返回，且证据记录实际访问行数与资源消耗

#### Scenario: Both backends pass equivalent behavior tests

- **WHEN** 对 MySQL 和 PostgreSQL 运行同一套真实库搜索测试
- **THEN** 两者在分类、owner/task/source 隔离、去重、游标、摘要、迁移和生命周期行为上均通过