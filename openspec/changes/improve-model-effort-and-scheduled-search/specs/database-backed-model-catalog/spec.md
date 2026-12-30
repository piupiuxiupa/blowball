# Spec Delta

## ADDED Requirements

### Requirement: Per-model reasoning-effort capabilities and defaults

每个模型目录条目 SHALL 声明其支持的 reasoning effort 集合；`thinking: true` 的集合 SHALL 为 `{none, low, medium, high, xhigh, max}` 的非空子集，`thinking: false` 的集合 SHALL 为空。条目可选声明模型级默认 effort；未声明时 thinking 模型使用部署级默认 effort。thinking 模型的有效默认值 SHALL 属于其支持集合；非 thinking 模型 SHALL 无有效 effort 默认值。配置无效时 API/Agent SHALL 在启动快照校验阶段失败。

#### Scenario: A model cannot disable reasoning

- **WHEN** 某 `thinking: true` 模型的支持集合不含 `none`，且设置了集合内的模型级默认 effort
- **THEN** 该模型快照保留其独立的支持集合和模型级默认值，其他模型的能力不受影响

#### Scenario: Model default falls back to the deployment default

- **WHEN** 某 thinking 模型没有配置模型级默认 effort，且部署级默认 effort 属于该模型的支持集合
- **THEN** 该模型的有效默认 effort 为部署级默认值

#### Scenario: Invalid effort configuration prevents readiness

- **WHEN** effort 名称非法、thinking 模型的支持集合为空、非 thinking 模型声明了 effort，或 thinking 模型的有效默认值不受该模型支持
- **THEN** API/Agent 拒绝发布无效模型快照并在就绪前启动失败

### Requirement: Public per-model reasoning effort options

`GET /api/v1/models` SHALL expose each model's supported reasoning effort values and effective model default. A non-thinking model SHALL expose an empty supported set and a `null` effective default; existing model identity, authentication, snapshot, and secret-exclusion behavior SHALL remain unchanged.

#### Scenario: List per-model effort choices

- **WHEN** an authenticated user requests `/api/v1/models`
- **THEN** each thinking model includes its supported values and effective default, while non-thinking models include an empty set and `null`

#### Scenario: Public effort metadata remains a startup snapshot

- **WHEN** model-catalog tables change after API startup
- **THEN** `/api/v1/models` continues returning the current process snapshot until restart, without exposing connection credentials
