## Context

当前 `openai.models` 是强制 YAML 列表，API 与 Agent 各保存一份并依赖运维保持一致。API 使用它提供 `/api/v1/models` 和 scheduled-task 保存校验，Agent 使用它解析普通/scheduled turn，并把结果注入根 Agent 与动态子 Agent。标题模型、默认 effort、compaction、图片理解和 webfetch 摘要也从同一配置派生。

`boot.LoadConfig` 在 MySQL/Redis 连接之前完成，且被 `blowball-api seed` 复用；因此数据库模型校验不能继续伪装成 YAML parse。`boot.Setup` 已为 API/Agent 建立相同的 MySQL/Redis 数据平面，适合在连接完成后生成统一启动快照。

本变更不改变 OpenAI-compatible 网关连接、per-user token、请求模型/effort 双轴、wire 家族或定时任务 occurrence 的历史模型记录。

目录还需要把用户可读展示名与网关模型 ID 分离：例如前端展示 `GLM 5.3`，实际请求供应商使用 `glm-5.3`。现有 `name` 已贯穿请求、任务、历史记录和 wire，因此直接复用为稳定模型 ID，新增 `display` 作为展示元数据，不引入第二套运行时标识。

## Goals / Non-Goals

**Goals:**

- 以 MySQL 作为模型目录、默认模型、默认 effort 和标题模型的唯一权威来源。
- 以 `name` 作为唯一稳定模型 ID、客户端选择值和供应商请求值，以非空 `display` 作为独立用户展示名；后者不参与解析、持久化引用或 wire。
- API/Agent 启动时一致读取、完整校验，并在服务就绪前生成不可变进程快照。
- 每次启动将同一完整快照覆盖写入单个 Redis key，无 TTL；运行请求不读 Redis/MySQL。
- 保持 `/models` 默认项、turn 模型选择、vision 门禁、续写和 reasoning wire 语义不变；`/models` 条目新增 `display`，仅作展示。
- 消除 API/Agent 双份模型 YAML，同时保留 `any_output_schema` 等真实共享配置契约。
- 提供适合 SQL 维护和现有手动 migration 约定的明确上线/回滚路径。

**Non-Goals:**

- 不新增模型管理 CRUD API、管理员角色、审计界面或前端管理页。
- 不引入单独的数据库自增 ID，不把现有 `name` 改名，也不支持用 `display` 选择模型或按展示名做兼容别名。
- 不监听 MySQL/Redis/Nacos 变化，不提供热更新、Pub/Sub 或轮询刷新。
- 不把 `api_key`、`base_url`、per-user token 或 MCP 凭据放入模型快照/Redis。
- 不改变 Scheduler 的表所有权或让它直接加载模型目录。
- 不为已删除模型提供默认模型静默回退，不重写历史任务/消息/usage。
- 不实现多副本强一致滚动切换或 catalog revision 协商协议。

## Decisions

### D1：使用两张规范化 MySQL 表，设置与条目分离

新增 `model_catalog_entries`：一行一个模型，至少包含：

- `name`：主键，非空且全局唯一；同时是客户端 `model` 选择值、内部持久化引用和发往供应商的网关模型 ID（如 `glm-5.3`）；
- `display`：非空且非纯空白的用户可读展示名（如 `GLM 5.3`）；仅用于展示，不要求唯一，不参与查找、排序、默认项或请求匹配；
- `max_context_tokens`、`max_completion_tokens`：正整数；
- `thinking`、`vision`：非空布尔值，vision 由 SQL default false 支持；
- `length_continue_expand_step`、`length_continue_max_retries`：非负整数，二者全零表示禁用；任一非零表示启用并沿用现有兄弟字段默认值；
- `sort_order`：稳定用户展示顺序，查询按 `sort_order, name` 排序，模型 ID 作为唯一决胜条件，而不是按 `display` 排序。

新增 `model_catalog_settings`：以固定单行主键保存 `default_model`、`default_reasoning_effort`、`title_model`。设置行缺失等价于三个字段为空；目录表不能为空。

