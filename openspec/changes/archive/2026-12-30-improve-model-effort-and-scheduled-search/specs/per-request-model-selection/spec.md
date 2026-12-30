# Spec Delta

## MODIFIED Requirements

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
