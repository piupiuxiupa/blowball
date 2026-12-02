## Context

四个目标列表当前有两条读取链路：普通会话与定时任务会话由 API 直接读取 MySQL；定时任务与运行记录由 API 经内部 Scheduler gRPC 读取 Scheduler 自有表。普通 `GET /api/v1/sessions` 当前无分页并返回全部记录，其余三个接口已有默认 20、最大 100 的 `limit/offset`，但响应均没有分页总数。

现有列表 SQL 已按 owner 隔离，任务列表排除软删除记录，定时会话支持可选 `task_id`。普通列表还会在查询后补充 Redis active-run 与可选 queue-depth 状态，因此数据库分页也必须发生在这些按条目补充操作之前。MySQL 8.0 支持降序索引；现有数据库不会自动应用新迁移。

## Goals / Non-Goals

**Goals:**

- 为四个列表提供统一、可测试的时间范围、分页和精确总数契约。
- 普通会话、任务和定时会话支持创建时间与更新时间；运行记录支持计划执行时间。
- 让筛选、计数、排序和分页使用一致的 owner/task/软删除条件，避免过滤后计数与页面数据不一致。
- 用动态参数化 SQL 和覆盖联合索引避免全量读取、可选条件 `OR`、不必要的标题 JOIN 及可避免的 filesort。
- 保持 Scheduler 内部 RPC 的鉴权、校验与滚动升级兼容性，并明确迁移和发布顺序。

**Non-Goals:**

- 不修改会话消息游标读取、详情、删除、转换或运行控制接口。
- 不为运行记录增加 `create_time`、`update_time`、`started_at` 或 `finished_at` 筛选；仅使用 `scheduled_for`。
- 不引入 keyset/cursor 分页、`has_more`、近似计数、Redis 计数缓存或按天统计表。
- 不增加标题、状态或全文搜索，也不改变普通会话列表条目字段；按创建时间筛选不要求额外返回 `create_time`。
- 不在本仓库实现前端分页组件，但必须同步 OpenAPI 和前端生成客户端并完成调用方适配。

## Decisions

### 1. 使用共享的可选时间过滤契约

四个接口接受 `start_time`、`end_time`、`limit`、`offset`。普通会话、任务和定时会话还接受 `time_field=create_time|update_time`；运行记录只允许省略 `time_field` 或显式传 `scheduled_for`，以识别误用而不是静默忽略。

默认值保持资源语义：

| 资源 | 默认 time_field | 第二排序键 |
| --- | --- | --- |
| 普通会话 | `update_time` | `session_id DESC` |
| 定时任务 | `create_time` | `task_id DESC` |
| 定时任务会话 | `update_time` | `session_id DESC` |
| 任务运行记录 | `scheduled_for` | 内部 `id DESC` |

HTTP 层使用 `time.RFC3339` 解析边界，立即转换为 UTC；SQL 参数使用 `time.Time`，不依赖本地时区字符串。范围为 `[start_time, end_time)`，允许只传一侧。非法字段返回 400 `INVALID_TIME_FIELD`；非法时间、无效 protobuf 时间或 `start_time >= end_time` 返回 400 `INVALID_TIME_RANGE`。分页继续返回 `INVALID_PAGINATION`，大于 100 的 limit 仍钳制为 100。

普通会话与其他接口一样默认 `limit=20, offset=0`，响应始终回传 `limit`、`offset`。这是已接受的破坏性变更，不保留无参数全量模式。

### 2. 时间字段同时决定筛选和排序

`time_field` 存在时，WHERE 和 ORDER BY 使用同一个白名单列；未传时使用表中默认值。这样范围扫描可以直接按索引顺序读取页面，避免在 `create_time` 上过滤后再按 `update_time` 做全匹配集 filesort。显式选择非默认时间字段即同时选择该资源的对应排序，契约和测试必须体现这一点。

第二排序键保证相同时间值下的确定性顺序。所有列名来自服务端固定映射，客户端字符串绝不直接进入 SQL。

### 3. 列表与计数共享 WHERE，但使用两条 SQL

每个 store 为一次列表操作构造一份结构化过滤条件和一份 WHERE/args：owner、可选 task、任务软删除和实际存在的时间边界只添加一次。移除定时会话 `(? = '' OR s.task_id = ?)` 形式，避免可选 `OR` 干扰索引选择。

- 计数：`SELECT COUNT(*) FROM <主表> WHERE <相同条件>`，不 JOIN 标题表，返回 `int64`。
- 页面：保留标题 JOIN 和现有返回字段，使用相同 WHERE、白名单 ORDER BY、`LIMIT ? OFFSET ?`。
- 响应：`count` 是分页前的精确匹配总数，不是 `len(page)`；即使页面为空也返回该总数。计数失败时整个请求失败，不返回缺失或伪造的计数。

`COUNT(*)` 在 InnoDB 中统计索引记录，不展开读取所有列；非空主键计数没有性能优势。两个语句采用普通短查询，不引入长事务或跨请求快照。并发写入下单个语句的计数仍精确，但页面和计数可能反映相邻时刻，这与其他 offset 列表一致。

### 4. Scheduler RPC 使用强类型时间和 int64 计数

