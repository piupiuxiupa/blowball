# per-service-config Specification

## Purpose

定义 `blowball-api` 与 `blowball-agent` 的分服务配置文件契约：各自加载仅属于本服务的配置模板、角色独占段落与未知 key 在加载时 fail-fast、已迁移 key 以迁移指引拒绝，以及双份共享字段保持一致的跨服务契约。
## Requirements
### Requirement: Per-service configuration files

`blowball-api` 与 `blowball-agent` SHALL 各自加载**仅属于本服务**的配置内容。本地文件模式继续使用各自的 `-f/--config` 配置文件（默认 `config.yaml`）；按 `nacos-startup-config` 显式启用 Nacos 时，配置内容 SHALL 来自本服务对应的角色专属 Data ID，且两种来源使用相同的角色校验和业务配置 schema。仓库 SHALL 在 `services/apiserver/config.example.yaml` 与 `services/agent/config.example.yaml` 提供两个服务的配置模板（对齐 `services/scheduler/config.example.yaml` 先例），SHALL NOT 再提供根级统一 `config.example.yaml`。每份模板 SHALL 只含该服务真正用到的段落，并在双份必一致字段处显式标注。

#### Scenario: api 服务加载自身配置文件
- **WHEN** `blowball-api -f /etc/blowball/api.yaml` 启动且未启用 Nacos
- **THEN** 系统以 api 角色校验并加载该文件，不读取 agent 配置

#### Scenario: agent 服务加载自身配置文件
- **WHEN** `blowball-agent -f /etc/blowball/agent.yaml` 启动且未启用 Nacos
- **THEN** 系统以 agent 角色校验并加载该文件，不读取 api 配置

#### Scenario: api 服务从 Nacos 加载自身配置
- **WHEN** api 按 `nacos-startup-config` 启用 Nacos 并获取其角色专属 Data ID
- **THEN** 系统以 api 角色解析和校验该远程 YAML，不读取 agent Data ID 或本地业务配置作为补充

#### Scenario: agent 服务从 Nacos 加载自身配置
- **WHEN** agent 按 `nacos-startup-config` 启用 Nacos 并获取其角色专属 Data ID
- **THEN** 系统以 agent 角色解析和校验该远程 YAML，不读取 api Data ID 或本地业务配置作为补充

#### Scenario: 仓库不再提供根级统一 example
- **WHEN** 检查仓库根目录
- **THEN** 不存在 `config.example.yaml`；两个服务的模板分别位于 `services/apiserver/` 与 `services/agent/`
### Requirement: Role-exclusive configuration sections

每个服务的配置文件 SHALL NOT 含有对方角色独占的段落或子 key。违反时配置加载 SHALL fail-fast，错误信息指明该段落/子 key 属于哪个服务。归属矩阵（子 key 级，详见 design）：

- **仅 api 配置**：`server.port`、`auth`、`onlyoffice`（全段）、`artifact.max_snapshot_bytes`（api 仅允许 `artifact.version_service_url`）。
- **仅 agent 配置**：`server.agent_port`、`openai.api_key`/`base_url`/`protocol`/`stream_idle_timeout`、`messages.max_input_tokens`、`messages.max_turn_duration` 与队列准入字段（`queue` 除 `enabled` 外）、`agents`、`tools`、`mcp`、`memory`、`scheduled_runtime`、`mcp_market`。
- **双份允许**：`database`、`postgres`、`mysql`、`redis`、`jwt`、`storage`、`landlock`、`logging`、`internal_rpc`、`scheduled_tasks`（解析性遗留，`enabled: true` 双方均拒绝）、`scheduled_resources`、`skill_market`、`openai.any_output_schema`、`messages.queue.enabled`、`artifact.version_service_url`。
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

#### Scenario: api 配置不携带 Agent 默认协议

- **WHEN** api 服务的配置文件包含 `openai.protocol`
- **THEN** 启动失败，错误信息指明该字段属于 agent 服务配置

#### Scenario: turn 总时长仅归 agent 配置

- **WHEN** api 配置包含 `messages.max_turn_duration`
- **THEN** 启动失败并指出该字段属于 agent 服务
- **WHEN** agent 配置包含合法正时长 `messages.max_turn_duration`
- **THEN** 该值作为普通交互 turn 的总执行上限
### Requirement: Strict unknown-key rejection

任一服务的配置文件中出现配置 schema 之外的 key（包括拼写错误的段落名或子 key）SHALL 在加载时失败，错误信息包含该 key 的位置。未知 key SHALL NOT 被静默忽略。

#### Scenario: 拼错的段落名被拒绝
- **WHEN** 配置文件包含拼错的顶层段落（如 `mysqll:`）
- **THEN** 启动失败，错误信息指出未知 key `mysqll`

#### Scenario: 拼错的子 key 被拒绝
- **WHEN** 配置文件在合法段落下包含 schema 外子 key（如 `jwt.secrett`）
- **THEN** 启动失败，错误信息指出 `jwt.secrett` 为未知字段
### Requirement: Removed configuration keys fail with migration guidance

已迁移/移除的配置 key 出现在任一服务的配置文件中 SHALL fail-fast 并给出迁移指引。`onlyoffice.version_service_url`（已迁移至 `artifact.version_service_url`）SHALL 按此规则拒绝。

