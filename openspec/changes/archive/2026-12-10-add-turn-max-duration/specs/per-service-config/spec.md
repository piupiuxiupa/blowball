## MODIFIED Requirements

### Requirement: Role-exclusive configuration sections

每个服务的配置文件 SHALL NOT 含有对方角色独占的段落或子 key。违反时配置加载 SHALL fail-fast，错误信息指明该段落/子 key 属于哪个服务。归属矩阵（子 key 级，详见 design）：

- **仅 api 配置**：`server.port`、`auth`、`onlyoffice`（全段）、`artifact.max_snapshot_bytes`（api 仅允许 `artifact.version_service_url`）。
- **仅 agent 配置**：`server.agent_port`、`openai.api_key`/`base_url`/`stream_idle_timeout`、`messages.max_input_tokens`、`messages.max_turn_duration` 与队列准入字段（`queue` 除 `enabled` 外）、`agents`、`tools`、`mcp`、`memory`、`scheduled_runtime`、`mcp_market`。
- **双份允许**：`mysql`、`redis`、`jwt`、`storage`、`landlock`、`logging`、`internal_rpc`、`scheduled_tasks`（解析性遗留，`enabled: true` 双方均拒绝）、`scheduled_resources`、`skill_market`、`openai.any_output_schema`、`messages.queue.enabled`、`artifact.version_service_url`。
- **不再属于任一配置文件**：`openai.models`、`default_model`、`default_reasoning_effort`、`title_model`；这些值 SHALL 由 database-backed-model-catalog 的数据库启动快照提供，残留按迁移字段拒绝。

`messages.max_turn_duration` 省略时 SHALL 默认为 `2h`；显式值 SHALL 为正 Go duration。显式 `0` 或负值 SHALL 拒绝加载，不得解释为关闭兜底。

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

#### Scenario: turn 总时长仅归 agent 配置

- **WHEN** api 配置包含 `messages.max_turn_duration`
- **THEN** 启动失败并指出该字段属于 agent 服务
- **WHEN** agent 配置包含合法正时长 `messages.max_turn_duration`
- **THEN** 该值作为普通交互 turn 的总执行上限
