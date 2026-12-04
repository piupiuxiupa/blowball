## MODIFIED Requirements

### Requirement: Per-user client resolution with global fallback

系统 SHALL 先按实际 `LLMRequest.Model` 判断目录条目是否配置了完整专属连接：命中时 SHALL 使用该条目的 `base_url` 和 `api_key`，SHALL NOT 查询或使用用户 token，也 SHALL NOT 使用全局 `openai.base_url/api_key` 补全或替代。未命中专属连接时，系统 SHALL 按用户解析 LLM 客户端：用户已配置 token 时，使用全局 `openai.base_url` 与该用户 token 构造客户端；未配置时使用全局 `openai.api_key` 构造的客户端，其行为与引入本能力之前完全一致。普通调用的 `openai.base_url`、数据库模型目录、默认模型与 reasoning effort SHALL 保持部署级全局状态，不受用户 token 影响；模型专属连接只由目录条目和启动快照决定，不因用户 token 改变。`GET /api/v1/models` SHALL 维持当前进程数据库启动快照的同步回显，不实时查询数据库/Redis、不请求网关且不暴露连接字段。token 更新或删除后，普通模型的后续解析 SHALL 使用新凭证；模型快照与专属连接仍只能通过服务重启更新。

#### Scenario: Unconfigured user keeps existing behavior

- **WHEN** 未配置 token 的用户请求未配置专属连接的模型
- **THEN** 其 LLM 调用经全局 `openai.api_key` 认证，模型选择与响应行为与变更前一致

#### Scenario: Configured user hits the shared gateway with own token

- **WHEN** 已配置 token 的用户选择全局目录中未配置专属连接的模型发起对话
- **THEN** 请求发往全局 `openai.base_url`，鉴权使用该用户 token，模型/effort 解析规则不变

#### Scenario: Dedicated model connection precedes user token

- **WHEN** 已配置 token 的用户选择配置了完整专属连接的目录模型
- **THEN** 请求使用该模型条目的 base_url/api_key，不查询、不携带用户 token，也不使用全局 URL/key

#### Scenario: Token update takes effect on subsequent calls

- **WHEN** 用户更换 token 后发起下一次未配置专属连接模型的请求
- **THEN** LLM 调用使用新 token，不残留旧客户端凭证；已有专属连接的模型不受该 token 更新影响

#### Scenario: Model list remains static

- **WHEN** 任一用户调用 GET /api/v1/models
- **THEN** 响应为当前进程的全局数据库启动快照公开 DTO，不依赖用户 token，不请求网关的 /v1/models，不包含 base_url/api_key，且运行中数据库/Redis 外部修改不改变响应

### Requirement: All user-attributable LLM calls honor the user token

主对话（Confucius 与其子 Agent）、会话标题生成、上下文压缩摘要、webfetch 大文档摘要及其他共享客户端的用户可归属 LLM 调用 SHALL 统一经过按实际模型 ID 解析的 ClientResolver。对于未配置专属连接的模型，同一用户的这些调用 SHALL 使用同一 token 口径，同一 turn 的整棵 agent spawn 树 SHALL 共用同一个按该用户解析的客户端；对于配置了专属连接的模型，这些调用 SHALL 使用该模型自己的 URL/key，并不再解析用户 token。辅助调用存在不同实际模型时 SHALL 分别按各自模型应用对应规则，而不是盲目复用另一个模型的连接。

#### Scenario: Chat turn uses user token across the spawn tree

- **WHEN** 已配置 token 的用户发起一次触发子 Agent、且未配置专属连接模型的对话
- **THEN** Confucius 与全部子 Agent 的 LLM 调用均携带该用户 token

#### Scenario: Dedicated chat model overrides token across the spawn tree

- **WHEN** 已配置 token 的用户发起一次触发子 Agent、且所选模型配置了专属连接的对话
- **THEN** Confucius 与全部子 Agent 均使用该模型专属 URL/key，不查询或携带用户 token

#### Scenario: Title generation uses applicable model credential

- **WHEN** 已配置 token 的用户的会话触发自动标题生成
- **THEN** 标题调用按 title_model 是否命中目录专属连接决定凭据：普通标题模型携带用户 token，专属标题模型使用自己的 key

#### Scenario: Compaction summary uses applicable model credential

- **WHEN** 已配置 token 的用户的会话触发上下文压缩
- **THEN** 压缩摘要按实际摘要模型命中专属连接或普通用户 token 规则，不跨连接混用 URL/key

#### Scenario: Webfetch digestion uses applicable model credential

- **WHEN** 已配置 token 的用户的 webfetch 触发大文档模型摘要
- **THEN** 摘要调用按实际 digest 模型命中专属连接或普通用户 token 规则，不跨连接混用 URL/key

### Requirement: Explicit failure without silent fallback

普通模型调用中，用户已配置 token 时，若该 token 无效或无权访问所选模型，系统 SHALL 让网关错误沿现有错误通道显式暴露（对话走 `agent_error`，标题生成按既有规则降级为消息文本截断），SHALL NOT 静默回退到全局 `openai.api_key` 重试。对普通模型，"未配置 token → 使用全局 api_key" SHALL 是唯一的用户凭证回退路径。专属模型调用 SHALL 固定使用该条目 URL/key，其认证、权限或连接失败 SHALL NOT 触发用户 token、全局连接、默认模型连接或其他模型连接的替代重试。

#### Scenario: Invalid token surfaces an error

- **WHEN** 已配置过期 token 的用户发起未配置专属连接模型的对话
- **THEN** 该 turn 以网关认证错误失败并向客户端暴露错误事件，不使用全局 api_key 重试

#### Scenario: No fallback on model permission denial

- **WHEN** 已配置 token 的用户选择了其 token 无权访问、且未配置专属连接的目录模型
- **THEN** 请求以网关返回的权限/模型错误显式失败，不回退全局凭证

#### Scenario: Dedicated model failure does not enter user-token fallback

- **WHEN** 配置专属连接的模型因自身 key 无效、权限不足或地址不可用而失败
- **THEN** 错误沿现有通道暴露，已有 transient retry 仍固定使用同一专属连接，不读取用户 token 或改发全局网关