保留现有缺省语义：default_model 为空取排序后的第一条，default_reasoning_effort 为空归一化为 `none`，title_model 为空取最终默认模型的 `name`。default_model 引用目录条目的 `name`；title_model 仍是网关模型 ID，不要求出现在可选目录中，也不能使用某个条目的 `display` 代替。

备选“把默认设置重复放在每个模型行”会产生多行真值冲突；备选“所有配置塞进一个 JSON 行”会削弱 SQL 校验和逐模型维护能力，均不采用。

### D2：用角色无关的 Snapshot 类型替代 OpenAIConfig 内的模型状态

引入与 YAML 解耦的模型快照值对象，包含有序 entries、解析后的 default model/default effort/title model。每个 entry 同时携带 `name` 和 `display`；可复用现有 entry/length-continuation 的数值语义，但 `OpenAIConfig` 不再携带 Models、DefaultModel、DefaultReasoningEffort、TitleModel。

`modelselect.Config` 从 Snapshot 与共享 `any_output_schema` 构造，而不是从 `*config.Config` 读取目录。API 的 model-list handler、scheduled handler 和 Agent wiring 都接收同一快照值；标题、compaction、vision、webfetch 不再通过 `OpenAIConfig.Models` 查目录。

`display` 只留在目录快照和 `/models` 响应的展示路径。resolver 仍按 `name` 查找，Selection、turn 级 ModelOverride 和 LLMRequest 只携带 `name`，因此无需在 Agent 层增加展示名到模型 ID 的二次映射，也不可能把 `display` 发往供应商。

快照中的 slices/maps 在构造后不再修改，wiring 时按值或只读引用传递。请求路径只持有解析器及已解析的 sidecar entry，不暴露可热替换的 provider。

### D3：启动时在一致数据库快照中读取，再验证再发布

`boot.Setup` 在 MySQL 和 Redis 连接成功后、业务 Wire 前执行模型加载：

1. 在一个 MySQL 只读事务中读取 settings 与 entries，使两次查询看到同一数据库快照。
2. 构造并完整校验 Snapshot，应用缺省值和稳定排序。
3. 结合当前 role 的 YAML 校验 `any_output_schema`、Agent 实际 output_schema，以及 view_image/webfetch 的目录引用。
4. 将全部 entries 和默认项编码为一个 JSON 文档，以 `SET model_catalog:snapshot <payload>` 覆盖写 Redis，expiration 为 0（无 TTL）。
5. Redis 发布成功后，把同一已验证 Snapshot 保存到 `boot.Runtime`，再允许服务继续装配/监听。

任一数据库读取、数据校验、JSON 编码或 Redis SET 失败都使启动失败。不能使用 SETNX、先启动后补写或仅 WARN 降级，也不从旧 Redis 值恢复启动。

内存 Snapshot 直接使用已验证的本地值，不在发布后再读回 Redis，避免把并发外部写引入本进程。

### D4：一个 Redis JSON key 承载原子配置代际

`model_catalog:snapshot` 包含完整目录、default model、default effort 和 title model，包括内部使用的 length-continuation 字段。不得把 entries 与 settings 拆成多个独立 key，否则启动发布可能暴露混合状态。

Redis 仍是快照/缓存而非权威存储；JSON 不含凭据。无 TTL 不等于不可驱逐，但 key 被驱逐或外部修改不会影响已运行进程，下次启动会由 MySQL 重新覆盖。

API/Agent 多副本在相同数据库状态下会覆盖写入等价内容。若管理员在滚动重启中修改数据库，Redis 是最后启动者发布的快照，而各进程内存仍保持各自启动时的值；这是明确的运维窗口，不增加分布式锁。

### D5：请求路径只读进程内固定快照

