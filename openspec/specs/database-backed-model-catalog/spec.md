# database-backed-model-catalog Specification

## Purpose

定义以 MySQL 为权威来源的模型目录与部署默认设置：启动时一致读取和完整校验、Redis 单一无 TTL 快照发布、请求路径使用进程内固定快照、全部模型消费者共享目录语义，以及模型 ID 与展示名分离和重启生效、fail-closed 的维护契约。

## Requirements

### Requirement: MySQL 模型目录与设置的权威存储

系统 SHALL 使用 MySQL `model_catalog_entries` 保存有序模型条目，每行包含唯一 `name`、非空且非纯空白的 `display`、正整数 `max_context_tokens` 和 `max_completion_tokens`、布尔 `thinking`/`vision`，以及非负的逐条目续写步长和次数。每行 SHALL 包含可选的 `base_url` 和 `api_key` 连接字段；二者均为空表示该条目没有专属连接，二者均非空表示完整专属连接，具体优先级与保密规则由 `per-model-connections` 定义。`name` SHALL 作为稳定模型 ID、客户端选择值、内部引用、专属连接查找键和发往供应商的网关模型 ID；`display` SHALL 只作为用户可读展示名，不要求唯一，不参与查找、排序、默认项、请求匹配或连接查找。系统 SHALL 使用 `model_catalog_settings` 的单行记录保存可空/空串语义的 `default_model`、`default_reasoning_effort` 和 `title_model`。条目 SHALL 按 `sort_order, name` 稳定排序；设置行缺失 SHALL 等价于三个设置为空。默认模型为空时 SHALL 取排序后第一条，默认 effort 为空时 SHALL 为 `none`，标题模型为空时 SHALL 取最终默认模型的 `name`。`default_model` SHALL 引用目录条目的 `name`；`title_model` SHALL 使用网关模型 ID，且 SHALL NOT 被要求属于可选目录。

#### Scenario: 数据库目录解析为有效启动快照

- **WHEN** 目录含多条不同 sort_order 的有效模型，设置指定 default_model、default_reasoning_effort 和 title_model
- **THEN** 启动快照按 sort_order/name 保留条目顺序，并使用设置中的三个值

#### Scenario: 模型 ID 与展示名分别进入快照

- **WHEN** 目录条目的 `name` 为 `glm-5.3`、`display` 为 `GLM 5.3`
- **THEN** 启动快照同时保留两个字段，`name` 继续作为引用、连接查找键和供应商请求 ID，`display` 只作为展示元数据

#### Scenario: 模型专属连接随条目进入内存快照

- **WHEN** 目录条目同时具有非空 base_url 和 api_key
- **THEN** 两个值与该条目在同一次一致读取中进入进程内快照，并按 name 关联，不需要第二张运行时连接表

#### Scenario: 缺省设置沿用既有回退

- **WHEN** 目录非空而设置行不存在或三个字段均为空
- **THEN** 默认模型为排序后第一条的 `name`，默认 effort 为 none，标题模型等于该默认模型 ID

#### Scenario: 独立标题模型不必可选

- **WHEN** title_model 是一个不在目录中的网关模型 ID
- **THEN** 启动快照可正常生成，该 ID 只用于标题生成，不出现在用户可选目录中，也没有可从目录继承的专属连接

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

### Requirement: 启动时一致读取并完整校验

API 和 Agent SHALL 各自在 MySQL/Redis 初始化后、业务装配和监听前，通过同一 MySQL 只读事务读取目录与设置并构造启动快照。系统 SHALL 校验目录至少一条、`name` 非空唯一、`display` 非空且非纯空白、上下文和输出配额为正整数、续写参数非负、每条目的 `base_url`/`api_key` 成对为空或成对非空、显式默认模型存在、默认 effort 属于 `none|low|medium|high|xhigh|max`。任一数据库读取或校验失败 SHALL 使该进程启动失败，SHALL NOT 使用旧 Redis、YAML/Nacos 或隐式合成目录降级，也 SHALL NOT 以 `name` 隐式回填空白 `display` 或用全局 URL/key 补全半配置连接。

