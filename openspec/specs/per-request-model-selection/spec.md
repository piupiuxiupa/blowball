# per-request-model-selection Specification

## Purpose

定义按请求选择模型与思考等级的能力：必填的 `openai.models` 模型目录（含 `default_model`、`default_reasoning_effort` 与 `title_model`）、`POST /messages` 的 `model` / `reasoning_effort` 请求参数及其双轴解析与校验规则、解析结果对该 turn 全部 agent（根 Confucius 与动态子代理）的一致覆盖、已删除配置字段的残留拒绝，以及 `GET /api/v1/models` 模型列表端点。

## Requirements

### Requirement: 模型目录配置

系统 SHALL 要求数据库模型目录至少包含 1 条有效条目，并在 API/Agent 启动时按 database-backed-model-catalog 的要求加载为进程固定快照。每条目包含 `name`（目录内唯一的稳定模型 ID，同时是客户端选择值和供应商请求值）、`display`（非空且非纯空白的用户展示名，不是选择轴）、`max_context_tokens`（正整数）、`thinking`（该模型是否支持 reasoning，同时决定 wire 家族）、`max_completion_tokens`（输出 token 配额，正整数；`thinking: true` 条目在 wire 上映射为 `max_completion_tokens`，`thinking: false` 条目映射为 `max_tokens`）。每条目还包含 `vision`（缺省 false）、逐条目续写参数（语义见 llm-length-continuation），以及可选且必须成对配置的 `base_url`/`api_key` 专属连接（语义见 per-model-connections）。数据库 `default_model` SHALL 以 `name` 指定缺省模型，为空时取稳定排序后的第一条。数据库 `default_reasoning_effort` SHALL 为可选部署级默认思考等级，取值 `none|low|medium|high|xhigh|max`，为空时解析为 `none`。数据库 `title_model` SHALL 为可选标题生成网关模型 ID，为空时取缺省目录条目的 `name`，且不必属于目录。请求 `model`、工具模型引用、专属连接查找和所有发往供应商的模型字段 SHALL 使用 `name`；`display` SHALL NOT 作为选择别名、连接别名或进入 LLM 请求。配置完整专属连接的条目 SHALL 使用该条目 URL/key；未配置的条目 SHALL 继续使用全局 `openai.base_url` 和普通用户 token/全局 key 规则。连接配置 SHALL NOT 改变模型、effort、配额、续写或 turn 内统一模型的解析结果。空目录、重名、空白展示名、非正配额、未知默认模型、非法默认 effort、非法续写参数或半配置专属连接 SHALL 使对应服务在启动快照校验阶段失败；不得从 YAML/Nacos 或旧 Redis 回退。

#### Scenario: 未配置目录时加载失败

- **WHEN** 数据库模型目录未初始化或为空，API 或 Agent 启动
- **THEN** 对应服务启动失败，错误信息指明数据库目录必填，服务不读取旧 YAML 或 Redis 快照替代

#### Scenario: 目录配置校验

- **WHEN** 数据库目录存在重名条目，或某条目 `display` 为空/纯空白，或某条目 `max_context_tokens`/`max_completion_tokens` 非正整数，或 `default_model` 不在目录内，或 `default_reasoning_effort` 不在封闭集合内，或某条目续写参数为负数，或某条目仅配置 base_url/api_key 之一
- **THEN** 对应服务启动快照校验失败，服务不启动，也不发布该无效快照；半配置连接不得由全局或用户凭据补全

#### Scenario: 标题模型缺省回退

- **WHEN** 数据库 `title_model` 为空
- **THEN** 标题生成使用缺省目录条目的 `name` 作为网关模型 ID，若该条目配置专属连接则按其实际模型名命中

#### Scenario: 条目缺 max_completion_tokens 拒绝加载

- **WHEN** 某目录条目的 `max_completion_tokens` 为 0 或负数等无效值，导致无法构造有效快照
- **THEN** 对应服务启动失败，错误信息指明该条目名与必填正配额语义

#### Scenario: vision 缺省为 false

- **WHEN** 某目录条目通过 SQL 缺省 `vision`
- **THEN** 该条目按 `vision: false` 进入启动快照，其他有效配置正常通过

#### Scenario: 展示名与供应商模型 ID 分离

- **WHEN** 目录条目为 `name = glm-5.3`、`display = GLM 5.3`，客户端以 `model = glm-5.3` 发起 turn
- **THEN** resolver 选择该条目，发往供应商的请求模型为 `glm-5.3`，`GLM 5.3` 不进入 ModelOverride、LLMRequest 或专属连接查找

#### Scenario: 展示名不能作为模型选择值

