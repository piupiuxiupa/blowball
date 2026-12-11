## MODIFIED Requirements

### Requirement: Role-exclusive configuration sections

每个服务的配置文件 SHALL NOT 含有对方角色独占的段落或子 key。违反时配置加载 SHALL fail-fast，错误信息指明该段落/子 key 属于哪个服务。归属矩阵（子 key 级，详见 design）：

- **仅 api 配置**：`server.port`、`auth`、`onlyoffice`（全段）、`artifact.max_snapshot_bytes`（api 仅允许 `artifact.version_service_url`）。
- **仅 agent 配置**：`server.agent_port`、`openai.api_key`/`base_url`/`protocol`/`stream_idle_timeout`、`messages.max_input_tokens` 与队列准入字段（`queue` 除 `enabled` 外）、`agents`、`tools`、`mcp`、`memory`、`scheduled_runtime`、`mcp_market`。
- **双份允许**：`mysql`、`redis`、`jwt`、`storage`、`landlock`、`logging`、`internal_rpc`、`scheduled_tasks`（解析性遗留，`enabled: true` 双方均拒绝）、`scheduled_resources`、`skill_market`、`openai.any_output_schema`、`messages.queue.enabled`、`artifact.version_service_url`。
- **不再属于任一配置文件**：`openai.models`、`default_model`、`default_reasoning_effort`、`title_model`；这些值 SHALL 由 database-backed-model-catalog 的数据库启动快照提供，残留按迁移字段拒绝。

#### Scenario: api 配置出现 agent 独占段落被拒绝
- **WHEN** api 服务的配置文件包含 `agents:` 段
- **THEN** 启动失败，错误信息指明 `agents` 属于 agent 服务配置

#### Scenario: agent 配置出现 api 独占段落被拒绝
- **WHEN** agent 服务的配置文件包含 `onlyoffice:` 段或 `auth:` 段
- **THEN** 启动失败，错误信息指明该段属于 api 服务配置

#### Scenario: 端口 key 各归各文件
- **WHEN** agent 配置包含 `server.port`，或 api 配置包含 `server.agent_port`
- **THEN** 启动失败，错误信息说明本服务监听的端口 key 与监听行为

#### Scenario: api 配置不携带 LLM 凭据
- **WHEN** api 服务的配置文件包含 `openai.api_key`
- **THEN** 启动失败，错误信息指明该字段属于 agent 服务配置

#### Scenario: api 配置不携带 Agent 默认协议
- **WHEN** api 服务的配置文件包含 `openai.protocol`
- **THEN** 启动失败，错误信息指明该字段属于 agent 服务配置

## ADDED Requirements

### Requirement: Agent 全局默认 LLM 协议

Agent 配置 SHALL 支持 `openai.protocol`，取值仅允许 `chat_completions` 或 `responses`。未配置或配置为空串时 SHALL 使用 `chat_completions`，保证存量本地文件与 Nacos 配置行为不变；非法值 SHALL 在配置加载时失败并指出该字段。

该值 SHALL 作为没有非空目录协议覆盖的模型及目录外 title model 的默认协议；目录条目的非空 protocol SHALL 优先。该字段 SHALL NOT 替代模型目录、默认模型、默认 effort 或 title model 的数据库来源，也 SHALL NOT 改变 `openai.base_url`、API key 或用户 token 的解析规则。

#### Scenario: 未配置协议保持现有部署行为

- **WHEN** Agent 使用不含 openai.protocol 的既有配置启动
- **THEN** 全局默认协议为 chat_completions，现有模型请求路径与参数保持不变

#### Scenario: 非法全局协议拒绝加载

- **WHEN** Agent 配置包含 openai.protocol: anthropic 或其他未支持值
- **THEN** 配置加载失败并指出 openai.protocol，不等待首次 LLM 调用才失败

#### Scenario: 目录覆盖全局协议

- **WHEN** 全局 openai.protocol 为 responses，而所选目录条目显式设置 chat_completions
- **THEN** 该条目调用使用 Chat Completions；未设置条目协议的模型和目录外 title model 使用 Responses
