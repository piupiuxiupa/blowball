# per-model-connections Specification

## Purpose

定义模型目录条目的专属 OpenAI-compatible 连接：成对配置与启动校验、按实际模型 ID 集中路由、优先于用户 token、共享客户端统一解析、禁止跨连接回退及连接字段与 key 保密。

## Requirements

### Requirement: 模型专属连接必须成对配置

每个 `model_catalog_entries` 条目 SHALL 能保存可选的 `base_url` 和 `api_key`，作为该模型完整的专属 OpenAI-compatible 连接。系统 SHALL 在语义判断和快照保存前去除两个值的首尾空白。两个值均为空 SHALL 表示未配置专属连接；两个值均非空 SHALL 表示启用专属连接；任一值单独非空 SHALL 使 API/Agent 的模型目录启动校验失败，且不得发布新的 Redis 快照。校验错误 SHALL 指出对应条目和缺失维度，SHALL NOT 包含 URL 或 key 的值。

#### Scenario: 两个字段均为空沿用普通连接

- **WHEN** 某有效目录条目的 `base_url` 和 `api_key` 均为空或纯空白
- **THEN** 该条目通过启动校验并被视为未配置专属连接，其他有效条目可独立配置专属连接

#### Scenario: 完整专属连接进入进程内快照

- **WHEN** 某目录条目同时配置非空 `base_url` 和 `api_key`
- **THEN** 启动快照保留去首尾空白后的两个值，供 Agent 按该模型名解析连接

#### Scenario: 只配置 URL 或 key 拒绝启动

- **WHEN** 任一目录条目仅 `base_url` 非空，或仅 `api_key` 非空
- **THEN** API/Agent 在业务监听前启动失败，错误指出对应模型及缺失字段，不发布该无效快照，也不使用旧 Redis/YAML/Nacos 配置降级

### Requirement: 按实际模型 ID 集中选择连接

Agent SHALL 在共享 `ClientResolver` 中以每次 `LLMRequest.Model` 为键查询启动快照内的专属连接，键 SHALL 只匹配目录条目的 `name`，SHALL NOT 使用 `display`。命中时 SHALL 复制全局客户端配置并同时替换 `BaseURL` 和 `APIKey`，保留现有 raw-capture sink 与 `stream_idle_timeout` 等客户端行为。未命中时 SHALL 执行现有普通连接解析。连接选择 SHALL NOT 要求把 URL/key 加入模型选择结果、turn 配置或 LLM 请求载荷。

#### Scenario: 选中模型使用自己的完整连接

- **WHEN** 实际 LLM 请求的 `Model` 等于一个配置了完整专属连接的目录条目 `name`
- **THEN** 请求发往该条目的 `base_url` 并使用其 `api_key`，全局 URL、全局 key 和用户 token 均不参与该请求

#### Scenario: 不同模型的连接相互隔离

- **WHEN** 模型 A 配置专属连接而模型 B 未配置，两个模型分别发起调用
- **THEN** A 使用自己的 URL/key，B 继续使用普通连接规则，A 的连接不会泄漏到 B 的客户端或后续请求

#### Scenario: 展示名不是连接路由键

- **WHEN** 目录条目的 `display` 与某模型 ID 不同，但实际请求始终携带条目 `name`
- **THEN** 连接解析按 `name` 命中，不建立或依赖任何 `display` 别名

#### Scenario: 目录内标题模型继承条目连接

- **WHEN** `model_catalog_settings.title_model` 等于一个配置专属连接的目录条目 `name`
- **THEN** 标题调用按实际标题模型 ID 命中该条目的专属连接

#### Scenario: 目录外标题模型保持普通规则

- **WHEN** `title_model` 是不在 `model_catalog_entries` 中的独立模型 ID
- **THEN** 标题调用不伪造专属连接，继续使用普通全局/用户 token 规则

### Requirement: 模型专属连接优先于用户 token

对命中专属连接的调用，系统 SHALL 在查询用户 LLM token 之前完成客户端选择，SHALL NOT 读取、替换或混入用户 token，也 SHALL NOT 使用全局 key 作为替代。对未命中专属连接的调用，系统 SHALL 保持现有规则：使用全局 `openai.base_url`，用户已配置 token 时使用该 token，否则复用全局 `openai.api_key` 客户端。

#### Scenario: 已配置用户 token 仍使用模型专属 key

- **WHEN** 用户已保存个人 LLM token，并调用配置了完整专属连接的模型
- **THEN** 请求使用模型自己的 URL/key，不携带该用户 token，也不把全局 key 发往模型地址

#### Scenario: 专属连接不依赖用户 token 存储

- **WHEN** 专属模型调用的用户 token store 会返回错误，或调用没有用户身份
- **THEN** 连接解析不访问 token store，仍按模型 URL/key 构造客户端，用户身份和 token 存储故障不改变该专属连接

#### Scenario: 普通模型的用户 token 行为不变

- **WHEN** 调用未配置专属连接的模型，且用户已配置 token
- **THEN** 请求仍发往全局 `openai.base_url` 并使用该用户 token；未配置 token 的用户仍使用全局 key

#### Scenario: 普通模型的 token 错误仍显式失败

- **WHEN** 未配置专属连接的模型需要解析用户 token，而 token store 返回错误
- **THEN** 调用按现有规则显式失败，不静默切换到全局 key，也不借用其他模型的专属连接

### Requirement: 所有共享 LLM 客户端的调用遵循同一连接规则