- **WHEN** 客户端以 `model = GLM 5.3` 发起请求，而目录只有 `name = glm-5.3` 的对应条目
- **THEN** 请求返回 `INVALID_MODEL`，不把展示名隐式映射为模型 ID，也不回退到默认模型

#### Scenario: 专属连接不改变 turn 模型语义

- **WHEN** 请求选择一个具有专属连接且设置了 thinking、配额和续写参数的目录条目
- **THEN** 该 turn 仍按原规则把同一模型、effort、配额和续写应用到根/子 Agent，仅 LLM 客户端连接按专属条目解析，公开请求和响应 DTO 不变

### Requirement: 请求选择模型

系统 SHALL 接受 `POST /messages` 请求体的可选 `model` 参数,其值必须在模型目录内;未知模型 SHALL 返回 400 `INVALID_MODEL`。`model` 缺省时 SHALL 使用 `default_model`。当请求携带非空 `attachment_ids` 且解析出的目录条目 `vision` 为 false 时,系统 SHALL 返回 HTTP 400 `MODEL_NOT_VISION`,拒绝 MUST 发生在占用 turn 槽与任何持久化之前,不做静默降级或转述。

#### Scenario: 选择目录内模型

- **WHEN** 请求携带 `model: "glm-4.7"` 且该名称在目录内
- **THEN** 本 turn 使用 glm-4.7(含其 `max_completion_tokens` 配额与 `length_continue` 续写配置),且该模型名记录于 run 元数据与 `turn_usage.model`

#### Scenario: 未知模型被拒

- **WHEN** 请求携带 `model: "gpt-99"`(不在目录内)
- **THEN** 系统返回 HTTP 400,错误码 `INVALID_MODEL`

#### Scenario: 携带附件但模型无 vision 能力

- **WHEN** 请求携带 `attachment_ids: ["a1"]`,且解析出的目录条目 `vision` 为 false
- **THEN** 系统返回 HTTP 400,错误码 `MODEL_NOT_VISION`,不创建 run、不写消息、不产生 LLM 调用

#### Scenario: 携带附件且模型具备 vision 能力

- **WHEN** 请求携带 `attachment_ids: ["a1"]`,且解析出的目录条目 `vision` 为 true
- **THEN** 模型解析正常进行,附件按 image-attachments 的渲染要求进入本轮模型请求

### Requirement: 请求选择思考等级与派生规则

系统 SHALL 接受可选 `reasoning_effort` 参数，取值 `none | low | medium | high | xhigh | max`。请求解析 SHALL 分别解析模型与 effort：模型为请求 `model` 或缺省目录条目；thinking 模型的 effort 为显式请求值、模型级默认值、部署级默认值，按此顺序选取，且最终值 SHALL 在所选模型支持集合内。对 `thinking: false` 模型，显式非 `none` SHALL 返回 400 `INVALID_EFFORT`；部署默认值不适用时 SHALL 不发送 effort 参数。对 thinking 模型显式指定不支持的等级 SHALL 返回 400 `INVALID_EFFORT`，不得静默降级。

#### Scenario: effort=none 显式下发

- **WHEN** 所选模型 `thinking: true` 且支持 `none`，请求携带 `reasoning_effort: "none"`
- **THEN** 该 turn 的 LLM 请求携带 `reasoning_effort="none"` 并使用 `max_completion_tokens` 分支

#### Scenario: 显式不支持的等级被拒绝

- **WHEN** 客户端为 thinking 模型传入其支持集合之外的等级，包括该模型不支持的 `none`
- **THEN** 系统返回 HTTP 400 `INVALID_EFFORT`，不启动 turn

#### Scenario: 显式支持的等级优先于默认

- **WHEN** 客户端显式传入所选模型支持的 `reasoning_effort`
- **THEN** turn 使用该等级，覆盖模型级与部署级默认

#### Scenario: 模型级默认优先于部署级默认

- **WHEN** thinking 模型配置了模型级默认，且请求未显式传入 effort
- **THEN** turn 使用模型级默认，即使部署级默认不同

#### Scenario: 部署默认用于没有模型级默认的模型

- **WHEN** thinking 模型没有模型级默认，且请求未显式传入 effort
- **THEN** turn 使用该模型支持集合内的部署级默认

#### Scenario: effort 作用于非思考模型被拒

- **WHEN** 所选模型 `thinking: false` 且请求携带 `reasoning_effort: "high"`
- **THEN** 系统返回 HTTP 400，错误码 `INVALID_EFFORT`

#### Scenario: 非思考模型不发送 effort

- **WHEN** 所选模型为 `thinking: false` 且请求未传入非 `none` effort
- **THEN** 系统正常执行且不向 provider 发送 `reasoning_effort`