#### Scenario: 旧 version_service_url 报错带迁移指引
- **WHEN** 任一服务的配置文件在 `onlyoffice:` 段内包含 `version_service_url`
- **THEN** 启动失败，错误信息指引改用 `artifact.version_service_url`
### Requirement: Cross-service duplicated configuration contract

两份配置共同携带的字段（`database`、`postgres`、`mysql`、`redis`、`jwt`、`storage`、`openai.any_output_schema`、`internal_rpc` 安全材料与 `scheduler_endpoint`、`scheduled_resources`、`skill_market`）SHALL 保持一致；两份 example 模板 SHALL 在这些字段处标注"必须与另一服务一致"。系统 SHALL NOT 在运行时做跨文件一致性校验（单服务加载时不可见对方文件）；不一致 SHALL 以既有显性失败暴露，而非静默行为分叉。模型目录、默认模型、默认 effort 和标题模型 SHALL NOT 再作为双份配置字段存在，API/Agent SHALL 通过同一关系型存储中的权威表及各自启动快照取得一致模型语义。

`openai.any_output_schema` SHALL 默认为 `false`，仅声明任一 root/generic SubAgent 是否配置非空 `output_schema`。API SHALL 只读取该布尔值进行模型校验，不读取 Agent 配置或 schema 内容。Agent SHALL 在本地文件与 Nacos 加载时核对标志与实际 schema 是否一致；不一致 SHALL 拒绝加载并指向共享标志。标志为 `true` 时，双方 SHALL 在数据库模型快照加载后拒绝非 `none` 默认 effort，并在请求/任务校验时拒绝非 `none` effort。启用 schema 的旧配置 SHALL 显式补充两份一致的标志，不通过恢复 API 的 `agents` 段解决。

#### Scenario: jwt.secret 不一致时令牌被对端拒绝

- **WHEN** 两份配置的 `jwt.secret` 不一致，用户经 api 登录取得 token 后向 agent 发送流式消息请求
- **THEN** agent 返回 401，token 无法跨服务使用

#### Scenario: 数据库目录消除双份模型配置漂移

- **WHEN** API 和 Agent 连接同一模型数据库并分别成功加载启动快照
- **THEN** `/api/v1/models` 与 Agent 消息解析使用同一代际的目录和默认项，不需要也不能从两份 YAML 读取模型目录

#### Scenario: example 模板标注必一致字段

- **WHEN** 检查两份 example 模板中 `database`、`postgres`、`mysql`、`redis`、`jwt`、`openai.any_output_schema` 等双份字段
- **THEN** 模板注释显式标注这些字段必须与另一服务的配置保持一致，且模板不包含已入库的模型目录或默认项

#### Scenario: 共享 schema 标志保留任务保存校验

- **WHEN** 双方标志为 `true`、Agent 配置 root 或 generic SubAgent schema，且保存定时任务时显式选择非 `none` effort
- **THEN** API 在任务持久化前返回 `INVALID_EFFORT`，与 Agent 模型准入校验一致

#### Scenario: Agent 拒绝不匹配的 schema 标志

- **WHEN** Agent 本地文件或 Nacos YAML 中标志与实际非空 schema 的存在状态不同
- **THEN** 加载失败，错误指向 `openai.any_output_schema` 并提示双份配置同步

#### Scenario: 未启用 schema 的旧配置保持兼容

- **WHEN** 双方未设置共享标志，且 Agent 没有非空 schema
- **THEN** 标志按 `false` 处理，模型原本支持的非 `none` effort 仍可用于任务

#### Scenario: 共享标志拒绝非 none 默认 effort

- **WHEN** 双方标志为 `true` 且数据库默认 effort 为非 `none`
- **THEN** API 和 Agent 均在启动模型快照校验阶段失败，不等待任务运行时才暴露冲突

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
### Requirement: 数据库后端配置校验

`database.backend` SHALL 只接受 `mysql` 或 `postgres`，省略时 SHALL 取 `mysql`，使不含该字段的现有配置保持原有行为。后端为 `mysql` 时 `mysql.dsn` SHALL 必填；后端为 `postgres` 时 `postgres.dsn` SHALL 必填，`mysql.dsn` 可以省略，也允许保留 `mysql` 段以便回滚。取值非法 SHALL 在配置加载时失败并指出该字段。scheduler 的配置 SHALL 提供相同的两个字段和相同的校验。

#### Scenario: 现有配置不改仍然启动

- **WHEN** 配置文件不含 `database` 段和 `postgres` 段，只含原有的 `mysql.dsn`
- **THEN** 服务按 mysql 后端启动，行为与变更前一致

#### Scenario: 选择 postgres 但缺少连接串被拒绝

- **WHEN** 配置文件的 `database.backend` 为 `postgres` 且未提供 `postgres.dsn`
- **THEN** 启动失败，错误信息指出 `postgres.dsn` 必填

#### Scenario: 未知后端被拒绝

- **WHEN** `database.backend` 为 `sqlite`
- **THEN** 启动失败，错误信息指出 `database.backend` 只接受 `mysql` 或 `postgres`

#### Scenario: 保留 mysql 段用于回滚

- **WHEN** 配置文件的 `database.backend` 为 `postgres`，且同时含 `mysql.dsn` 和 `postgres.dsn`
- **THEN** 服务按 postgres 后端启动