#### Scenario: 空目录拒绝启动

- **WHEN** API 或 Agent 启动时目录表没有任何条目
- **THEN** 进程在业务监听前失败，错误明确指出模型目录为空，不读取旧配置或旧 Redis 快照作为替代

#### Scenario: 非法条目或默认项拒绝启动

- **WHEN** 任一条目 `display` 为空/纯空白、配额非正、续写参数为负、仅 base_url/api_key 之一非空、默认模型不在目录或默认 effort 为非法值
- **THEN** 进程启动失败并指出对应条目或设置，不发布新 Redis 快照，不错误回退全局连接；连接校验错误不包含 URL/key 的值

#### Scenario: 设置与条目读取保持一致

- **WHEN** 启动加载同时读取 settings 和 entries
- **THEN** 两次查询位于同一数据库一致快照中，不组合来自不同维护代际的默认项、目录或条目连接

### Requirement: Redis 单一无 TTL 覆盖快照

模型快照校验全部通过后，系统 SHALL 将完整有序目录的公开选择元数据（包括每条目的 `name` 和 `display`）、默认模型、默认 effort 和标题模型编码为一个 JSON 文档，并通过覆盖写 `SET model_catalog:snapshot` 发布，expiration SHALL 为 0（无 TTL）。系统 SHALL NOT 使用 SETNX、多 key 分拆发布或保留旧值。JSON SHALL 包含运行时所需续写参数，但 SHALL NOT 包含条目的 `base_url`、`api_key`、全局 API key、用户 token、DSN 或其他连接信息/凭据。Redis 发布失败 SHALL 使启动失败；进程内存 SHALL 使用刚验证的本地完整快照而不是重新读回 Redis，Agent 的专属连接也只从该内存快照派生。

#### Scenario: 每次启动覆盖旧缓存

- **WHEN** Redis 已存在上一代模型快照，服务重启并成功加载新一代数据库数据
- **THEN** 同一 key 被完整替换为新一代 JSON，key 无过期时间，不保留旧条目、旧默认项或旧连接信息

#### Scenario: Redis 发布失败不就绪

- **WHEN** 数据库快照有效但 Redis SET 返回错误
- **THEN** 服务启动失败，业务 handler 不开始接收请求

#### Scenario: 快照不含秘密或模型连接

- **WHEN** 目录含专属连接，且检查 Redis JSON 或模型启动日志
- **THEN** 其中只包含模型目录公开元数据与非秘密设置，不包含模型 base_url/api_key、全局 API key、用户 LLM token、MCP 凭据或数据库 DSN

### Requirement: 请求运行时使用进程内固定快照

服务完成启动后，所有模型解析 SHALL 使用本进程启动时保存的不可变快照，请求路径 SHALL NOT 读取 MySQL 或 Redis，也 SHALL NOT 通过 watcher、轮询、cache miss 或 Pub/Sub 刷新。数据库或 Redis 的外部变化 SHALL 在当前进程重启前保持无效；下次成功启动 SHALL 重新读取 MySQL、覆盖 Redis 并建立新进程快照。

#### Scenario: 修改数据库不热更新

- **WHEN** 运行中服务的模型表被新增、修改或删除一行
- **THEN** 当前进程的 `/models`、消息解析和任务校验继续使用启动快照，直到该进程重启

#### Scenario: 修改或驱逐 Redis 不影响运行进程

- **WHEN** 外部直接覆盖或删除 `model_catalog:snapshot`
- **THEN** 已运行进程的模型选择不变，也不因 cache miss 回读数据库；下次启动从 MySQL 恢复 Redis 快照

#### Scenario: 重启后新模型生效

- **WHEN** 管理员修改模型表并成功重启 API/Agent
- **THEN** 新进程使用新目录和默认项，Redis 快照同步被覆盖

### Requirement: 全部模型消费者共享同一启动快照

