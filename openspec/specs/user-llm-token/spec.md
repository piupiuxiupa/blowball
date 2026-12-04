# user-llm-token Specification

## Purpose

定义 per-user LLM 网关 token（`user_llm_credentials` 表）的存储、管理 API、按用户的客户端解析与全局回退语义、全部用户可归属 LLM 调用点的凭证口径、配置错误时的显式失败，以及 token 保密不变量。用户 token 仅覆盖 `openai.api_key` 一个维度：`openai.base_url`、模型目录与所有模型元数据保持部署级全局配置；未配置 token 的用户回退全局 `openai.api_key`，行为与引入本能力之前一致。

## Requirements

### Requirement: Per-user LLM token storage
系统 SHALL 在 MySQL `user_llm_credentials` 表中为每个用户保存至多一行 LLM API token（`user_id` 为主键），token 以明文存储。保存操作 SHALL 幂等覆盖旧值并刷新 `update_time`；删除操作 SHALL 使该用户回退到全局 `openai.api_key`，删除不存在的行 SHALL 视为成功。

#### Scenario: Save token overwrites previous value
- **WHEN** 已有 token 的用户再次调用保存接口提交新 token
- **THEN** 表中该用户仅保留新 token 一行，`update_time` 被刷新

#### Scenario: Delete falls back to global key
- **WHEN** 用户删除自己的 token 后发起对话
- **THEN** 该用户的 LLM 调用使用全局 `openai.api_key` 认证

#### Scenario: Users are isolated
- **WHEN** 用户 A 配置 token 而用户 B 未配置
- **THEN** 仅用户 A 的 LLM 调用携带用户 A 的 token；用户 B 与其他用户互不可见对方的 token

### Requirement: Token management API
系统 SHALL 提供需要鉴权的用户级 token 管理端点：`GET /api/v1/me/llm-token`、`PUT /api/v1/me/llm-token`、`DELETE /api/v1/me/llm-token`，由 `api` 与 `all` 角色注册，`agent` 角色不注册。GET SHALL 仅返回 `{configured: bool}` 与已配置时的脱敏预览（形如 `sk-***abcd` 的尾缀），SHALL NOT 返回 token 本体。PUT SHALL 对 token 去首尾空白后校验非空且长度不超过 512，否则返回 400。PUT/DELETE 的成功响应 SHALL NOT 包含 token。

#### Scenario: Get configured token returns masked preview only
- **WHEN** 已配置 token 的用户调用 GET /api/v1/me/llm-token
- **THEN** 响应为 HTTP 200，包含 `configured: true` 与脱敏尾缀，不包含 token 本体

#### Scenario: Get unconfigured token
- **WHEN** 未配置 token 的用户调用 GET /api/v1/me/llm-token
- **THEN** 响应为 HTTP 200 且 `configured: false`，不含脱敏预览

#### Scenario: Put rejects blank or oversize token
- **WHEN** PUT 提交去空白后为空的 token，或长度超过 512 的 token
- **THEN** 系统返回 HTTP 400，不修改已存储的值

#### Scenario: Unauthenticated request rejected
- **WHEN** 未携带有效 JWT 调用任一管理端点
- **THEN** 系统返回 HTTP 401

#### Scenario: Agent role does not serve token management
- **WHEN** 服务以 `agent` 角色启动
- **THEN** 三个 /api/v1/me/llm-token 端点不被注册，请求返回 404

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

### Requirement: Token secrecy invariants
用户 token SHALL NOT 出现在任何 API 响应体（管理端点仅回 `configured` 与脱敏尾缀）、结构化日志或 LLM raw capture 记录中。数据库列明文存储是唯一持久化形态，本能力不引入其他落盘副本。

#### Scenario: Logs never contain the token
- **WHEN** 用户保存 token 后发起对话并触发日志与 raw capture
- **THEN** 日志字段与 raw capture 记录中均不出现 token 本体

#### Scenario: Masked preview cannot reconstruct the token
- **WHEN** GET 返回脱敏预览
- **THEN** 预览仅包含固定掩码与 token 末尾少量字符，不足以还原完整 token
