## 1. 数据迁移与读取

- [x] 1.1 追加 MySQL/PostgreSQL 同编号迁移，为 `scheduled_sessions` 与 `scheduled_sessions_deleted` 增加可空 `result_viewed`，不回填旧行；同步 MySQL 测试表定义。
- [x] 1.2 在任务会话 store 的列表、详情和删除归档中透传三态值；更新 `scripts/mysql-to-pg/` 的导出和校验布尔字段映射，验证活动行与归档中的 `NULL`、`false`、`true` 跨库保真。

## 2. 成功收尾与显式确认

- [x] 2.1 将成功回执和对应会话 `NULL → false` 写入同一事务，复用 generation 围栏与现有锁顺序；其他结果、迟到或重复收尾不改标记。
- [x] 2.2 实现仅所有者可调用的 `PUT /api/v1/scheduled-sessions/{session_id}/viewed`，按状态返回 `204`、`409`，未认证返回 `401`，不可访问的会话统一返回 `404`。
- [x] 2.3 确保产生和确认标记均保留会话 `update_time`；列表和详情始终返回 `result_viewed`，更新 `api/openapi.yaml` 及 `docs/scheduled-tasks.md` 的客户端流程、迁移顺序和回滚说明。

## 3. 验证

- [x] 3.1 加 store/Runtime 测试：升级前历史保持 `NULL`、成功回执与标记回滚一致、非成功或未可靠持久化不标记、迟到收尾不重置、会话隔离及归档保真。
- [x] 3.2 加 API 测试：列表与详情显式返回三态、读请求无副作用、提前确认不吞掉最终标记、有效和重复确认、`401`/`404` 隔离，以及时间过滤与顺序不受状态写入影响。
- [x] 3.3 跑 `make test`、`make lint` 和 `AGENTS.md` 要求的 `MYSQL_TEST_DSN`、`PG_TEST_DSN` 真实数据库套件；跑 `openspec validate --all --strict --no-interactive` 和 `git diff --check`。
