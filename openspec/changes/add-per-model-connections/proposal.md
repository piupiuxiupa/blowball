## Why

当前所有目录模型都共用全局 `openai.base_url`，认证只能使用用户 token 或全局 `openai.api_key`，因此无法把不同模型分别接入不同供应商或网关。需要让单个模型携带自己的连接配置，同时保持未配置模型的现有行为，并避免把用户或全局凭据发送到模型专属地址。

## What Changes

- 在 MySQL `model_catalog_entries` 中增加可选的 `base_url` 和 `api_key` 字段，通过受控 migration/SQL 维护，沿用启动加载和协调重启生效，不新增 CRUD 或热更新。
- 要求模型级 `base_url` 与 `api_key` 必须成对配置：两者都为空表示使用现有全局连接；两者都非空表示启用模型专属连接；只配置一个时拒绝 API/Agent 启动且不发布新 Redis 快照。
- 使用配置了专属连接的模型时，请求使用该条目的 URL 和 key，不读取或使用用户 LLM token，也不回退全局连接。
- 使用未配置专属连接的模型时，继续使用全局 `openai.base_url`，并保持“已配置用户 token 优先，否则全局 `openai.api_key`”的现有规则。
- 在 Agent 的共享 LLM 客户端解析层按实际请求的模型 ID 选择连接，使主对话、动态子 Agent、标题生成、compaction、vision、webfetch、scheduled turn 及其他共享客户端调用采用一致规则。
- 保持模型选择、思考等级、配额、续写和 turn 内统一模型的语义不变；不把连接秘密加入 `ModelOverride`、`LLMRequest` 或定时任务快照。
- 保持 `GET /api/v1/models`、OpenAPI 和前端契约不变；模型 key 不得进入 Redis 快照、API 响应、结构化日志或 LLM raw capture，模型 base URL 也不发布到 Redis 模型快照。
- 更新模型目录运行手册、示例 SQL 和相关项目说明，记录部署、重启、回滚与保密要求。

## Capabilities

### New Capabilities

- `per-model-connections`: 定义目录模型的专属 URL/key 连接、成对配置与显式优先级、按请求模型集中解析、全调用点覆盖，以及凭据不跨连接复用和不外泄的契约。

### Modified Capabilities

- `database-backed-model-catalog`: 扩展条目持久化与启动校验以包含可选专属连接，并明确 Redis 快照继续排除连接信息和凭据。
- `per-request-model-selection`: 修改“所有目录模型共享全局 base_url/api_key”的要求，使模型解析保留现有选择语义、连接解析改由专属连接规则决定。
- `user-llm-token`: 修改所有用户调用统一使用用户 token 的无例外要求，明确模型专属连接优先且不解析用户 token；普通模型的现有规则保持不变。

## Impact

- **数据库**：新增顺序 migration，为 `model_catalog_entries` 增加可选连接列；既有行保持空值/空串并沿用全局连接。
- **模型目录**：`pkg/modelcatalog` 的条目与校验、`pkg/store/mysql/model_catalog.go` 的一致读取和字段映射、启动快照测试。
- **Agent 调用链**：`pkg/agent/client_resolver.go` 与 `services/agent/agent.go` 的装配；无需改变公开模型选择或请求 DTO。
- **保密边界**：`pkg/store/redis/model_catalog.go` 的快照序列化、`pkg/handler/model_list.go` 的既有 DTO，以及日志/raw-capture 回归测试。
- **文档与规格**：新增 `per-model-connections` 规格，更新上述三份现有规格、`docs/model-catalog.md`、示例 SQL、`CLAUDE.md`/`AGENTS.md` 中的相关说明。
- **不影响**：Scheduler 不读取模型连接；无新增 HTTP 路由、请求/响应字段、前端生成步骤或外部依赖。
