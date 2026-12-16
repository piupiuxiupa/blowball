# session-content-search Specification

## Purpose

定义 API 角色的会话正文搜索能力，包括鉴权与 owner 隔离、MySQL ngram 全文检索、游标分页、纯文本摘要以及资源消耗约束。

## Requirements

### Requirement: 会话内容搜索接口与输入校验

系统 SHALL 在 API 角色的鉴权路由中提供 `GET /api/v1/sessions/search`，接收 `q`、可选 `limit` 和可选 `cursor`。q SHALL trim 后为 2–100 runes；limit 缺省为 20且必须为 1–100；cursor 缺省表示第一页。非法 q/limit SHALL 返回 400 `INVALID_SEARCH_QUERY` 或 `INVALID_SEARCH_LIMIT`，非法 cursor SHALL 返回 400 `INVALID_SEARCH_CURSOR`，且任何校验失败 SHALL 发生在数据库查询之前。

#### Scenario: 中文关键词发起第一页搜索

- **WHEN** 已认证用户请求 `/api/v1/sessions/search?q=季度报告`
- **THEN** 系统以 limit=20 执行第一页内容搜索并返回 200

#### Scenario: 空或过短关键词被拒绝

- **WHEN** q 缺省、全为空白或 trim 后只有 1 个 rune
- **THEN** 返回 400 INVALID_SEARCH_QUERY，且不查询关系型存储或 Redis

#### Scenario: 非法分页参数被拒绝

- **WHEN** limit 为 0、101、非整数，或 cursor 无法解码/字段非法
- **THEN** 分别返回 400 INVALID_SEARCH_LIMIT 或 INVALID_SEARCH_CURSOR，且不执行搜索 SQL
### Requirement: 搜索范围与 owner 隔离

搜索 SHALL 只匹配当前认证用户的普通存活会话中的两类正文：用户完整消息，以及 Confucius 顶层 assistant 的最终/遗留正文行。系统 SHALL 排除动态子 Agent、reasoning、工具占位与 tool_calls 参数/结果、agent lifecycle、scheduled 表组和 `*_deleted` 归档。

每条搜索 SQL SHALL 在数据库内施加 `user_id=<当前用户>`：迁移期的 MySQL 后端通过普通 sessions 与 messages 的连接施加，PostgreSQL 后端把该条件作为索引访问的输入。两个后端都 SHALL NOT 先取回其他用户的候选行再过滤，SHALL NOT 仅在 Go 中过滤。未认证请求 SHALL 返回 401且不读取消息数据。

#### Scenario: 用户与 root 回复均可命中

- **WHEN** 当前用户的同一会话中，用户消息或 Confucius 正文包含关键词
- **THEN** 该会话可以被搜索结果定位

#### Scenario: 内部与归档内容不可命中

- **WHEN** 关键词只出现在子 Agent 输出、工具 JSON、scheduled_messages 或 messages_deleted 中
- **THEN** 搜索不返回对应会话

#### Scenario: 跨用户内容不可见

- **WHEN** 用户 A 搜索只存在于用户 B 普通会话正文中的独特关键词
- **THEN** A 得到空结果，响应不包含 B 的 session_id、标题或 snippet

#### Scenario: PostgreSQL 上用户条件参与索引访问

- **WHEN** PostgreSQL 后端执行一次搜索
- **THEN** 执行计划显示用户条件参与索引访问，其他用户的消息行不参与读取


### Requirement: 全文索引与匹配语义

PostgreSQL 后端 SHALL 通过 schema 轨道在可搜索消息正文上建立 BM25 索引。该索引 SHALL NOT 覆盖不可搜索的行（工具占位与工具参数/结果、子 Agent、lifecycle、scheduled 表组和归档）。搜索 SHALL 把用户输入作为绑定参数交给 BM25 匹配，SHALL NOT 使用前后通配 LIKE 扫描正文，SHALL NOT 将用户输入拼接为 SQL，也 SHALL NOT 让用户输入被解释为查询语法（布尔操作符、字段限定或通配）。

迁移期的 MySQL 后端 SHALL 继续使用 `idx_messages_content_ngram`（`WITH PARSER ngram`）和参数化的 `MATCH ... AGAINST (... IN NATURAL LANGUAGE MODE)`。

系统 SHALL 将该能力定义为关键词全文检索而非任意子串、拼音或语义搜索。q 的最少长度 SHALL 保持为 2 runes，与迁移前一致。

#### Scenario: 既有消息迁移后无需回填

- **WHEN** 数据迁移把既有消息导入 PostgreSQL 并建立 BM25 索引
- **THEN** 既有正文可以通过索引命中，不需要复制或改写消息行

#### Scenario: 全文操作符按普通输入处理

- **WHEN** q 包含引号、加号、减号、星号或 SQL 元字符
- **THEN** 系统仍以绑定参数执行搜索，不改变 SQL 结构，不把用户输入当作查询语法，也不向客户端暴露 boolean 模式查询能力

#### Scenario: 不可搜索内容不进入索引