`ListTasksRequest`、`ListOccurrencesRequest` 增加可选 protobuf `Timestamp` 边界和受控 `time_field`；对应 response 增加 `int64 count`。保留现有字段编号和未使用的 `next_cursor`，不改变旧客户端默认请求语义。

API handler 负责 HTTP 格式解析；Scheduler RPC/service 仍须检查 protobuf 时间有效性、字段白名单和区间次序，防止其他内部调用方绕过校验。store 返回页面和计数，RPC 原样传播。`pkg/rpcx` 将 `INVALID_TIME_FIELD`、`INVALID_TIME_RANGE` 注册为 400/InvalidArgument 域错误并保留 wire code。scheduled-task agent 工具不传新参数，继续使用默认列表行为。

### 5. 用一组最终索引覆盖真实访问路径，避免重复索引

新增一个顺序迁移，将索引调整为以下最终形态；替换旧索引时不保留同前缀的冗余副本：

| 表 | 最终历史查询索引 |
| --- | --- |
| `sessions` | `(user_id, update_time DESC, session_id DESC)`；新增 `(user_id, create_time DESC, session_id DESC)` |
| `scheduled_tasks` | `(user_id, deleted_at, create_time DESC, task_id DESC)`；新增 `(user_id, deleted_at, update_time DESC, task_id DESC)` |
| `scheduled_sessions` 无 task 过滤 | `(user_id, update_time DESC, session_id DESC)`；新增 `(user_id, create_time DESC, session_id DESC)` |
| `scheduled_sessions` 有 task 过滤 | 将现有 task-created 索引扩为 `(task_id, user_id, create_time DESC, session_id DESC)`；新增 `(task_id, user_id, update_time DESC, session_id DESC)` |
| `scheduled_task_runs` | 将 history 索引扩为 `(task_id, user_id, scheduled_for DESC, id DESC)`，使 owner 条件的计数也可覆盖；现有 slot 唯一索引继续服务物化路径 |

task 前缀保留使其他按 task 等值读取仍可使用索引。不要在实现之外另加 create/update 组合索引；以这些实际查询路径为限，控制写入放大。

迁移后在代表性数据量上对以下矩阵执行 `EXPLAIN ANALYZE`：默认查询、create/update 单边与双边范围、定时会话有/无 `task_id`、空结果和较大 offset。验收重点是使用预期索引、计数覆盖 WHERE、页面无可避免范围之外的 filesort，并记录实际扫描行数。

### 6. 保留 offset，运行状态只补充当前页

页码总数与任意页跳转是明确需求，因此继续使用 offset。普通会话取得当前页后，才调用 `ActiveRuns` 和可选的逐会话 queue-depth 读取；不得先读取全部会话再在 Go 中过滤或分页。运行记录的 `content_deleted` 补充也仅处理当前页。

深分页仍会跳过 offset 条索引记录，精确计数仍与匹配索引项数成正比；本期接受这一成本。未来只有实际指标证明不足时才另立游标分页或计数物化变更。

## Risks / Trade-offs

- 普通会话旧客户端无参数请求只能看到 20 条 → 标记 BREAKING，OpenAPI 与前端同步发布，并在发布说明中明确默认分页。
- 新 API 与旧 Scheduler 混用时过滤可能被忽略、count 缺失 → 先发布 Scheduler，再发布 API；回滚按前端/API、Scheduler 的逆序进行。
- 多个时间字段索引增加写入与存储成本 → 只建立表中所列访问路径，替换冗余索引，不增加运行记录的额外时间索引。
- 大范围内精确 COUNT 和大 offset 仍可能缓慢 → 使用覆盖索引、限制 limit、记录 EXPLAIN ANALYZE；不以近似值或陈旧缓存冒充精确 count。
- 并发更新会导致相邻请求间页面移动或 count 与页面处于不同瞬间 → 明确列表为弱一致读；使用稳定第二排序键消除同值不确定性，但不承诺跨请求快照。
- API/Agent 与 Scheduler 的 DSN 时区设置不同 → 所有边界在入口转为 UTC，RPC 使用 Timestamp，并用非 UTC 输入测试半开边界。
- 大表索引迁移可能耗时 → 在 MySQL 8.0 上用在线 DDL 能力执行，先评估表大小和复制延迟，迁移完成后才开放新查询流量。

## Migration Plan

1. 在测试环境构造有足够区分度的数据，应用新迁移并对查询矩阵执行 `EXPLAIN ANALYZE`。
2. 生产先执行索引迁移；新增/替换索引不改变旧代码行为。
3. 重新生成 protobuf，先部署 Scheduler。旧 API 不传新字段，wire 兼容；旧响应忽略新增 count。
4. 更新 `api/openapi.yaml`，部署 API，再在 `blowball-frontend` 执行 `npm run generate-api` 并同步发布分页调用方。
5. 验证四个接口的默认页、两种会话时间字段、半开边界、count、空页和 owner 隔离，并更新 `docs/scheduled-tasks.md`。

回滚时先回滚前端与 API，再回滚 Scheduler。新索引可以安全保留；确需回滚数据库时，在无新查询流量后执行反向索引迁移，不与二进制回滚混为同一步骤。

## Open Questions

无。接口范围、普通列表默认 20 条、会话双时间字段、运行记录使用 `scheduled_for`、精确 count 和排序取舍均已确认。
