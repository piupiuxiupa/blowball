## Why

前端需要展示会话当前可用的上下文空间，但现有余量只存在于 cache-only runtime status 中，Redis TTL、缓存未命中或 compaction 后无法可靠读取历史会话的数据。需要将最近一次 turn 的上下文观测随既有 usage 数据持久化，并提供不受 Redis 生命周期影响的会话级查询接口。

## What Changes

- 在 SSE `done.usage.meta` 与持久化的 `turn_usage.usage_json.meta` 中增加当轮 `max_context_tokens`、`input_budget_tokens`；继续使用现有 `context_tokens` 保存最后一个 LLM round 的 provider 观测值。
- 新增 `GET /api/v1/sessions/{session_id}/context-usage`，鉴权并校验会话归属后读取最新一条 `turn_usage`，返回模型硬窗口、输入预算、上下文用量及非负剩余量。
- 响应明确标识数据来自 `last_turn_provider_usage`，并携带 `run_id`、`model`、`measured_at`，避免被理解为实时下一次请求预算或累计 turn token 成本。
- 最新 usage 行缺少新元数据、没有有效 provider 上下文用量或会话尚无 usage 时返回 `available: false`；不读取 Redis，不使用当前模型目录倒推历史预算，也不回退到更早的有效行。
- 不新增或修改数据库列，不向 `sessions` 表复制 run 级观测数据，不改变 compaction、runtime status 或 token 成本计算逻辑。

## Capabilities

### New Capabilities

- `session-context-usage`: 定义会话上下文快照的持久化读取、剩余量计算、API 响应、可用性与历史兼容语义。

### Modified Capabilities

- `turn-cost-tracking`: usage 元数据增加当轮模型窗口和输入预算，SSE done 与 MySQL `usage_json` 继续共享同一权威对象形状。
- `api-server`: api 分区的鉴权会话路由增加 `GET /api/v1/sessions/{session_id}/context-usage`。

## Impact

- 影响 `pkg/agent` 的 done usage 构造、`pkg/store/mysql`/`pkg/service` 的最新 usage 查询、`pkg/handler` 与 api 服务路由装配、`api/openapi.yaml` 及相关测试。
- 复用现有 `turn_usage` 行及其 `(session_id, created_at)` 索引，无数据库迁移、无新依赖、无 Redis 读取。
- 新增 usage meta 字段和 API 均为 additive；功能上线前的历史行保持可读，但不伪造新增快照数值。