普通消息、scheduled runtime、API 定时任务保存校验、`GET /api/v1/models`、标题生成、compaction 默认摘要模型、vision 和 webfetch 摘要 SHALL 从对应进程的同一启动快照派生模型信息；Agent 的模型专属连接查找也 SHALL 只使用该启动快照。每 turn 的模型、effort、输出配额和续写配置 SHALL 继续统一作用于根 Agent 与动态子 Agent，每个实际 LLM 请求 SHALL 按其模型 ID 从该快照选择专属连接或普通规则。Scheduler SHALL 继续通过 main-service control RPC 进行任务校验，SHALL NOT 直接加载模型表、连接信息或 Redis 快照。per-user token 只改变未配置专属连接模型的凭证，不改变全局模型快照、任何模型 base URL 或专属连接的优先级。

#### Scenario: API 列表与任务校验使用相同目录

- **WHEN** 同一 API 进程收到 `/models` 和定时任务保存请求
- **THEN** 两者使用同一进程快照中的条目、默认模型和默认 effort，不发生一个读 Redis、另一个读 YAML 的分叉，且二者均不暴露连接字段

#### Scenario: Agent 主对话和副驾使用相同目录

- **WHEN** Agent 执行含动态子 Agent、compaction、vision 或 webfetch 摘要的 turn
- **THEN** 主 turn 的目录解析和各副驾的目录引用均来自该 Agent 启动快照，每个调用按实际模型 ID 选择专属连接；只有未配置专属连接的调用仍按现有规则独立解析 per-user token

#### Scenario: Scheduler 无模型存储依赖

- **WHEN** Scheduler 保存或物化任务
- **THEN** 模型有效性仍由 main-service 校验和 Agent 执行快照决定，Scheduler 不查询模型目录表或模型连接

### Requirement: 配置字段移除与启动后交叉校验

配置文件 SHALL NOT 再接受 `openai.models`、`openai.default_model`、`openai.default_reasoning_effort` 或 `openai.title_model`；本地文件与 Nacos 角色 YAML 中任一残留 SHALL 在配置加载时失败并给出数据库表迁移指引。`openai.api_key`、`base_url`、`stream_idle_timeout` SHALL 保持 Agent-only，`openai.any_output_schema` SHALL 保持 API/Agent 共享。默认 effort 与 `any_output_schema`、Agent 实际 output_schema 的冲突，以及 view_image/webfetch 对目录条目的引用 SHALL 在数据库快照加载后、服务就绪前校验。`blowball-api seed` SHALL 只加载配置，不要求模型表非空。

#### Scenario: 旧 YAML 模型字段带迁移指引拒绝

- **WHEN** API 或 Agent 的配置仍含任一已迁移模型字段
- **THEN** 配置加载失败，错误指向对应数据库目录/设置表，不静默忽略或作为 fallback 使用

#### Scenario: output_schema 与数据库默认 effort 冲突

- **WHEN** `any_output_schema` 为 true 或 Agent 实际配置非空 output_schema，且数据库默认 effort 非 none
- **THEN** 对应进程在模型快照校验阶段拒绝启动，不等待无参数 turn 才失败

#### Scenario: 工具模型引用在启动时解析

- **WHEN** 启用的 view_image 或显式配置的 webfetch digest model 不在数据库目录中
- **THEN** Agent 在业务就绪前拒绝启动并指出未知模型引用

#### Scenario: seed 不依赖模型目录

- **WHEN** 管理员在模型表为空时执行 `blowball-api seed`
- **THEN** 用户创建流程不被模型目录启动校验阻塞；若配置含已删除模型字段仍按迁移规则失败

### Requirement: 模型列表公开模型 ID 与展示名

`GET /api/v1/models` SHALL 继续经 JWT 鉴权并返回 `models`、`default` 和 `default_reasoning_effort`，条目 SHALL 包含 `name`、`display`、`max_context_tokens`、`max_completion_tokens`、`thinking`、`vision`，且不得包含其他目录运维字段。`name` SHALL 作为前端选择值及后续请求 `model`，`display` SHALL 作为用户可读 label；`default` SHALL 返回默认条目的 `name`，不得返回 `display`。`length_continue`、title_model、sort_order 和其他运维字段 SHALL NOT 出现在响应中。响应 SHALL 是进程启动快照的同步回显，不请求网关，也不因用户 token 不同而变化。

