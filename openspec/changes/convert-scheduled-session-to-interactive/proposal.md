## Why

定时任务会话目前只读，用户无法在某次执行结果上继续追问或沿用其工具上下文。需要一种不破坏 scheduled 表组隔离、不复活任务会话自由发送能力的转换机制，将已停止任务会话复制为可继续对话的正式会话。

## What Changes

- 新增已鉴权的 `POST /api/v1/scheduled-sessions/{session_id}/convert`，把任务会话复制为普通交互会话；原任务会话及其 occurrence 历史保持只读且内容不消失。
- 新正式会话使用新的 UUID。普通表与 scheduled 表可以同时存在源会话和副本，不共享 `msgs:`、`compaction:` 等以 session ID 为键的缓存。
- 转换具有持久化幂等性：同一源任务会话重复或并发转换返回同一个仍存在的正式会话，而不是产生重复副本；正式副本删除后允许重新转换。
- 仅允许转换已有可靠停止证明的任务会话。运行中、`uncertain`、`hold` 或其他仍可能执行的状态返回 409；缺失及跨用户资源统一返回 404。
- 在数据库事务中复制会话、标题、消息、工具调用、上下文压缩、turn usage、子 Agent 实例/run 和附件登记，保留历史顺序与 canonical 重建语义。
- 为复制后的消息建立旧自增 ID → 新自增 ID 映射，重写压缩记录的消息边界和附件的消息关联；存在附件时同步复制其会话作用域文件。
- 不复制 run claim、事件流、队列、runtime status 或源会话缓存；新正式会话沿用普通 read-through 缓存重建。workspace 和 turn artifact 版本仍按用户/workspace 共享，不做副本。
- 转换后的新 turn 使用普通会话的按请求模型选择，不将历史任务模型固定到会话。

## Capabilities

### New Capabilities

- `scheduled-session-conversion`: 定义任务会话到普通交互会话的保留源副本转换、幂等映射、停止守卫、完整数据复制、内部引用重映射、附件文件与缓存边界，以及转换后的独立生命周期。

### Modified Capabilities

无。任务会话本身仍只读，现有 `scheduled-task-sessions` 的物理隔离、禁止向任务会话自由发送消息和独立删除语义保持不变；本变更只新增显式复制出口。

## Impact

- **HTTP 契约**：`api/openapi.yaml` 新增转换路径、响应及 401/404/409/500 错误语义；前端需重新生成 API 客户端并提供转换入口。
- **API 装配与路由**：`services/apiserver`、`pkg/handler` 的 scheduled-session 路由/服务接口增加转换操作；Agent 消息链路无需增加任务会话发送入口。
- **服务与存储**：`pkg/service`、`pkg/store/mysql` 新增跨源转换的窄接口和事务实现，不引入通用跨表 fallback。
- **数据库**：新增顺序 migration，为普通 `sessions` 增加可空的源任务会话幂等映射及唯一约束，并在 `sessions_deleted` 保留对应归档字段；现有数据库需手工应用。
- **文件与缓存**：复用附件目录和 FS 约束；源 Redis 状态不变，新会话按需回源，不迁移瞬态运行状态。
- **规范与文档**：新增 capability spec，并同步相关架构说明；不改变 Scheduler 对 occurrence 事实和任务资源的所有权。
