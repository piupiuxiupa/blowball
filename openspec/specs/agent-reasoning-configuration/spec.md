# agent-reasoning-configuration Specification

## Purpose

定义 Blowball 的 reasoning（思考）配置能力：思考等级的部署级默认来源（`openai.default_reasoning_effort`）、LLM 请求 wire 家族按所选模型目录条目 `thinking` 能力的派生规则，以及 reasoning 家族的参数约束。模型与思考等级是 turn 级属性（目录条目 + 部署默认 + 请求参数），不再按 Agent 配置。

## Requirements

### Requirement: 部署级默认思考等级

系统 SHALL 以数据库模型设置中的 `default_reasoning_effort` 作为部署级默认来源，取值 `none | low | medium | high | xhigh | max`，为空时 SHALL 解析为 `none`。模型条目可设置模型级默认 effort；turn 的生效等级 SHALL 按“请求参数 > 模型级默认 > 部署级默认”解析，且生效等级 SHALL 受所选模型支持集合约束。`openai.default_reasoning_effort` SHALL NOT 再被本地或 Nacos 配置接受；agent 配置 SHALL NOT 包含思考开关或思考等级字段。当任一 agent 配置了 `output_schema` 或共享 `any_output_schema` 为 true，且任一 thinking 模型的有效默认 effort 不为 `none` 时，对应服务 SHALL 在启动模型快照校验阶段失败——结构化输出与非 none reasoning 互斥。

#### Scenario: 部署默认等级生效

- **WHEN** 数据库部署默认 effort 为 `high`，选中的模型没有模型级默认且支持 `high`，请求不携带 effort
- **THEN** 该 turn 全部 LLM 调用发送 `reasoning_effort=high`

#### Scenario: 模型级默认覆盖部署默认

- **WHEN** 部署默认 effort 为 `none`，选中的模型模型级默认是 `medium` 且支持 `medium`，请求不携带 effort
- **THEN** 该 turn 全部 LLM 调用使用 `medium`

#### Scenario: 未设置默认解析为 none

- **WHEN** 部署默认 effort 为空、模型没有模型级默认，且请求不携带 effort
- **THEN** 支持 `none` 的 thinking 模型使用 `none`，非 thinking 模型不发送 effort 参数

#### Scenario: output_schema 与非 none 默认冲突拒绝启动

- **WHEN** 某配置了 `output_schema` 的 agent 存在，且任一 thinking 模型的有效默认 effort 为非 `none`
- **THEN** Agent 在启动模型快照校验阶段失败，服务不就绪

### Requirement: Wire family follows catalog entry capability

LLM 请求的 wire 形态 SHALL 由所选目录条目的 `thinking` 能力决定。`thinking: true` 条目 SHALL 发送其支持集合内的 `reasoning_effort`，并将输出配额发送为 `max_completion_tokens`；`thinking: false` 条目 SHALL NOT 发送 `reasoning_effort`，并将同一配额发送为 `max_tokens`。同一 turn 的全部 agent 调用 SHALL 使用相同模型与 effort。配额数值 SHALL 取自该 turn 解析的目录条目，agent 配置 SHALL NOT 携带配额字段。

#### Scenario: none 在思考条目上显式下发

- **WHEN** turn 解析到支持 `none` 的 `thinking: true` 条目且生效 effort 为 `none`
- **THEN** 请求携带 `reasoning_effort="none"` 与 `max_completion_tokens`，不携带 `max_tokens`

#### Scenario: 不支持 none 的模型使用有效默认

- **WHEN** turn 解析到不支持 `none` 的 `thinking: true` 条目且请求未指定 effort
- **THEN** 请求携带该条目的有效默认 effort 与 `max_completion_tokens`

#### Scenario: 非思考条目不发送 effort

- **WHEN** turn 解析到 `thinking: false` 条目
- **THEN** 请求不携带 `reasoning_effort`，携带 `max_tokens`，不携带 `max_completion_tokens`

### Requirement: Configuration validation

系统 SHALL 在启动模型快照加载时校验部署级默认 effort、各模型支持集合和模型级默认 effort；所有生效默认值 SHALL 属于相应 thinking 模型支持集合。非法配置 SHALL 使启动失败并返回明确错误，不发布无效 Redis 快照。agent 配置中思考相关字段及旧 `openai.default_reasoning_effort` 的残留拒绝见 per-request-model-selection 的“已删除配置字段的残留拒绝”需求。

#### Scenario: Invalid default reasoning effort

- **WHEN** 部署级默认 effort 非法
- **THEN** 系统启动失败并提示取值无效，不静默使用 `none` 或旧配置替代

#### Scenario: Unsupported model fallback fails startup

- **WHEN** 某模型没有模型级默认且不支持部署级默认
- **THEN** 系统启动失败并指出对应模型，不静默改用 `none`

### Requirement: No unsupported sampling parameters for reasoning models

当 turn 的 wire 家族为 reasoning(所选目录条目 `thinking: true`)时,系统 SHALL 不向 provider 发送 `temperature`、`top_p`、`presence_penalty`、`frequency_penalty` 等 reasoning 模型不支持的采样参数。

#### Scenario: Reasoning request omits temperature

- **WHEN** turn 解析到 `thinking: true` 的目录条目
- **THEN** 系统发送的请求中不包含 `temperature` 字段
