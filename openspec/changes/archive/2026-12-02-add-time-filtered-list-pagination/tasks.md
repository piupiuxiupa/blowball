## 1. 数据库与内部契约基础

- [x] 1.1 新增顺序 MySQL 迁移，按 design.md 的最终形态新增或替换 `sessions`、`scheduled_tasks`、`scheduled_sessions`、`scheduled_task_runs` 历史查询索引；验证全新数据库连续迁移和已有数据库手动迁移都得到预期索引，且不保留同前缀冗余副本。
- [x] 1.2 扩展 `ListTasksRequest`/`ListOccurrencesRequest` 的可选时间边界和 time_field，以及对应 response 的 int64 count；保留原字段编号和 next_cursor，运行 `make proto` 并检查生成代码 diff。
- [x] 1.3 为 `INVALID_TIME_FIELD`、`INVALID_TIME_RANGE` 增加 rpcx 域错误、gRPC InvalidArgument 和 HTTP 400 映射及测试，确保稳定 code 跨 RPC 保留且未知错误仍按原规则处理。

## 2. 公共 HTTP 过滤与分页解析

- [x] 2.1 实现四个 handler 可复用的时间范围解析和现有分页解析组合：校验 time_field 白名单、RFC3339、单侧边界、`[start,end)` 区间次序并转 UTC；runs 仅接受空值或 scheduled_for，普通 sessions 无参数也返回 limit=20/offset=0。
- [x] 2.2 添加解析/ handler 契约测试，覆盖默认字段、显式非默认字段、非法字段、非法时间、相等或倒置区间、limit 钳制与非法 offset，并断言无效请求不会进入 store/RPC。

## 3. 普通会话与定时会话直读链路

- [x] 3.1 重构普通会话列表 store/service 接口以接收结构化时间过滤和 limit/offset 并返回 int64 count；用同一组动态 WHERE/args 执行主表 COUNT(*) 与带标题的分页 SELECT，加入白名单时间列排序和 session_id DESC，更新 MySQLStore 接口及测试 fakes。
- [x] 3.2 更新普通会话 handler 响应为 sessions/count/limit/offset，确保 ActiveRuns 和可选 queued_count 只处理数据库返回的当前页；添加默认 20 条、精确 count、create/update 筛选、半开边界、空页、owner 隔离和状态标记测试。
- [x] 3.3 重构定时会话 store/service 列表链路，移除可选 task_id 的 OR 条件，复用同一 WHERE/args 完成无标题 JOIN 的 COUNT(*) 与当前页查询；覆盖有/无 task_id、create/update、单/双边范围和 session_id 稳定排序。
- [x] 3.4 更新 scheduled-sessions handler 的过滤参数与 count 响应，添加默认分页、组合 task/owner/time 过滤、空页和独立 scheduled 表组测试，确认普通表无记录时不发生跨表 fallback。

## 4. Scheduler 与 API 定时任务链路

- [x] 4.1 修改 Scheduler store 的 ListTasks/ListOccurrences，使用结构化过滤、动态参数化 WHERE、主表 COUNT(*) 和白名单排序返回页面及 int64 count；任务保留 deleted_at IS NULL，运行保留 user_id/task_id 条件。
- [x] 4.2 添加 Scheduler store 测试，覆盖任务 create/update 筛选和软删除排除、runs scheduled_for 半开区间、相同时间值的 ID 次序、空页真实 count，以及其他 owner/task 数据不进入页面或计数。
- [x] 4.3 更新 Scheduler task service 与 RPC server，校验 protobuf Timestamp、字段白名单和区间次序，在 SQL 前拒绝无效内部调用，并传播 count 与稳定错误码；验证不传新字段的旧调用保持默认分页和排序。
- [x] 4.4 更新 API ScheduledTaskHandler 的 List 与 Runs，将 HTTP 时间过滤转换为 UTC protobuf Timestamp并回传 count；运行条目仍只对当前页补充 content_deleted，scheduled-task agent 工具不传新字段且既有行为不变。
- [x] 4.5 添加 API↔Scheduler RPC 测试，覆盖任务与运行记录的有效过滤、count、400 错误码映射、空结果和旧式默认请求，确认新响应字段不会影响只读取 tasks/runs 的旧调用方。

## 5. OpenAPI、前端与运维文档

- [x] 5.1 更新 `api/openapi.yaml` 四个路径的参数、400 错误说明和 response schema，将 count/limit/offset 标记为必需并更新示例；明确普通 sessions 默认 20 条的 BREAKING 语义、半开区间及 time_field 同时控制排序。
- [x] 5.2 将 OpenAPI 同步到 `blowball-frontend` 并运行 `npm run generate-api`，适配普通会话及定时任务相关列表调用方使用 count/limit/offset；执行前端现有类型检查或测试，记录该独立仓库的实际修改与验证结果。
- [x] 5.3 更新 `docs/scheduled-tasks.md` 的列表参数、count 示例和排障说明，写明索引→Scheduler→API→前端发布顺序、逆序回滚及现有数据库需手动应用迁移。

## 6. 集成与性能验证

- [x] 6.1 在集成测试中覆盖四个已挂载路由的默认页、时间过滤、count、offset 空页和鉴权/owner 隔离，使用带非 UTC offset 的 RFC3339 输入验证 UTC 转换及开始包含、结束排除。
- [x] 6.2 在代表性 MySQL 数据量上执行 design.md 的 EXPLAIN ANALYZE 矩阵，确认默认与 create/update 查询使用预期联合索引、计数不 JOIN 标题且覆盖过滤条件、定时会话 task 分支正确，并记录扫描行数、filesort 和较大 offset 的实际表现。
- [x] 6.3 完成全部代码和测试后运行 `make test`、`go test ./test/integration/...`、`make lint`、`make build-all` 及前端验证命令；只有实际通过的检查才标记完成，并记录任何无法在本环境执行的 MySQL/前端验证。