普通消息和 scheduled runtime 继续在每个 turn 开头使用 `modelselect.Resolve`，但 resolver 的 Catalog/Default/DefaultEffort 来自 Runtime Snapshot。已入队消息保存的是请求模型/effort 语义，实际执行仍由执行进程启动快照校验。

运行期间：

- UPDATE/INSERT/DELETE 模型表不改变当前进程；
- 修改或删除 Redis key 不改变当前进程；
- 不设置定时器、watch 或 cache-miss 数据库 fallback；
- 只有进程重启并重新完成 D3 才使用新值。

该方案比“每次解析读 Redis”多一个进程内副本，但能严格满足不热更新，并消除 Redis 延迟、驱逐和外部写对请求路径的影响。

### D6：所有模型消费者统一改接 Snapshot

- API `GET /api/v1/models`：从 Snapshot 生成响应，条目新增 `display` 作为 label，保留 `name` 作为选择值，`default` 仍返回 `name`；继续隐藏 length_continue、title_model 和 sort_order，不请求网关。
- API scheduled-task control validation：从同一 Snapshot 解析模型/effort；默认模型展示也来自 Snapshot。
- Agent 普通消息和 scheduled execution：同一 Snapshot 驱动 turn 级 ModelOverride。
- TitleService：使用 Snapshot 的 title model；API 的 nil-LLM manual-title 路径不需要网关调用。
- CompactionService：默认 summary model 和 fallback context window 来自 Snapshot；turn 已解析模型仍优先。
- VisionClient 与 WebfetchPromptClient：从 Snapshot 解析配置所引用的 entry，不再读取 OpenAIConfig.Models。
- Scheduler：仍通过 main-service control RPC 校验任务，不新增数据库模型依赖。

per-user ClientResolver 仍只决定凭证，base_url 仍来自 Agent 配置；模型 Snapshot 是部署全局状态，与 token 无关。

### D7：配置残留拒绝与启动后交叉校验分离

`config.Parse` 继续负责严格 YAML/Nacos schema。对 `openai.models`、`default_model`、`default_reasoning_effort`、`title_model` 的残留，在 typed decode 前识别并返回指向 `model_catalog_entries` / `model_catalog_settings` 的迁移错误，不提供 fallback。

以下校验必须在 Snapshot 可用后执行，而不是继续在 `config.Parse` 中执行：

- default model 是否存在、default effort 是否合法；
- `openai.any_output_schema=true` 与非 none 默认 effort 的冲突；
- Agent 实际 output_schema 与非 none 默认 effort 的冲突；
- 启用的 view_image model 和显式 webfetch digest model 是否存在于目录；
- 未显式指定 sidecar model 时的默认条目解析。

`any_output_schema` 与 Agent 实际 schema 是否一致的纯 YAML 校验仍可留在 config load。`blowball-api seed` 只调用 `LoadConfig`，因此可处理用户，不要求模型表已初始化；旧模型键残留仍会按迁移规则拒绝。

### D8：模型 ID 移除及滚动重启采用显式 fail-closed

模型的 `name` 从表中删除或改名后，不会改写已存任务的 model 字符串或 occurrence snapshot。全部相关服务重启后：

- `/models` 不再返回该模型 ID；
- 新请求显式选择它仍返回 `INVALID_MODEL`；
- 更新仍引用它的任务时校验失败，直到选择有效模型 ID；
- 已物化任务执行若解析到不存在的模型 ID，按现有 scheduled 错误通道失败，不自动改用默认模型。

仅修改 `display` 不属于模型改名：`name` 不变，既有任务、occurrence、消息和 usage 引用继续有效，重启后只改变 `/models` 的展示标签。`display` 不能用于恢复已删除的 `name`，也不写入这些历史记录。

旧进程在重启前继续使用自己的旧 Snapshot。部署文档必须要求模型变更后协调重启所有 API/Agent 副本；Scheduler 无需仅因此重启。

### D9：公开模型 API 仅新增展示字段并保持内部保密边界