#### Scenario: 从数据库快照列出目录

- **WHEN** 已认证用户请求 `/api/v1/models`
- **THEN** 响应字段和顺序对应当前进程启动快照，默认模型 ID 和 effort 与解析器一致，续写、排序和标题设置不外泄

#### Scenario: 列表分别返回模型 ID 和展示名

- **WHEN** 默认目录条目为 `name = glm-5.3`、`display = GLM 5.3`，已认证用户请求 `/models`
- **THEN** 对应条目返回 `name: glm-5.3` 和 `display: GLM 5.3`，顶层 `default` 为 `glm-5.3`，前端可展示 `GLM 5.3` 并提交 `glm-5.3`

#### Scenario: 列表不访问外部模型服务

- **WHEN** 任一用户请求 `/models`
- **THEN** 系统不调用网关 `/v1/models`，不读取用户 token，也不实时查询数据库或 Redis

### Requirement: Public per-model reasoning effort options

`GET /api/v1/models` SHALL expose each model's supported reasoning effort values and effective model default. A non-thinking model SHALL expose an empty supported set and a `null` effective default; existing model identity, authentication, snapshot, and secret-exclusion behavior SHALL remain unchanged.

#### Scenario: List per-model effort choices

- **WHEN** an authenticated user requests `/api/v1/models`
- **THEN** each thinking model includes its supported values and effective default, while non-thinking models include an empty set and `null`

#### Scenario: Public effort metadata remains a startup snapshot

- **WHEN** model-catalog tables change after API startup
- **THEN** `/api/v1/models` continues returning the current process snapshot until restart, without exposing connection credentials

### Requirement: 模型变更采用重启生效和 fail-closed

模型表维护 SHALL 仅通过 migration/SQL 完成，本能力 SHALL NOT 新增模型管理 CRUD API 或热更新接口。模型变更后，运维 SHALL 重启所有 API/Agent 副本以取得一致新快照；Scheduler 无需仅因模型变更重启。模型 `name` 删除或改名 SHALL NOT 改写既有任务、occurrence、消息或 usage，也 SHALL NOT 使引用旧模型 ID 的请求或任务静默回退默认模型；重启后的显式请求/校验/执行 SHALL 以现有 `INVALID_MODEL` 或 scheduled 错误通道失败。仅修改 `display` 时，既有 `name` 引用 SHALL 保持有效，展示名 SHALL NOT 被复制到任务、occurrence、消息或 usage。

#### Scenario: 删除模型后旧任务显式失败

- **WHEN** 某定时任务仍引用已从数据库删除的模型 ID，API/Agent 均已重启
- **THEN** 新任务校验或既有 occurrence 执行显式报告模型无效，不改写历史模型，不自动选择默认模型

#### Scenario: 只修改展示名不影响既有引用

- **WHEN** 管理员把 `name = glm-5.3` 的 `display` 从 `GLM 5.3` 改为其他非空展示名并重启 API/Agent，条目 `name` 保持不变
- **THEN** `/models` 使用新展示名，既有任务和历史记录中的 `glm-5.3` 继续有效，不发生 `INVALID_MODEL`、历史改写或默认模型回退

#### Scenario: 滚动重启期间不伪造强一致

- **WHEN** 模型表已改变但只有部分 API/Agent 副本完成重启
- **THEN** 未重启副本继续使用旧快照，新副本使用新快照，Redis 的外部写不强制旧副本热更新；部署流程要求完成全部副本重启

#### Scenario: 不存在模型管理 HTTP API

- **WHEN** 客户端尝试通过未定义的模型管理写路由修改目录
- **THEN** 没有可用管理端点，目录只能由有权限的运维通过数据库 migration/SQL 改变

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
