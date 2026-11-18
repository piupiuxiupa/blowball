## Context

root `<current_status>` 的上下文余量是面向 active model transcript 的 cache-only 估算，存在 Redis TTL、缓存纪元和 compaction 生命周期，不适合作为历史会话展示的权威数据源。`turn_usage` 已经为每个完成或中断的 turn 持久化一行，且 `context_tokens` 与 `usage_json.meta.context_tokens` 均记录最后一个 LLM round 的 `prompt_tokens + completion_tokens`；`model`、`trace_id` 和 `created_at` 也已存在。

当前模型目录允许每个请求选择不同窗口和输出配额，因此仅在读取时按模型名查询当前配置会使历史剩余量随部署配置漂移。快照必须在当轮完成时记录实际 `max_context_tokens` 与由 `NewRequestBudget` 得出的 `input_budget_tokens`。

## Goals / Non-Goals

**Goals:**

- 为普通会话提供持久化、鉴权的最近上下文快照查询。
- Redis 失效、服务重启和查看历史会话时仍能读取同一 durable 数据。
- 保留快照所属 run、模型和测量时间，并明确其 provider 观测语义。
- 复用现有 usage 对象和表，不引入数据库迁移。

**Non-Goals:**

- 不在 API 请求时重建 system prompt、tools、memory、attachments 或 active transcript 来实时估算下一次请求。
- 不提供工具调用过程中的逐轮实时刷新，不改变 SSE 推送节奏。
- 不使用累计 `total_tokens` 作为上下文大小，不改变 compaction 或 current_status 计算。
- 不向 `sessions` 增加上下文列，不新增快照表，不为上线前历史行倒推预算。
- 不新增 scheduled-session 上下文查询端点。

## Decisions

### D1: 以 `turn_usage` 为权威快照，不复制到 `sessions`

每个 turn 的上下文观测与 `turn_usage` 的 run 粒度、模型归属、时间和生命周期完全一致，并已有 session 删除级联。直接复用可避免在 `sessions` 重复保存 `context_tokens/model/run_id/measured_at` 等多列，也避免另建一对一快照表。

备选方案 `sessions` 加列只适用于“永远只要最新值”的投影，但它会复制 run 级数据并扩大普通/scheduled 两套会话结构；独立表则增加迁移和写入路径而没有任何当前查询收益，均不采用。

### D2: 在 done usage 的同一构造点写入窗口元数据

`Orchestrator` 已持有当轮 `ModelOverride.MaxContextTokens` 和 `MaxCompletionTokens`。将这些值传入 done usage 构造，在 `usage.meta` 中增加：

- `max_context_tokens`：当轮目录条目的硬窗口，正值时记录。
- `input_budget_tokens`：`NewRequestBudget(max_context_tokens, max_completion_tokens).InputTokens`，正值时记录。
- `context_tokens`：沿用现有最后成功 round 的 provider 观测，不改变含义。

`turn-cost-tracking` 已保证 done `Meta.usage` 与落库 `usage_json` 来自同一对象，因此不需要新增 SQL 列或二次加工。新增字段对旧 SSE 客户端是 additive；缺少有效 LLM round 时仍可能只有窗口字段，但 API 不会把它当成有效快照。

### D3: 最新一行的严格快照语义

会话归属校验通过后，store 查询该 session `ORDER BY id DESC LIMIT 1` 的 `turn_usage` 行，service 解析其 `usage_json.meta`。只有同一最新行同时具有正 `context_tokens`、正 `max_context_tokens`、正 `input_budget_tokens` 以及模型/run 信息时才返回 `available: true`。

没有行、最新行是功能上线前的旧结构、最新行缺少有效 provider 用量或元数据不完整时，返回 `available: false` 并省略数值。不得向更早行寻找“最近有效值”，也不得按当前模型目录补全，因为那会把不同 turn 或不同时点配置拼成虚假快照。

### D4: 读取时计算剩余量，不保存派生值

可用快照的响应字段为：

```json
{
  "available": true,
  "session_id": "...",
  "run_id": "...",
  "model": "...",
  "context_tokens": 90000,
  "max_context_tokens": 200000,
  "input_budget_tokens": 159904,
  "remaining_tokens": 69904,
  "measurement_basis": "last_turn_provider_usage",
  "measured_at": "..."
}
```

`remaining_tokens = max(input_budget_tokens - context_tokens, 0)`。上一轮 completion 已成为下一轮历史输入，因此可从下一轮输入预算中扣除；输入预算已经扣除下一轮输出预留和安全边际。`max_context_tokens` 仅表示硬窗口，前端计算可用输入占比时使用 `input_budget_tokens`。

`remaining_tokens` 为 0 时仍必须出现在响应中。不可用响应保留 `available: false` 与 `session_id`，省略快照数值；不存在或不属于当前用户的 session 继续返回 404，存储/解码故障返回统一 500。

### D5: API 只读取 MySQL，接受最近持久化快照的时序

新端点注册在 apiserver 的 authenticated session CRUD 分区，不调用 agent，也不读取 Redis。它返回“最近已持久化 turn”的观测；运行中的 turn 尚未写入新行时继续显示上一轮，`run_id` 和 `measured_at` 用于识别时点。

done SSE 与 usage 持久化不是同一原子动作，客户端在 done 后立即查询可能短暂读到前一行；若返回 `run_id` 不是刚完成的 run，可按现有前端刷新策略重试，不在后端新增锁或轮询。

实时重算需要 apiserver 获得 agent 的实际 prompt/tools/transcript，既增加跨服务耦合也无法保证与真实请求一致，因此不采用。

## Risks / Trade-offs

- [usage 写入是 best-effort，可能缺失最新快照] → 保持观测数据不阻断消息的既有优先级；通过 `run_id/measured_at` 暴露时点，不以旧数据冒充新 turn。
- [旧客户端看到新增 done meta 字段] → 字段仅 additive，更新 OpenAPI 和相关 shape 测试，不要求旧客户端处理。
- [模型目录后续变更导致历史解释漂移] → 在当轮 usage 中保存窗口和实际输入预算，读取时绝不查询当前目录补值。
- [provider 未报告有效 usage] → 返回 `available:false`，不将 `context_tokens=0` 解释为全部空间可用。
- [最新行无快照而更早行有] → 严格返回不可用，避免展示与最近对话状态不对应的旧余量。
- [JSON 解析增加一次小对象解码] → 每次请求只读取并解码一行，无 N+1 或大列表扫描。

## Migration Plan

1. 发布 agent 的 additive usage meta 后，新完成 turn 自动产生完整快照；无需 SQL migration。
2. 发布 apiserver 查询端点和 OpenAPI；旧行与新行共存，旧行按不可用处理。
3. 回滚 apiserver 只移除查询能力；回滚 agent 后停止产生新元数据，既有 `usage_json` 不需清理或降级迁移。

## Open Questions

无。已确认采用 durable 最近 turn 快照，而非 Redis-only 或 sessions 表冗余列。
