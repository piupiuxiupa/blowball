## 1. 当轮上下文元数据

- [ ] 1.1 将当轮 `ModelOverride` 的硬窗口与 `NewRequestBudget` 输入预算接入共享 done usage 构造，在 `usage.meta` 增加正值 `max_context_tokens`、`input_budget_tokens`，保持 `context_tokens` 的既有最后 round provider 语义。
- [ ] 1.2 更新 agent 与 turn usage 测试，验证 done `Meta.usage` 和持久化 `usage_json` 完全一致，新增字段不改变 total/by_agent/context_tokens，且无有效 provider 上下文用量时不伪造 `context_tokens`。

## 2. 最新快照读取与计算

- [ ] 2.1 在 MySQL session store 增加按 session、id 倒序读取最新一条 turn usage 的查询及测试，覆盖多行取最新和无行结果，不新增 SQL 列或迁移。
- [ ] 2.2 在 service 层实现 usage meta 解析和上下文快照 DTO，严格验证同一最新行的正 context/window/budget 与 model/run 信息，并测试旧行、缺字段、零 context、无行和 malformed JSON。
- [ ] 2.3 实现 `remaining_tokens=max(input_budget-context_tokens,0)` 与 `last_turn_provider_usage` 响应语义，测试正常值、钳制到零且字段保留、累计 total_tokens 不参与及禁止回退更早有效行或当前模型目录倒推。

## 3. API 与文档

- [ ] 3.1 新增会话上下文 handler，完成鉴权后的 session 归属校验、available true/false 响应、零 remaining 序列化、404/500 统一错误，并添加跨用户和异常测试。
- [ ] 3.2 在 apiserver 的 authenticated session CRUD 路由与依赖装配中注册 `GET /api/v1/sessions/:session_id/context-usage`，验证 api 分区可用、独立 agent 分区不新增 CRUD 路由、未认证返回 401。
- [ ] 3.3 更新 `api/openapi.yaml` 的新路径、响应 schema 和 done usage meta 字段，说明最近持久化 turn 时点、run_id/measured_at、旧数据 available:false 及运行中 turn 的上一轮快照语义。

## 4. 回归验证

- [ ] 4.1 添加端到端或服务级回归，模拟 Redis runtime status 不可用后仍从 MySQL 读取相同快照，并验证运行中 turn 尚未落 usage 时返回上一轮 run_id/measured_at。
- [ ] 4.2 运行 `pkg/agent`、`pkg/turn`、`pkg/store/mysql`、`pkg/service`、`pkg/handler` 及相关集成测试，随后运行适用的全量 Go 测试、go vet 和 OpenSpec 校验，确认无数据库变更且无成本/compaction 回归。