#### Scenario: 部署默认撞上非思考条目时钳制

- **WHEN** 部署默认值为 `high`，请求选择 `thinking: false` 的条目且未携带 effort
- **THEN** 该 turn effort 钳为 `none` 并记录 WARN，正常执行且不向 provider 发送 `reasoning_effort`

### Requirement: turn 内全部 agent 一致覆盖

模型、思考等级、输出配额与续写配置 SHALL 为 turn 级属性：系统 SHALL 将解析条目的（模型、有效思考等级、`max_completion_tokens`、`length_continue`）同时应用于该 turn 全部 agent（根 Confucius 与动态子代理）的全部 LLM 调用（含轮数上限收尾回合）；agent 配置 SHALL NOT 携带模型、思考或输出配额字段。若任一 agent 配置了 `output_schema` 且解析结果 effort ≠ none，系统 SHALL 返回 400，不静默降级。

#### Scenario: turn 内全部 agent 同模型同配额

- **WHEN** 请求选择 `gpt-5` 与该模型支持的 `high`
- **THEN** 本 turn 全部 agent 的 LLM 调用使用相同模型、effort 和该条目的输出配额

#### Scenario: output_schema 冲突 fail fast

- **WHEN** 某配置了 `output_schema` 的 agent 存在，且请求解析结果 effort ≠ none
- **THEN** 系统返回 HTTP 400，请求不进入 orchestrator

#### Scenario: 无参数时同样统一

- **WHEN** 请求不携带 `model` 与 `reasoning_effort`
- **THEN** 全部 agent 使用缺省目录模型及该模型的有效默认 effort、配额与续写配置

### Requirement: 模型列表端点

系统 SHALL 提供 `GET /api/v1/models`（JWT 鉴权），返回模型目录、缺省模型名和部署级默认思考等级。每个目录条目 SHALL 包含 `name`、`max_context_tokens`、`max_completion_tokens`、`thinking`、`vision`、`reasoning_efforts` 和该模型的有效 `default_reasoning_effort`；非 thinking 模型的有效默认 SHALL 为 `null`。条目的 `length_continue` 子块 SHALL NOT 出现在响应中。

#### Scenario: 列出目录

- **WHEN** 已认证用户请求 `GET /api/v1/models`
- **THEN** 系统返回 HTTP 200，条目包含各模型支持等级和有效默认值，顶层保留部署级 `default_reasoning_effort`

#### Scenario: 未认证被拒

- **WHEN** 未携带有效 JWT 请求 `GET /api/v1/models`
- **THEN** 系统返回 HTTP 401

### Requirement: 已删除配置字段的残留拒绝

系统 SHALL 在配置加载时拒绝已删除或迁移的字段残留：`openai.model`、顶层 `openai.max_context_tokens`、`agents.<name>.model`、`agents.<name>.thinking`、`agents.<name>.reasoning_effort`、`agents.<name>.max_tokens`、顶层 `openai.length_continue`，以及已迁入数据库的 `openai.models`、`openai.default_model`、`openai.default_reasoning_effort`、`openai.title_model`。任一残留 SHALL 使本地文件或 Nacos 配置加载失败并输出指向数据库目录/设置或现行替代配置的错误信息，SHALL NOT 被静默忽略或作为运行时 fallback。

#### Scenario: 残留 thinking 字段被拒

- **WHEN** config.yaml 的 `agents.confucius` 仍包含 `thinking: true`
- **THEN** 配置加载失败，错误信息指向数据库 `default_reasoning_effort` 设置迁移

#### Scenario: 残留 openai.model 被拒

- **WHEN** config.yaml 仍包含 `openai.model`
- **THEN** 配置加载失败，错误信息指向数据库 `title_model` 设置迁移

#### Scenario: 残留 agent max_tokens 被拒

- **WHEN** config.yaml 的 `agents.chongzhi` 仍包含 `max_tokens: 8192`
- **THEN** 配置加载失败，错误信息同时指出 legacy role 段移除和数据库目录条目的 `max_completion_tokens` 迁移

#### Scenario: 残留全局 length_continue 被拒

- **WHEN** config.yaml 仍包含顶层 `openai.length_continue` 块
- **THEN** 配置加载失败，错误信息指向数据库模型条目的逐条目续写字段迁移

#### Scenario: 已入库字段残留被拒

- **WHEN** API 或 Agent 的本地/Nacos 配置仍包含 `openai.models`、`default_model`、`default_reasoning_effort` 或 `title_model`
- **THEN** 配置加载失败，错误信息指向 `model_catalog_entries` 或 `model_catalog_settings`，服务不把这些值与数据库混合使用
