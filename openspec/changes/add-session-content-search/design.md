## Context

会话列表由 `SessionService.ListSessions` → `SessionStore.ListSessionsWithTitle` 提供，owner 条件和 `(user_id, update_time DESC, session_id DESC)` 索引已经存在。消息正文在 MySQL `messages.content MEDIUMTEXT`，Redis 只是整段历史读缓存，不能承担跨会话检索。现有消息索引只服务单会话 `(session_id, msg_time/msg_index)` 读取。

部署基线已经是 MySQL 8.0，支持 InnoDB FULLTEXT 与内置 `ngram` parser。搜索只涉及 apiserver 的 CRUD 分区，不应让 agent 服务获得新查询路由。

## Goals / Non-Goals

**Goals:**

- 通过一个 API 按正文定位当前用户的普通会话，并返回可用于展示和定位的命中信息。
- 中文使用 ngram 全文索引，避免 `%q%` 内容扫描。
- 在查询、去重、排序和分页各层保持 owner 隔离、确定性和有界资源消耗。
- 让现有数据库有明确、可回滚的索引迁移路径。

**Non-Goals:**

- 不搜索标题、scheduled 会话、子 Agent、工具参数/结果、reasoning 或删除归档。
- 不引入 Elasticsearch/Meilisearch 等新服务，不建立第二份消息写路径。
- 不承诺任意子串、模糊拼音、语义/向量搜索或跨字段相关性排序。
- 不改变现有会话列表的 offset/count 契约。

## Decisions

### D1: 直接在 messages.content 上建立 ngram FULLTEXT

新增 `idx_messages_content_ngram`：`FULLTEXT (content) WITH PARSER ngram`，查询使用参数绑定的 `MATCH(m.content) AGAINST (? IN NATURAL LANGUAGE MODE)`。禁止用 `LIKE '%...%'` 作为正常搜索路径。

相较独立搜索表/服务，该方案没有双写一致性和回填问题。代价是全文索引会覆盖包括非搜索角色在内的全部消息内容，并增加写放大与磁盘占用；先用部署规模验证，只有实测证明过滤和索引体积不可接受时才考虑独立 projection，不在本变更预先引入。

关键词 trim 后要求 2–100 runes；默认 ngram_token_size=2 下拒绝单 rune 查询，避免静默空结果。自然语言模式不暴露 boolean-mode 操作符，也不把用户输入拼接成 SQL。

### D2: 一个 SQL 同时施加全文、owner、角色和存活会话条件

Store 查询从 `messages m` 连接普通 `sessions s`，逻辑条件至少包含：

- `s.user_id = <authenticated user>`；
- 全文 MATCH；
- `role='user' AND agent='user' AND event_type='message'`，或 root assistant 的 `agent='Confucius'`、空 `run_id`/`agent_instance_id`、正文型 `event_type`；
- 工具占位、reasoning、agent lifecycle、子 Agent 行全部排除。

连接 live `sessions` 天然排除已 purge 的删除会话；不得查询 `messages_deleted` 或 scheduled_messages。标题只在当前页 join，Redis 不参与。

MySQL 优化器可选择全文或 owner 索引作为驱动顺序，因此“SQL 写了 owner”不等于性能已证明。实施必须用多用户真实 MySQL 数据执行 `EXPLAIN ANALYZE`，检查实际读取行数、全文索引使用、临时表/filesort 和耗时；必要时在不改变隔离语义的前提下调整 derived table/CTE 或 join order。

### D3: 会话级去重并采用绑定查询的 keyset cursor

每个会话只返回一个代表命中：该会话内最新匹配消息，按 `(msg_time DESC, id DESC)` 选择。会话结果按 `(s.update_time DESC, s.session_id DESC)` 排序，与现有历史列表体验一致；不使用不稳定的相关性浮点分排序。

