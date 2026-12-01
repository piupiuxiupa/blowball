## MODIFIED Requirements

### Requirement: Per-user client resolution with global fallback

系统 SHALL 按用户解析 LLM 客户端：用户已配置 token 时，使用全局 `openai.base_url` 与该用户 token 构造客户端；未配置时使用全局 `openai.api_key` 构造的客户端，其行为与引入本能力之前完全一致。`openai.base_url`、数据库模型目录、默认模型与 reasoning effort SHALL 保持部署级全局状态，不受用户 token 影响；`GET /api/v1/models` SHALL 维持当前进程数据库启动快照的同步回显，不实时查询数据库/Redis且不请求网关。token 更新或删除后，后续解析 SHALL 使用新凭证；模型快照仍只能通过服务重启更新。

#### Scenario: Unconfigured user keeps existing behavior

- **WHEN** 未配置 token 的用户发起请求
- **THEN** 其 LLM 调用经全局 `openai.api_key` 认证，模型选择与响应行为与变更前一致

#### Scenario: Configured user hits the shared gateway with own token

- **WHEN** 已配置 token 的用户选择全局目录中的模型发起对话
- **THEN** 请求发往全局 `openai.base_url`，鉴权使用该用户 token，模型/effort 解析规则不变

#### Scenario: Token update takes effect on subsequent calls

- **WHEN** 用户更换 token 后发起下一次请求
- **THEN** LLM 调用使用新 token，不残留旧客户端凭证

#### Scenario: Model list remains static

- **WHEN** 任一用户调用 GET /api/v1/models
- **THEN** 响应为当前进程的全局数据库启动快照，不依赖用户 token，不请求网关的 /v1/models，且运行中数据库/Redis 外部修改不改变响应
