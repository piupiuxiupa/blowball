## Context

每个 occurrence 对应一个独立的 `scheduled_sessions` 行，可能在任务真正启动前就可读取。Runtime 在最终批次持久化后通过 `FinishScheduledReceipt` 写入权威回执，Scheduler 异步据此更新运行历史。API 的任务会话列表和详情已有独立的所有者校验和 DTO；详情向 Scheduler 获取的快照不是会话本身可读取的前提。

## Goals / Non-Goals

**Goals:**

- 让所有者识别每次成功运行尚未查看的最终结果，并在真正看到结果后确认。
- 兼容上线前的历史，保留双数据库、归档、排序和会话隔离语义。

**Non-Goals:**

- 不标记失败或取消的运行，不把阅读状态扩展到普通会话、消息、搜索命中或运行历史。
- 不增加批量确认、未查看筛选或计数，不改调度、重试、对账和消息读取协议。

## Decisions

### D1：只在任务会话行存储一个可空布尔值

MySQL 的 `scheduled_sessions` 和 `scheduled_sessions_deleted` 增加可空 `BOOLEAN`，PostgreSQL 对应表增加可空 `boolean`，两轨默认 `NULL`。不改会话创建或重试的默认状态，不回填旧行。`NULL`、`false`、`true` 分别表示不适用、未查看、已查看；上线前已结束的历史保留 `NULL`，不冒充已查看。删除时沿用现有归档路径，随会话一并复制原值。

不选 `viewed_at` 单列，因为空时间无法区分「尚未查看」和「不提醒」。任务或运行记录表不持有这一状态，也不需要额外的标记表、索引或 Redis 缓存。

### D2：成功回执和未查看标记一起提交

保留 [`terminalFact`](../../../pkg/scheduledruntime/worker.go#L278) 的现有结果分类：只有最终消息和工具批次已可靠保存、且结果为 `succeeded` 的路径才符合条件。扩展 [`FinishScheduledReceipt`](../../../pkg/store/mysql/scheduled_receipt.go#L422) 的成功分支，在一个关系库事务内通过现有 receipt/worker generation 围栏写入回执，再把匹配的存活会话行从 `NULL` 置为 `false`。会话与回执按 session、occurrence、run 和 owner 身份对应；如果内容已删除，保留执行事实，不重建会话或更新归档。未赢得回执更新的工作者不改标记，重复收尾不重置已查看状态。失败、超时、取消、未启动和仅证明停止的路径仍走原逻辑。

接收执行的事务先锁会话，再处理回执；成功收尾保持相同的锁顺序，避免重试接收与收尾互相等待。用 Runtime 回执而不是 Scheduler 投影或 SSE 事件，避免调度对账延迟、无客户端连接或终态与状态分开提交导致遗漏。

### D3：显式确认，不让读取请求写入状态

列表和详情直接读取同一 `scheduled_sessions.result_viewed`，通过任务会话 DTO 始终返回 `result_viewed`（包含显式 `null`），无需关联运行表或额外调用 Scheduler。客户端观察到 `false` 后，读取并展示最终结果，再调用不带请求体的 `PUT /api/v1/scheduled-sessions/{session_id}/viewed`。如果页面在任务结束前已经打开，须显示最终结果后才能确认，而不是沿用打开页面的旧事件。

API 在任务会话表内按 `session_id` 和认证用户的 `user_id` 锁定存活行并判定状态。所有者确认 `false` 时原子更新为 `true` 并返回 `204`，重复确认 `true` 同样返回 `204`。`NULL` 返回 `409 RESULT_VIEW_NOT_APPLICABLE` 且不写入，客户端不能把运行中失败的确认当作未来结果的确认。没有有效身份返回 `401`；缺失、已删除、普通或非本人会话统一返回 `404`，不查找其他表组。读取、搜索和转换不会隐式确认。

### D4：查看状态不占用会话更新时间

两次状态写入都保留任务会话原 `update_time`，所以不改变分页顺序或时间范围成员。MySQL 显式自赋值；PostgreSQL 沿用 [`UpdateSessionTurnSelection`](../../../pkg/store/mysql/session.go#L315) 的事务级触发器抑制惯例。成功收尾时先执行回执更新，再为会话写入启用抑制，避免影响回执自身的 `update_time`。不改通用触发器或现有会话内容更新逻辑。

## Risks / Trade-offs

- [客户端展示的是运行中的旧内容] → 观察到未查看后重新加载最终结果，展示后才可确认；预加载、后台刷新和旧页面打开事件均不触发确认。
- [未查看写入失败导致成功回执与标记不一致] → 两者一起回滚，沿用既有收尾失败处理；不增加独立重试或用旧回执回填。
- [跨库切换混淆 `NULL` 和 `false`] → 两轨同编号迁移；导出和校验脚本将活动表与归档表的新字段加入布尔字段映射，验证三种值都保真。

## Migration Plan

1. 为当前迁移序列追加同编号的 MySQL 和 PostgreSQL 增量迁移。上线前手动应用到所用数据库；不更新任何历史行。
2. 在 Agent/Runtime 和 API 部署包含本变更的版本后再启用客户端标记。若需要一个明确的启用边界，上线前让旧版 Runtime 中的执行收尾；仍由旧版本写入的成功回执不会得到补标。
3. 回滚时停用客户端确认并回滚应用版本，保留兼容的可空列；旧版本不会维护状态。重启用时只对之后由新 Runtime 成功收尾的会话产生新未查看标记。
