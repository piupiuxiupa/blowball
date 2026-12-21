## Context

现有 `GET /api/v1/sessions/search` 已定义普通会话正文搜索的输入校验、session 去重、稳定 keyset cursor、纯文本摘要和 5 秒资源限制，但其规格和存储实现都明确排除 scheduled 表组。定时任务列表、运行列表和任务会话列表只有结构化时间/任务条件，无法按文本定位。

两类新搜索经过不同的既有所有权边界：任务定义由独立 Scheduler 独占，API 只能通过 authenticated Scheduler RPC 访问；任务会话由主服务通过 source-bound `ScheduledSessions` 和 scheduled `SessionStore` 读取。当前又处于 MySQL/PostgreSQL 双后端共存期，任何 store 和迁移变更都必须在两个真实后端验收。

已确认调用方需要独立 HTTP 搜索端点。任务会话搜索必须能在不指定 task 时跨当前用户的全部任务查找，并显式区分标题与正文分类；首期不需要混合 `all` 搜索。

## Goals / Non-Goals

**Goals:**

- 提供任务名称/指令搜索，以及任务会话标题/正文分类搜索。
- 在全部查询和索引路径中保持 owner 隔离、scheduled source 隔离和可选 task 过滤。
- 用稳定游标、有界响应、固定 SQL 数量和数据库 deadline 支持大量历史数据。
- 复用普通会话搜索已验证的输入、游标和摘要原则，同时保留 Scheduler 与主服务的数据所有权。
- 为 MySQL 和 PostgreSQL 提供可迁移、可回滚、可验证执行计划的全文检索结构。

**Non-Goals:**

- 不提供 `scope=all`、跨任务与普通会话的统一搜索、语义/向量/拼音/模糊搜索或任意子串匹配。
- 不搜索 `.cron` 资源文件、工具参数/结果、子 Agent、reasoning、lifecycle 或删除归档。
- 不增加精确 count、相关性分数排序、offset 分页、Agent 搜索工具、自由重跑或任务会话写入。
- 不改变现有列表、普通会话搜索、任务配置、执行恢复和删除语义。

## Decisions

### 1. 使用两个静态 search 路由和独立结果模型

新增：

```text
GET /api/v1/scheduled-tasks/search?q=&limit=&cursor=
GET /api/v1/scheduled-sessions/search?q=&scope=title|content&task_id=&limit=&cursor=
```

静态 `/search` 路由沿用普通 `/sessions/search` 与 `/:session_id` 共存的 Gin 模式，并增加路由回归测试，确保不会被解析为 task/session ID。

任务搜索响应为 `{tasks, limit, next_cursor}`，每个 task 复用完整 `ScheduledTask` DTO。任务会话搜索响应为 `{sessions, limit, next_cursor}`；每个条目包含 `session_id/task_id/occurrence_id/run_id/title/update_time` 和 `match`。`match.type` 为 `title` 或 `content`；标题命中包含有界标题 snippet 且不含消息字段，正文命中包含代表消息的 `message_id/trace_id/msg_index/msg_time/role/snippet`。

两类搜索都返回空字符串 `next_cursor` 表示末页，不返回 count。新增独立模型，不复用缺少 task/occurrence/run 定位信息的普通搜索结果。

### 2. 分类是查询输入，不是查询后的展示分组

任务会话的 `scope` 必填，只接受 `title` 和 `content`，非法或缺失值返回 400 `INVALID_SEARCH_SCOPE`。`task_id` trim 后为空表示未指定；未指定时只省略 task 条件，绝不省略 owner 条件。

- `title` 只查询 scheduled 当前标题；标题更新后使用新标题，不保留标题历史。
- `content` 只查询 scheduled 消息正文，匹配用户完整消息和主 Agent 最终/遗留正文行，沿用普通搜索对工具、子 Agent、reasoning 和 lifecycle 的排除规则。
- 不提供 `all`，避免跨来源代表命中优先级、去重和游标语义。

标题与正文选择不同 SQL 和索引，不先混合读取再在 Go 中分类。其他用户的 task_id 只产生空结果，不通过 404 泄露任务存在性。

### 3. 使用资源各自的稳定时间次序和查询绑定游标

任务结果按 `(update_time DESC, task_id DESC)`，任务会话结果按 `(update_time DESC, session_id DESC)`；正文会话内多条命中按 `(msg_time DESC, id DESC)` 选择最新代表。使用 `limit+1` 探测下一页。

新增独立、版本化 opaque cursor：

- task cursor 绑定规范化 q 的 SHA-256 和最后 `(update_time, task_id)`。
- session cursor 绑定规范化 q、scope、规范化 task_id 的查询指纹和最后 `(update_time, session_id)`。

不同 q、scope 或 task_id 复用 cursor 返回 400 `INVALID_SEARCH_CURSOR`。排序键相同由 ID 打破并列；并发更新只承诺弱一致翻页，不引入快照或相关性浮点分。

### 4. 任务搜索穿过 Scheduler，会话搜索留在 source-bound 主服务

Scheduler proto 新增 `SearchTasks`，请求携带可信 actor、原始 q、limit 和 cursor，响应携带完整 Task 页、生效 limit 和 next cursor。Scheduler service 再次执行 q/limit/cursor 校验，避免仅依赖 API。RPC 方法只授权给提供该 HTTP 能力的主服务身份，不隐式开放给 Agent；API 不提供本地 store fallback。

任务会话在 `ScheduledSessions`/`ScheduledSessionStore` 增加独立搜索入口，参数包含 q、scope、可选 task、limit 和 keyset 位置。现有普通 `SearchSessionContent` 的 scheduled 拒绝保护保持不变；只抽取最小的通用规范化/摘要辅助逻辑，不通过放宽 source guard 复用普通 SQL。

