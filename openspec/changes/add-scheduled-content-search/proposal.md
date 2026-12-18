## Why

定时任务及其会话持续增长，现有列表只有时间、任务和分页条件，用户无法通过任务名称/指令、会话标题或消息正文快速定位目标。普通会话内容搜索明确排除 scheduled 表组，因此需要一套独立且保持 owner/source 隔离的定时内容检索能力。

## What Changes

- 新增 `GET /api/v1/scheduled-tasks/search`，按当前用户未删除任务的 `name` 和 `prompt` 进行全文关键词搜索，并返回可直接定位和编辑的当前任务设置。
- 新增 `GET /api/v1/scheduled-sessions/search`，通过必填 `scope=title|content` 分类搜索会话标题或消息正文；`task_id` 始终可选，缺省时搜索当前用户的全部任务会话。
- 两类搜索统一采用 2–100 runes 的 `q`、默认 20/最大 100 的 `limit`、绑定查询条件的 opaque cursor 和稳定排序；不提供精确 `count`，不采用跨后端难以一致的相关性分数分页。
- 会话正文搜索按 session 去重并返回最新匹配消息的有界纯文本摘要及 task/occurrence/run 定位信息；标题搜索只匹配当前标题，不返回消息命中。
- 任务搜索经 authenticated Scheduler RPC 完成，API 不直接读取 Scheduler 自有任务表；会话搜索只读取 scheduled 表组，不读取普通会话、Redis 消息缓存或删除归档。
- 为 MySQL 增加 ngram FULLTEXT 索引，为 PostgreSQL 增加 owner/task/scope 可参与索引访问的 BM25 检索结构，并以真实双后端数据和执行计划验证大数据量行为。
- 更新内部 proto、OpenAPI、行为规格及部署/迁移文档；新增接口和索引均为向后兼容变更，不增加 Agent 工具，不开放自由重跑或任务会话写入。

## Capabilities

### New Capabilities

- `scheduled-content-search`: 定义定时任务名称/指令搜索、任务会话标题/正文分类搜索、owner/task/source 隔离、稳定游标、结果摘要、资源限制、双后端索引和性能验收契约。

### Modified Capabilities

无。现有普通会话搜索仍排除 scheduled 表组；现有任务及任务会话列表、详情和执行语义保持不变。

## Impact

- HTTP/服务：`pkg/handler/`、`pkg/service/`、`pkg/model/`、`pkg/cursor/`、路由与依赖装配。
- Scheduler：`api/proto/scheduler/v1/scheduler.proto` 及生成绑定、`pkg/scheduledcontrol/`、`services/scheduler/internal/{rpc,task,store}/`，以及 RPC 方法授权。
- 存储：`pkg/store/mysql/`、`pkg/store/dialect/` 和 Scheduler store；新增 MySQL 与 `migrations/postgres/` 顺序迁移及检索结构。
- 契约与运维：`api/openapi.yaml`、`docs/scheduled-tasks.md`、搜索部署/性能/回滚文档。
- 验证：handler/service/store/RPC 测试、集成测试、真实 MySQL 8.0 与 PostgreSQL 17 测试及代表性数据上的 `EXPLAIN ANALYZE`；沿用 `migrate-store-to-postgres` 的双后端约束，不引入语义搜索或新的搜索服务依赖。