主对话根 Agent、动态子 Agent、会话标题、上下文压缩、vision、webfetch 摘要、scheduled turn 和使用共享客户端的格式修正等 LLM 调用 SHALL 全部经过同一按实际模型 ID 解析的 `ClientResolver`。同一 turn 的根与子 Agent SHALL 因共同模型而使用相同连接；辅助调用 SHALL 按各自实际解析出的模型名选择连接，不得私自构造绕过该规则的 OpenAI 客户端。

#### Scenario: 根与子 Agent 使用所选模型的专属连接

- **WHEN** 用户选择一个配置专属连接的模型，且 turn 触发动态子 Agent
- **THEN** 根 Agent 和全部子 Agent 的所有 LLM 请求都使用该模型的专属 URL/key，不改变现有 turn 级模型、effort、配额或续写语义

#### Scenario: 辅助调用按自己的模型名选择连接

- **WHEN** 标题、compaction、vision、webfetch、scheduled 或格式修正调用使用共享客户端发起请求
- **THEN** 每个调用分别按照自己的 `LLMRequest.Model` 命中专属连接或普通规则，不错误继承另一个辅助模型的连接

### Requirement: 专属连接失败不得跨连接回退

专属模型调用的构造、认证、连接和模型权限结果 SHALL 沿用现有重试与错误通道。任何失败 SHALL NOT 使用户 token、全局 URL/key、默认模型连接或其他模型专属连接成为替代目标；现有 transient retry SHALL 在相同模型连接上执行。

#### Scenario: 专属 key 无效时不回退全局凭据

- **WHEN** 专属模型网关拒绝该条目的 `api_key`
- **THEN** 错误沿现有调用错误通道暴露，不使用用户 token 或全局 key 重试，也不改发全局 base URL

#### Scenario: 瞬时错误重试保持同一连接

- **WHEN** 专属模型调用遇到按现有规则可重试的瞬时错误
- **THEN** 每次重试仍使用相同模型 URL/key，重试预算和取消语义保持不变

### Requirement: 模型连接信息与 key 不得进入公开或持久化派生面

模型 `api_key` SHALL 只保存在受控 MySQL 目录行、启动加载使用的进程内模型目录快照和 Agent 私有连接结构中，SHALL NOT 出现在 Redis 模型快照、任何 API 响应、结构化日志、LLM raw capture、`ModelOverride`、`LLMRequest`、scheduled occurrence snapshot 或其他消息/事件持久化中。模型 `base_url` SHALL NOT 出现在 Redis 模型快照或 `/models` 响应中。连接字段的保密 SHALL NOT 依赖调用方记得手工清理。

#### Scenario: Redis 与模型列表不暴露连接字段

- **WHEN** 含专属连接的目录通过启动校验并发布 Redis 快照，随后用户请求 `/api/v1/models`
- **THEN** Redis JSON 不包含 `base_url`、`api_key` 或其值，模型列表响应也保持既有 DTO 且不包含二者

#### Scenario: 日志和 raw capture 不包含模型 key

- **WHEN** 专属模型调用产生启动日志、请求/响应日志、网关错误或 raw capture
- **THEN** 这些记录不包含模型 key、Authorization header 或完整 `OpenAIConfig`，既有请求/响应观测能力继续工作

#### Scenario: turn 与任务结构不承载秘密

- **WHEN** 系统构造模型选择结果、turn override、LLM 请求或 scheduled occurrence 快照
- **THEN** 这些结构不包含模型 URL/key，连接解析只使用 resolver 持有的进程内只读映射

### Requirement: 按实际模型协议选择客户端

共享 `ClientResolver` SHALL 为启动快照中的全部目录条目保留协议信息，而不是只记录具有专属 base_url/api_key 的条目。每次 LLM 调用 SHALL 先按实际 `LLMRequest.Model` 确定有效协议：目录条目的非空 protocol 优先，否则使用 Agent 的 `openai.protocol`；目录外模型同样使用全局默认协议。随后 SHALL 按该有效协议构造 Chat Completions 或 Responses 客户端。

协议选择 SHALL 与连接凭证覆盖正交。命中模型专属连接时仍同时替换 BaseURL 和 APIKey 并保留 sink、idle timeout 等行为；未命中时仍使用全局 base_url 与用户 token/global key 规则。用户 token、专属连接或协议均不得成为其他模型/协议的隐式回退来源。

#### Scenario: 共享连接上的 Responses 模型

- **WHEN** 某目录条目 protocol=responses，但没有专属 base_url/api_key，调用使用全局 URL 和用户 token 或全局 key
- **THEN** Resolver 仍构造 Responses 客户端，不因缺少专属连接而落回 Chat Completions

#### Scenario: 专属连接与协议共同生效

- **WHEN** 某目录条目同时具有 protocol=responses 和完整专属连接
- **THEN** 请求通过 Responses 发往该条目 URL 并使用其 key，全局 URL/key 和用户 token 均不参与

#### Scenario: 用户 token 只改变凭证

- **WHEN** 一个未配置专属连接的 responses 模型由不同用户调用，其中仅部分用户配置 token
- **THEN** 所有调用都使用 Responses；token 只按现有规则替换凭证，不改变协议或 base_url

#### Scenario: 目录外标题模型使用全局协议

- **WHEN** title_model 不在模型目录中且 Agent openai.protocol=responses
- **THEN** 标题调用使用 Responses 和普通全局/用户 token 连接规则，不伪造目录条目或专属连接

#### Scenario: 调用失败不跨协议回退

- **WHEN** 按模型解析出的 Responses 或 Chat Completions 调用失败
- **THEN** 错误和瞬态重试保持在同一模型、协议和连接上，不自动改发另一种协议或默认模型