cursor 为 base64url 编码的 versioned JSON，包含规范化 q 的 SHA-256、最后一条的 update_time（含数据库精度）和 session_id。下一页追加严格位于该 tuple 之后的条件，并取 `limit+1` 判断是否还有后续。cursor 与不同 q 混用、解码失败、版本/字段非法或时间非法均返回 400 `INVALID_SEARCH_CURSOR`。响应不包含精确 count，也不执行第二次 COUNT(DISTINCT) 查询。

`limit` 默认 20，合法范围 1–100；缺失 cursor 表示第一页。无更多结果时 `next_cursor` 省略或为空字符串，OpenAPI 中固定一种表示（本设计选择空字符串且字段始终存在）。

### D4: 返回一个代表消息和有界纯文本 snippet

结果包含 session_id/title/update_time，以及 match 的 message_id、trace_id、msg_index、msg_time、role、snippet。前端可用 session_id 打开会话，并用 trace_id/msg_index/msg_time 辅助定位；本变更不修改消息分页 API 或发明“跳转到任意行”的新游标语义。

snippet 在 Go 中从代表消息生成，rune-safe 且最多 240 runes：能对规范化 q 做不区分大小写定位时居中截取，否则取正文开头并加省略号。响应只含纯文本，不返回 `<mark>` 等 HTML，不执行前端信任的高亮标记。大正文只允许在代表行查询中出现，不能为每个会话额外查询全部消息。

### D5: 固定资源边界与显式错误

每次搜索使用带 5 秒 deadline 的 DB context；超时/取消映射为 503 `SEARCH_UNAVAILABLE`，其他存储错误走统一 500。limit/q/cursor 在任何 SQL 之前校验。一次请求只允许固定数量的 SQL（目标为一条结果查询），禁止 N+1 snippet、标题或会话详情查询。

单元测试覆盖参数、游标、scope、去重和 snippet；真实 MySQL 集成/发布验证覆盖 ngram 语义、索引计划和多用户性能。fake MySQL 的 SQL 匹配测试不能替代 FULLTEXT 实测。

### D6: 索引迁移与代码发布解耦

新 fresh volume 由顺序 migration 自动建索引；既有数据库按项目惯例手工执行。上线前先评估大表 DDL 的磁盘、耗时和锁行为，不在 migration 中未经验证地声明 `LOCK=NONE`。

回滚先下线/回滚搜索代码和路由，再择机 `DROP INDEX idx_messages_content_ngram`；保留索引不影响旧代码，删除索引前必须确保新版搜索流量已停止。

## Risks / Trade-offs

- [全文索引驱动时先命中其他用户的大量消息] → owner join 始终在查询中；用多用户 EXPLAIN ANALYZE 验证，必要时调整 derived table/join order，不能在应用层放开后再过滤。
- [ngram 对单字、常见二元组或英文词的语义与用户预期不同] → 最小长度校验、明确全文而非子串语义，并用中文/英文/常见词测试记录行为。
- [窗口函数或分组在返回一页前仍处理全部命中] → limit+1 只限制返回，不宣称消除匹配成本；以真实计划评估 CTE/grouping，设置 5 秒超时。
- [大表新增全文索引导致 DDL 或磁盘压力] → 预先评估、低峰执行、监控磁盘与复制延迟，保留代码先回滚的方案。
- [snippet 泄露或 XSS] → owner 在 SQL 中过滤，snippet 为纯文本且由前端正常转义，不生成 HTML 高亮。

## Migration Plan

1. 在测试 MySQL 8.0 应用 migration，验证已有行无需回填即可搜索。
2. 对代表性生产规模备份/副本执行 DDL 和 EXPLAIN ANALYZE，通过性能门禁后发布。
3. 既有环境手工执行 `036_session_content_search.sql`，再发布 apiserver 和前端。
4. 回滚代码/流量后再决定是否 DROP INDEX；旧版本不需要该索引。

## Open Questions

无产品契约待决。具体部署的数据量与可接受 p95 延迟属于实施期间的性能基线任务，不改变本设计契约。
