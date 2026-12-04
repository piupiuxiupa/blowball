## MODIFIED Requirements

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
