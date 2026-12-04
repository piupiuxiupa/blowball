## MODIFIED Requirements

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