两个 HTTP 入口统一 q/limit/cursor 错误映射。session scope 在主服务校验；task search 的 RPC 错误映射回相同 HTTP 错误码。

### 5. MySQL 使用直接 ngram 索引，PostgreSQL 使用专用检索投影

MySQL 新迁移在以下列建立 FULLTEXT `WITH PARSER ngram`：

- `scheduled_tasks(name, prompt)`；
- `scheduled_titles(title)`；
- `scheduled_messages(content)`。

查询使用绑定参数的自然语言 `MATCH ... AGAINST`，q 不进入 SQL 文本，也不开放 boolean 模式。任务和标题使用固定页面查询；正文使用派生表/窗口选择每个 session 的最新代表，再限制页面。标题和定位字段通过固定 join 获得，禁止逐条查询。

PostgreSQL 新增三个触发器维护的专用投影，避免把不可搜索正文放入 BM25，并把关联 owner/task 带入索引：

- `scheduled_task_search_projection`：只保留未删除任务，包含 `task_id/user_id/update_time/name/prompt`。
- `scheduled_title_search_projection`：每个存活 session 的当前标题，包含 `session_id/user_id/task_id/title`。
- `scheduled_message_search_projection`：只保留可搜索消息，包含 `message_id/session_id/user_id/task_id/msg_time/content`。

任务、标题、消息的 insert/update/delete、任务软删除/恢复和会话删除必须同步投影；迁移同时回填既有行。各自 BM25 索引使用 jieba 正文分词，并把 `user_id`、session 搜索的 `task_id` 作为 literal 查询字段。scope 通过选择不同投影和索引参与访问，而不是先扫描统一大表。

PostgreSQL 查询沿用普通搜索的 page + representative 固定语句模式，结果查询中的 owner/task 条件必须下推到索引访问。两个后端都不使用 `%q%` LIKE 扫描。

### 6. 有界摘要和固定资源预算

snippet 在 store 内从必要的正文生成，最多 240 runes，优先定位原始 q 附近文本，分词命中但无原始子串时退回正文开头；不向 service/API 返回整段 MEDIUMTEXT 仅为生成摘要，不生成 HTML。

搜索不读取 Redis。每次请求使用固定数量 SQL，禁止 N+1。service 为存储调用设置固定 5 秒 deadline；task RPC 同时保留现有认证和调用 deadline。超时、取消或搜索依赖不可用返回 503 `SEARCH_UNAVAILABLE`，其他存储错误使用统一 500。

### 7. 真实数据性能是发布门禁

在代表性 MySQL 8.0 和 PostgreSQL 17 环境构造多用户、单用户数据偏斜、大量任务/会话/消息的数据，覆盖中文、英文、代码标识符、常见词、特殊操作符、可选 task 过滤和深页游标。

保存结果查询的 `EXPLAIN ANALYZE`、索引/投影大小、DDL/回填耗时、写入放大及冷暖缓存延迟。目标与普通 PostgreSQL 搜索一致：暖态 p95 不超过 50 ms、p99 不超过 200 ms，数据库及 OS 页缓存均冷时首次查询不超过 1 秒；两个后端都必须达到发布门槛，fake 或 SQL mock 不能作为性能证据。

## Risks / Trade-offs

- [MySQL ngram 先全局匹配再 owner 过滤可能在常见词或冷缓存下超时] → 用最大用户和跨用户常见词做 EXPLAIN ANALYZE/冷缓存门禁；保留 task 过滤和 5 秒失败边界，未达标不得发布，不能用近似结果冒充成功。
- [三个 MySQL FULLTEXT 索引和三个 PostgreSQL 投影增加磁盘、DDL 和写入放大] → 先在代表性副本测量，索引/投影先于代码上线；触发器只同步必要字段，回滚代码后再择期移除结构。
- [投影触发器或回填遗漏导致搜索结果陈旧] → 覆盖 insert/update/delete、软删除/恢复、会话删除和既有行回填的真实库测试；发布前比较投影与权威表计数及抽样内容。
- [标题与正文使用不同响应 match 形状增加客户端分支] → 用判别字段 `match.type` 和 OpenAPI 明示，标题结果不含消息字段；不引入混合 all 使语义进一步复杂化。
- [并发更新导致页间移动或标题变化] → 明确弱一致读，使用稳定 tuple cursor，不承诺跨请求快照或精确总数。
- [静态 search 与 ID 路由冲突] → 增加 Gin 注册和实际请求回归测试，沿用普通 sessions 的静态路由模式。

## Migration Plan

1. 在代表性副本应用 MySQL/PostgreSQL 顺序迁移，完成既有行索引或投影回填，验证触发器、执行计划、容量和性能门禁。
2. 先部署包含 `SearchTasks` 的 Scheduler；旧 API 不调用新方法，proto 变更保持 wire 兼容。
3. 更新 OpenAPI 并部署 API，注册两个静态搜索路由；验证 owner/source/task/scope、cursor 和依赖失败行为后开放客户端流量。
4. 保存性能与迁移证据，更新 `docs/scheduled-tasks.md` 及搜索运维文档。

回滚时先停止客户端搜索流量并回滚 API，再回滚 Scheduler。普通代码回滚保留新增索引和投影；确需结构回滚时，在确认无新二进制和搜索流量后先移除 PostgreSQL 触发器/投影及 MySQL FULLTEXT 索引，不与二进制回滚混为一步。

## Open Questions

无。独立路由、任务 name/prompt、会话 scope=title|content、可选 task_id、不提供 all、排除工具/资源/子 Agent/reasoning，以及双后端全文索引方案均已确认。