- **WHEN** 工具占位行、子 Agent 输出或 scheduled 表组的行写入
- **THEN** 这些正文不出现在 BM25 索引中
### Requirement: 会话级结果与稳定游标分页

搜索 SHALL 按 session_id 去重，每个会话选择 `(msg_time DESC,id DESC)` 最新的匹配消息作为代表。结果 SHALL 按 `(sessions.update_time DESC,sessions.session_id DESC)` 稳定排序，不使用相关性浮点分作为分页顺序。

系统 SHALL 使用 limit+1 探测下一页并返回 opaque `next_cursor`。cursor SHALL 绑定规范化 q 的 SHA-256、版本、最后结果的 update_time 和 session_id；不同 q 复用 cursor SHALL 返回 400 INVALID_SEARCH_CURSOR。无下一页时响应 SHALL 包含空字符串 next_cursor。搜索响应 SHALL NOT 包含精确 count，也 SHALL NOT 为 count 执行第二次全匹配查询。

#### Scenario: 同会话多次命中只返回一次

- **WHEN** 一个会话的三条可搜索消息都匹配关键词
- **THEN** 结果只包含一个会话条目，其 match 来自其中最新的消息

#### Scenario: 第二页无重复且无遗漏

- **WHEN** 第一页按 update_time/session_id 返回满页且存在更多结果，客户端携带 next_cursor 请求下一页
- **THEN** 下一页严格从该排序 tuple 之后继续，不重复第一页条目

#### Scenario: 游标不能跨关键词复用

- **WHEN** 客户端把 q=A 得到的 cursor 用于 q=B
- **THEN** 返回 400 INVALID_SEARCH_CURSOR且不查询数据库
### Requirement: 搜索响应包含有界定位信息与纯文本摘要

响应 SHALL 包含 `sessions`、生效的 `limit` 和 `next_cursor`。每个会话条目 SHALL 包含 session_id、title、update_time 和一个 match；match SHALL 包含 message_id、trace_id、msg_index、msg_time、role 和 snippet。

snippet SHALL 在服务端以 rune-safe 方式截取，最多 240 runes；能定位原始关键词时显示其附近文本，否则使用代表正文开头。snippet SHALL 为纯文本，不包含服务端生成的 HTML 高亮，接口 SHALL NOT 为生成 snippet 返回整段 MEDIUMTEXT 或执行额外逐会话查询。

#### Scenario: 命中摘要可用于列表展示

- **WHEN** 代表消息正文长度超过 240 runes且包含关键词
- **THEN** 返回的 snippet 不超过 240 runes、保留合法 UTF-8，并尽量以关键词附近文本为中心

#### Scenario: 分词命中但无原始子串时安全降级

- **WHEN** FULLTEXT 命中但正文无法定位完整原始 q
- **THEN** snippet 使用代表正文开头的有界纯文本，不因此报错或返回 HTML
### Requirement: 搜索资源消耗与性能验证

搜索 SHALL 使用固定 5 秒数据库 deadline，超时或取消 SHALL 返回 503 `SEARCH_UNAVAILABLE` 并记录带 trace_id 的日志；其他存储错误使用统一 500。搜索 SHALL NOT 读取 Redis 消息缓存，且一次请求 SHALL 使用固定数量 SQL 获取会话、代表命中和标题，禁止 N+1 查询。

PostgreSQL 后端的实现验收 SHALL 在目标服务器上进行，数据 SHALL 采用线上形态：会话与消息的关联、百万级消息、用户数据量偏斜。查询 SHALL 覆盖中文、英文、常见词、代码标识符，以及数据量最大的用户。验收 SHALL 分别记录冷缓存与暖缓存下的延迟和执行计划，并保存结果查询的 `EXPLAIN ANALYZE` 证据。暖态延迟目标为 p95 不超过 50 ms、p99 不超过 200 ms；冷缓存（数据库重启且操作系统页缓存清空后）下的首次查询不超过 1 秒。fake 或 SQL mock 测试 SHALL NOT 被当作性能验证。

迁移期 MySQL 后端的验收 SHALL 保持原有要求：在真实 MySQL 8.0 上验证并保存 `EXPLAIN ANALYZE` 证据。

#### Scenario: 查询超时受控失败

- **WHEN** 搜索 SQL 超过 5 秒仍未完成
- **THEN** 请求返回 503 SEARCH_UNAVAILABLE，数据库 context 被取消，日志可按 trace_id 定位

#### Scenario: 多用户执行计划经过验证

- **WHEN** 实施者在包含多个用户及大量消息的目标后端数据上运行结果查询
- **THEN** EXPLAIN ANALYZE 证据显示实际访问路径与资源消耗，并据此确认或调整查询，而非仅依赖索引存在的假设

#### Scenario: 数据量大的用户冷缓存首次搜索在目标内完成

- **WHEN** 缓存为冷，数据量最大的用户用常见词发起第一次搜索
- **THEN** 请求在 1 秒内返回，该次延迟和执行计划被记入验收证据
