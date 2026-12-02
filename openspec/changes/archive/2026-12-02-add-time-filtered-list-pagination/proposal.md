## Why

普通会话列表当前一次返回全部记录，定时任务相关列表虽已有 `limit/offset`，但都缺少时间范围筛选和分页总数。随着历史数据增长，前端无法高效构建带页码的历史查询界面，后端也会承受不必要的全量读取、响应序列化及运行状态补充开销。

## What Changes

- 为 `GET /api/v1/sessions`、`GET /api/v1/scheduled-tasks`、`GET /api/v1/scheduled-sessions` 和 `GET /api/v1/scheduled-tasks/{task_id}/runs` 增加 RFC3339 `start_time` / `end_time` 半开区间筛选，允许仅提供单侧边界。
- 普通会话、定时任务和定时任务会话支持 `time_field=create_time|update_time`；运行记录按 `scheduled_for` 筛选。时间字段同时控制筛选和降序排序，并增加稳定 ID 次序作为第二排序键；未指定时保留各接口现有默认时间字段及排序。
- 四个列表响应新增精确 `count`，表示应用 owner、task、软删除和时间条件后、分页前的记录总数；空页仍返回真实总数。
- 四个列表统一使用默认 `limit=20`、最大 100、默认 `offset=0`。**BREAKING**：普通 `GET /api/v1/sessions` 无参数请求由返回全部记录改为仅返回第一页，前端必须同步接入分页。
- 在 MySQL 中通过共享过滤条件、主表独立 `COUNT(*)` 和匹配联合索引实现查询；不引入计数缓存、近似计数或 `SQL_CALC_FOUND_ROWS`。
- 扩展 Scheduler 列表 RPC 以传递时间条件并返回计数，同步 OpenAPI、前端生成客户端、行为规格和部署文档；发布顺序要求为索引、Scheduler、API、前端。

## Capabilities

### New Capabilities

无。

### Modified Capabilities

- `session-management`: 普通会话列表改为统一分页，增加创建时间/最近活跃时间筛选、筛选后总数和确定性排序，同时保留运行中与排队状态标记。
- `scheduled-agent-tasks`: 定时任务列表增加创建/更新时间筛选和总数；任务运行记录增加按计划执行时间筛选和总数，并保持 owner-only 与软删除语义。
- `scheduled-task-sessions`: 定时任务会话列表增加创建/更新时间筛选和总数，定义其与可选 `task_id` 过滤、分页及独立表组行为的组合语义。

## Impact

- HTTP handler/service/store：`pkg/handler/session.go`、`pkg/service/session.go`、`pkg/service/deps.go`、`pkg/handler/scheduled_session.go`、`pkg/service/scheduled_session.go`、`pkg/handler/scheduled_task.go`、`pkg/store/mysql/session.go`。
- Scheduler：`api/proto/scheduler/v1/scheduler.proto` 及生成代码、`services/scheduler/internal/rpc/server.go`、`services/scheduler/internal/task/service.go`、`services/scheduler/internal/store/store.go`；`pkg/rpcx` 增加新时间过滤错误码的 gRPC/HTTP 映射。
- 数据库：新增顺序迁移，为普通会话、定时任务和定时任务会话补充时间筛选/排序索引；现有数据库需要按项目迁移规则手动执行，并使用 `EXPLAIN ANALYZE` 验证代表性查询。
- 契约与客户端：`api/openapi.yaml`、独立 `blowball-frontend` 仓库的生成 API 与分页调用方。
- 规格与运维：上述三个 capability 的 delta specs、`docs/scheduled-tasks.md` 及相关发布说明。无新增第三方依赖。