`/api/v1/models` 仅在条目层面新增 `display`；顶层 `models`/`default`/`default_reasoning_effort`、条目顺序、默认模型 ID 和默认值语义保持不变。前端展示 `display`，提交 `name`；后端不把 `display` 当作请求别名。Redis JSON 和启动日志可记录模型 ID、展示名、配额和条目数，但不得包含 API key、用户 token 或 DSN；配置错误继续按现有 redaction 约定处理。

## Risks / Trade-offs

- [运维修改数据库后忘记重启，行为看起来像“未保存”] → 启动日志输出条目数、默认模型和快照校验结果；runbook 明确要求重启全部 API/Agent，不提供隐式轮询。
- [滚动重启期间 API 列表、任务校验和 Agent 执行可能暂时不同] → 记录为已知运维窗口并协调重启；fail-closed 返回 INVALID_MODEL，不静默默认回退。
- [前端误把 `display` 当作 `model` 提交，或后端误把展示名发往供应商] → OpenAPI 和生成类型明确 `display`=label、`name`=value；resolver 只按 `name` 查找，并用端到端 wire 测试锁定 `glm-5.3` 而非 `GLM 5.3`。
- [fresh install 或迁移遗漏导致空表，服务无法启动] → 提供可直接编辑的示例 SQL 和上线检查清单；空目录在监听前明确失败，不从旧 YAML/Redis 偷跑。
- [设置与条目分两次 SQL 读取可能看到不同代际] → 使用单只读事务的一致快照，并在发布前完整校验。
- [Redis 最后写入者可能与某些旧进程内存不同] → 内存不读回 Redis，Redis 只作启动发布；文档不把它当作多副本协调协议。
- [模型表字段与 Go 配置类型残留耦合，导致旧 YAML 被暗中接受] → 使用独立 Snapshot 和显式残留检查；集成测试同时覆盖本地文件与 Nacos 内容。
- [sidecar 或 output_schema 校验搬家遗漏，到运行时才失败] → 建立统一启动验证入口，测试每个 Agent-only/API-shared 交叉条件。
- [title_model 不在可选目录是现有合法用法] → 保留该规则，只校验非空/缺省语义，不错误要求 title_model 必须属于目录。
- [测试 fixture 大量直接构造 OpenAIConfig.Models] → 提供集中的 Snapshot 测试构造器，逐层替换而不在 resolver 中保留配置 fallback。

## Migration Plan

1. 新增下一个可用序号的 migration，创建目录表和单行设置表；与其他并行变更合入时调整序号，避免重复。
2. 在部署 SQL 中按现有 YAML 顺序插入所有 entries，保留 `name` 作为网关模型 ID，并为每条目显式填写非空 `display`（旧 YAML 无法自动推导用户展示名）；同时保留 thinking、vision、输出/上下文配额及续写参数，写入 default_model、default_reasoning_effort、title_model。示例 SQL 仅作模板，不自动猜测生产值。
3. 先应用 migration 并核对 SQL 数据，再部署移除旧模型字段的 API/Agent 配置和新二进制。旧二进制不能与删除模型字段后的配置搭配。
4. 协调重启所有 API/Agent 副本。每个进程启动日志应显示快照加载成功；检查 Redis key 内容更新且 TTL 为 -1。
5. 验证 `/models` 同时返回 `name = glm-5.3` 与 `display = GLM 5.3`、前端展示后者并提交前者、供应商 wire 只收到前者；再验证无参数 turn、显式模型/effort、vision、续写、标题、compaction、webfetch、定时任务保存与执行，以及表/Redis 改动在重启前不生效。
6. 回滚时恢复旧二进制和旧 YAML/Nacos 模型字段。保留新表和 Redis key，不执行破坏性 down migration；旧版本不会读取它们。
7. fresh 环境必须先执行示例/实际模型 SQL 再启动；空目录拒绝启动是预期行为。

## Open Questions

无。全部模型字段入库、SQL 维护、Redis 无 TTL 覆盖快照、进程内固定读源和无热更新已在探索阶段确定。
