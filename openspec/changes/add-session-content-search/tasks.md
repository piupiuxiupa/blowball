## 1. Migration 与搜索值对象

- [ ] 1.1 新增 `migrations/036_session_content_search.sql`，在 messages.content 上创建 `idx_messages_content_ngram` FULLTEXT/ngram 索引；验证 fresh MySQL 8.0 初始化、已有消息无需回填及 DROP INDEX 回滚 SQL，不预先声明未实测的 LOCK=NONE。
- [ ] 1.2 定义搜索请求、结果/match 模型和 rune 长度校验（q=2–100、limit=1–100），实现带版本、q SHA-256、update_time、session_id 的 opaque cursor 编解码；测试空/短/长 q、非法 limit/cursor、跨 q cursor 和时间精度。

## 2. MySQL 搜索查询

- [ ] 2.1 在 interactive `SessionStore` 增加内容搜索方法，用参数化 MATCH ... AGAINST NATURAL LANGUAGE MODE 连接普通 sessions 并施加 owner、用户/root 正文类型、空子 Agent 身份和存活会话条件；测试 SQL 不含 LIKE 扫描、不读取 scheduled/deleted/tool_calls，且owner参数来自认证上下文。
- [ ] 2.2 实现会话级最新代表命中 `(msg_time DESC,id DESC)`、`(update_time DESC,session_id DESC)` 排序、keyset 条件和 limit+1 探测；测试同会话去重、跨页无重复、同时间 tie-break、末页 next_cursor=""。
- [ ] 2.3 实现当前页标题 join 与 rune-safe、最多 240 runes 的纯文本 snippet（关键词居中/分词命中时开头降级），测试中英文、emoji、非法高亮输入、长 MEDIUMTEXT 和固定 SQL 次数，禁止 N+1。

## 3. Service、HTTP 与角色接线

- [ ] 3.1 在 SessionService/SessionHandler 暴露搜索方法及 `{sessions,limit,next_cursor}` 响应，所有 q/limit/cursor 校验先于存储调用；添加成功、空结果和统一错误响应测试。
- [ ] 3.2 在 `RegisterAPIRoutes` 注册静态 `GET /api/v1/sessions/search` 并完成 apiserver wiring；测试未认证 401、不会路由到 session_id="search" 的 detail、agent 分区 404。
- [ ] 3.3 为存储调用安装固定 5 秒 context deadline，映射超时/取消为 503 `SEARCH_UNAVAILABLE`、其他错误为统一 500，并验证 trace_id 日志、context 取消和正常请求无残留计时器。

## 4. 真实 MySQL 验证、契约与发布

- [ ] 4.1 在真实 MySQL 8.0 构造多用户和较大消息量数据，验证中文、英文、常见词、特殊操作符、排除范围与跨用户隔离；保存结果查询的 `EXPLAIN ANALYZE`、实际行数/临时表/filesort/耗时证据，必要时调整 CTE/derived table/join order 后重测。
- [ ] 4.2 更新 `api/openapi.yaml`、迁移/回滚 runbook 及 `CLAUDE.md`/`AGENTS.md` 相关约定，记录既有数据库手工执行 036、全文而非任意子串语义、无精确 count 和发布前 DDL/性能门禁。
- [ ] 4.3 将 openapi 复制到 `blowball-frontend` 并运行 `npm run generate-api`，实现搜索输入、游标分页、纯文本 snippet 和按 session_id 定位；验证空结果、错误、末页和跨用户数据不可见。
- [ ] 4.4 运行 store/handler/router 单元测试、真实 MySQL 搜索集成测试及既有会话/删除/scheduled 回归，再运行 `make test` 和 `make lint`。
