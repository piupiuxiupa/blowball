## Why

定时任务会在后台生成独立会话，但用户目前无法区分哪些成功结果还没看过。打开过运行中的会话不代表看过最终结果；上线前已经结束的历史会话也不应突然出现未查看标记。

## What Changes

- 对每次运行生成的任务会话记录最终结果查看状态；仅成功结束且最终结果已持久化的会话产生「未查看」标记。失败、取消、超时、跳过或结果未知不提醒。
- 任务会话列表和详情返回 `result_viewed`：`null` 表示不展示查看标记，`false` 表示未查看，`true` 表示已查看。上线前已结束的历史会话不回填。
- 提供仅所有者可调用的幂等确认接口，由客户端在展示最终结果后显式标记为已查看。读取接口不写状态，确认不改变会话的更新时间或列表顺序。
- 不改普通会话、任务配置和运行历史的响应，不增加未查看筛选、计数或批量确认。

## Capabilities

### New Capabilities

无。

### Modified Capabilities

- `scheduled-task-sessions`: 定义任务会话最终结果查看状态、产生条件、历史兼容和所有者确认契约。

## Impact

- API：扩展任务会话列表和详情，新增 `PUT /api/v1/scheduled-sessions/{session_id}/viewed`，同步 `api/openapi.yaml`。客户端在最终结果展示后调用该端点。
- Runtime 和持久化：在既有成功回执路径上记录未查看；MySQL 和 PostgreSQL 同编号扩展 `scheduled_sessions` 及 `scheduled_sessions_deleted`，同步归档和跨库迁移验证。
- Scheduler 的调度、对账及 RPC 契约不变；不引入独立通知服务或新的缓存状态。
