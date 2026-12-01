## MODIFIED Requirements

### Requirement: 部署级默认思考等级

系统 SHALL 以数据库模型设置中的 `default_reasoning_effort` 作为唯一的思考等级默认来源，取值 `none | low | medium | high | xhigh | max`，为空时 SHALL 解析为 `none`。`openai.default_reasoning_effort` SHALL NOT 再被本地或 Nacos 配置接受。agent 配置 SHALL NOT 包含思考开关或思考等级字段；turn 的生效等级 SHALL 为"请求参数 > 部署默认"（解析与门禁见 per-request-model-selection）。当任一 agent 配置了 `output_schema` 或共享 `any_output_schema` 为 true 且数据库部署默认 ≠ none 时，对应服务 SHALL 在启动模型快照校验阶段失败——结构化输出与 reasoning 互斥，无参数 turn 会必然冲突。

#### Scenario: 部署默认等级生效

- **WHEN** 数据库 `default_reasoning_effort` 为 `high` 且请求不携带 effort 参数
- **THEN** 该 turn 全部 LLM 调用发送 `reasoning_effort=high`

#### Scenario: 未设置默认解析为 none

- **WHEN** 数据库 `default_reasoning_effort` 为空且请求不携带 effort 参数
- **THEN** 该 turn 全部 LLM 调用发送 `reasoning_effort=none`（thinking 条目）或不发送（thinking: false 条目）

#### Scenario: output_schema 与非 none 默认冲突拒绝启动

- **WHEN** 某配置了 `output_schema` 的 agent 存在，且数据库 `default_reasoning_effort` 为非 `none` 取值
- **THEN** Agent 在启动模型快照校验阶段失败，服务不就绪

### Requirement: Configuration validation

系统 SHALL 在启动模型快照加载时校验数据库 `default_reasoning_effort` 的取值。当取值不在 `{none, low, medium, high, xhigh, max}` 中时，启动失败并返回明确错误，不发布无效 Redis 快照。agent 配置中思考相关字段及旧 `openai.default_reasoning_effort` 的残留拒绝见 per-request-model-selection 的"已删除配置字段的残留拒绝"需求。

#### Scenario: Invalid default reasoning effort

- **WHEN** 数据库 `default_reasoning_effort` 设置为 `ultra`
- **THEN** 系统启动失败并提示取值无效，不静默使用 none 或旧配置替代
