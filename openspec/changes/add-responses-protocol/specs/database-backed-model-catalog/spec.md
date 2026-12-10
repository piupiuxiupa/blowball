## ADDED Requirements

### Requirement: 模型协议元数据

每个 `model_catalog_entries` 条目 SHALL 支持可选的 `protocol` 字段，用于声明该模型调用使用的线上协议。数据库值 SHALL 在语义判断和快照保存前去除首尾空白；空值表示该条目没有协议覆盖，非空值 SHALL 仅为 `chat_completions` 或 `responses`。协议 SHALL 与条目在同一次一致读取中进入进程内启动快照，并遵循模型目录现有的重启生效规则。

非法协议 SHALL 使 API/Agent 的模型目录启动校验失败，不得发布新的 Redis 快照；错误 SHALL 指出对应条目和协议字段，但不得包含 URL、key 或其他凭据。协议属于运维元数据，`GET /api/v1/models` SHALL 保持现有响应结构且不包含它，Redis 公开目录快照 SHALL 保持现有形状且不依赖该字段驱动运行时路由。

#### Scenario: 协议随条目进入启动快照

- **WHEN** 目录条目 A 的 protocol 为 responses、条目 B 的 protocol 为 chat_completions、条目 C 未设置 protocol
- **THEN** 同一次启动快照分别保留 A/B 的显式协议和 C 的无覆盖状态，供 Agent 在请求时结合全局缺省解析

#### Scenario: 非法协议拒绝启动

- **WHEN** 任一目录条目的 protocol 去空白后不属于 chat_completions 或 responses
- **THEN** API/Agent 在业务监听前启动失败并指出该条目，不发布新 Redis 快照，也不回退为 Chat Completions

#### Scenario: 协议不进入公开目录面

- **WHEN** 含 responses 条目的目录启动成功，随后发布 Redis 快照并处理 /models 请求
- **THEN** Redis 公开目录 JSON 与 /models 响应均保持既有形状，不新增 protocol 字段

#### Scenario: 协议修改重启后生效

- **WHEN** 管理员把一个条目的 protocol 从 chat_completions 改为 responses
- **THEN** 已运行进程继续使用启动快照，全部 API/Agent 副本按既有流程重启后才使用新协议
