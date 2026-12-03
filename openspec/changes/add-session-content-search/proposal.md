## Why

现有历史列表只能按时间和标题浏览，用户无法通过记得的对话正文定位旧会话。直接在 `messages.content MEDIUMTEXT` 上使用前后通配 `LIKE` 会随着消息量增长退化为大量内容扫描，因此需要同时提供搜索契约和可验证的索引方案。

## What Changes

- 新增鉴权的 `GET /api/v1/sessions/search`，接收 `q`、`limit` 和可选 `cursor`，按会话返回内容命中结果及一个代表性纯文本 snippet；采用稳定游标分页，不提供昂贵的精确总数。
- 搜索范围限定为当前用户的普通存活会话中的用户消息与 Confucius 顶层 assistant 正文；排除子 Agent、reasoning、工具载荷、scheduled 会话和已删除归档。
- 在 MySQL 8.0 `messages.content` 上新增 `ngram` FULLTEXT 索引，查询同时使用全文条件、owner 连接和消息类型过滤，并按会话去重、按 `(update_time, session_id)` 稳定降序排列。
- 对空、过短、过长关键词和非法游标进行入口校验；限制页大小和查询执行时间，不读取 Redis 消息缓存，不执行逐会话 N+1 查询。
- 明确 `ngram` 全文检索不等同于任意子串匹配，并以中文、英文、短查询、常见词和多用户大数据量的真实 MySQL 测试及 `EXPLAIN ANALYZE` 验证语义和性能。
- 既有会话列表、消息分页、删除和 scheduled-session API 保持不变。

## Capabilities

### New Capabilities

- `session-content-search`: 定义搜索路由、关键词与游标契约、搜索范围、owner 隔离、结果/snippet、全文索引、稳定分页和性能验证要求。

### Modified Capabilities

- `api-server`: API 角色的会话路由目录增加静态 `GET /api/v1/sessions/search`，agent 角色不注册该 CRUD 查询。

## Impact

- 新增一个顺序 migration（预计 `036_session_content_search.sql`）以及 MySQL store、session service、handler 和 API router 的搜索路径。
- 更新 `api/openapi.yaml`，复制到 `blowball-frontend` 并运行 `npm run generate-api`；前端增加搜索入口和会话定位。
- 既有数据库必须手工应用 migration；大表建全文索引的耗时、空间和锁行为需在发布前评估，并准备 DROP INDEX 回滚步骤。
- 无新增搜索服务、外部依赖或 Redis 数据结构。
