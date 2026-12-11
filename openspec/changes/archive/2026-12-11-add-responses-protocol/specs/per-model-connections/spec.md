## ADDED Requirements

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
