## MODIFIED Requirements

### Requirement: Agent configuration from file
主 Agent 与通用子 Agent 的 name、system_prompt、tools 列表、mcp 配置、skills 配置、output_schema 及 max_rounds（tool-calling 循环上限）SHALL 从 config.yaml 加载，其中 tools 列表中的名称可以解析为内置工具或已通过 MCP client 注册的外部 MCP 代理工具。子 Agent 配置 SHALL 位于 `agents.subagent` 段（通用默认值 + max_depth/max_concurrent/max_total_per_turn 预算 + 可选命名 presets），固定角色段 `agents.chongzhi` / `agents.liang` SHALL NOT 再被接受。agent 配置 SHALL NOT 包含任何 LLM 参数字段——模型、思考等级、输出配额（`max_tokens`/`max_completion_tokens`）与续写配置均为 turn 级属性，由数据库模型目录启动快照 + 部署默认 + 请求参数解析得出（见 per-request-model-selection 与 database-backed-model-catalog），并统一注入该 turn 的全部 agent。未设置或 `<= 0` 的 `max_rounds` SHALL 回退到默认值 `100`。

#### Scenario: Load agent config on startup
- **WHEN** 服务启动
- **THEN** 系统从 config.yaml 加载主 Agent 与 `agents.subagent` 通用配置（含预算与 presets），并从合并后的工具注册表（内置工具 + 外部 MCP 代理工具）解析 tools 列表；模型目录另从数据库启动快照加载，不进入 agent 配置

#### Scenario: Legacy role sections rejected
- **WHEN** config.yaml 仍包含 `agents.chongzhi` 或 `agents.liang` 段
- **THEN** 配置加载失败，错误信息指向 `agents.subagent` 迁移

#### Scenario: Configurable tool permissions
- **WHEN** 派发未收窄且子 Agent 有效工具集为空
- **THEN** 该子 Agent 调用 LLM 时不传递 tools 参数

#### Scenario: Configurable MCP permissions
- **WHEN** Agent 配置中 mcp.servers 非空
- **THEN** 系统仅把允许的服务器及工具纳入该 Agent 的工具列表和系统提示词

#### Scenario: Configurable skill permissions
- **WHEN** Agent 配置中 skills 列表非空
- **THEN** 系统仅把这些 skill 纳入该 Agent 的系统提示词 skill catalog

#### Scenario: Default max_rounds when unset
- **WHEN** 某 Agent 配置未设置 `max_rounds`（或设为 `<= 0`）
- **THEN** 该 Agent 的 tool-calling 循环上限 SHALL 取默认值 `100`

#### Scenario: agent 残留 max_tokens 拒绝加载
- **WHEN** config.yaml 的某 agent 段包含 `max_tokens`
- **THEN** 配置加载失败，错误信息指向数据库 `model_catalog_entries.max_completion_tokens` 迁移（残留拒绝见 per-request-model-selection）
