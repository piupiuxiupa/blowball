## Context

模型目录已经由 MySQL `model_catalog_entries`/`model_catalog_settings` 权威存储。API 与 Agent 在启动时通过同一个只读事务加载并校验 `modelcatalog.Snapshot`，随后把不含凭据的 JSON 覆盖发布到 Redis，并在进程内保持该快照直到重启。

Agent 当前只构造一个使用全局 `openai.base_url/api_key` 的 `OpenAIClient`，再由 `ClientResolver` 包装。`ClientResolver.StreamChat` 根据 ctx 中的用户 ID 查询 `user_llm_credentials`：存在用户 token 时复制全局 `OpenAIConfig` 并仅替换 `APIKey`，否则复用全局 fallback client。主对话、动态子 Agent、标题、compaction、vision、webfetch 和 scheduled turn 都共享这个 resolver。

现有规格还有两个必须同步修改的约束：所有目录模型共享全局 URL/key，以及所有用户可归属 LLM 调用统一使用用户 token。本次变更只增加连接选择，不改变模型 ID、display、effort、配额、续写或 HTTP 模型列表契约。

## Goals / Non-Goals

**Goals:**

- 每个目录模型可以配置自己的 `base_url + api_key`，未配置时字节级保留现有客户端选择语义。
- URL 和 key 必须成对出现；专属连接作为整体覆盖，不与用户 token 或全局 key 交叉组合。
- 专属连接优先于用户 token；命中时无需查询用户 token，无关的 token 存储故障不影响该调用。
- 以实际 `LLMRequest.Model` 为唯一路由键，让所有共享 `ClientResolver` 的调用自动遵循同一规则。
- 连接信息只存在 MySQL 和进程内运行时结构中；key 不进入 Redis、任何 API 响应、日志、raw capture、turn 配置或任务快照，base URL 也不进入 Redis 模型快照和 `/models`。
- 通过加法 migration 部署，既有模型行自动保持全局连接，旧二进制可继续读取新增列存在的表。

**Non-Goals:**

- 不新增模型管理 CRUD、热更新、连接健康检查或运行时数据库/Redis 回读。
- 不改变 `/api/v1/models`、消息请求、OpenAPI 或前端生成契约。
- 不把模型连接加入 `modelselect.Selection`、`agent.ModelOverride`、`agent.LLMRequest` 或 scheduled occurrence snapshot。
- 不为不在 `model_catalog_entries` 中的独立 `title_model` 单独保存连接；它继续使用普通全局/用户 token 规则。
- 不引入新的加密/KMS、Secret 管理服务或外部依赖；模型 key 与现有用户 token 一样由受控 MySQL 明文保存。
- 不改变全局 `openai.base_url` 的 URL 校验和 SDK 处理规则，也不新增模型级超时、重试或代理配置。

## Decisions

### 1. 在现有目录条目上增加成对连接字段

新增顺序 migration（当前预计 `037_model_catalog_entry_connections.sql`），为 `model_catalog_entries` 增加：

- `base_url VARCHAR(2048) NOT NULL DEFAULT ''`
- `api_key VARCHAR(512) NOT NULL DEFAULT ''`

两列不建立索引，既有行自动得到空串。MySQL loader 在同一个 repeatable-read 只读事务中读取并映射它们；`modelcatalog.Entry` 增加对应的 `BaseURL`/`APIKey` 字段，二者使用 `json:"-"`。

`NewSnapshot` 对两个值去首尾空白并保存规范化结果：两者都为空是未配置，两者都非空是完整专属连接，只填一个（包括纯空白）返回带条目索引和模型名的 `ErrInvalidSnapshot`。错误不得包含任一字段的值。

**备选方案：**新建 Agent-only 连接表可以避免 API 进程读取 key，但会增加第二份启动读取、跨表一致性和更多装配状态；当前 API/Agent 已共享同一 MySQL 权限，且 API 不装配 LLM client，因此本期采用同表同事务的最小方案。

### 2. Redis 与公开模型 DTO 不包含连接字段

`PublishModelCatalog` 继续直接 `json.Marshal(snapshot)`；`Entry.BaseURL` 和 `Entry.APIKey` 的 `json:"-"` 保证 Redis JSON 形态保持现状。进程内 Snapshot 仍保留连接字段供 Agent 使用，不存在从 Redis 读回秘密的路径。

`ModelListHandler` 已使用独立的 `modelEntry` DTO，因此无需增加生产代码分支；用包含敏感哨兵值的测试证明 `/models` 不返回 URL/key。OpenAPI 不变。

**备选方案：**为 Snapshot 编写自定义 MarshalJSON 或单独维护公开 Entry 类型也能隔离字段，但会产生重复结构或手工字段清单；两个 `json:"-"` 更小且直接。

### 3. 在 ClientResolver 内按 req.Model 集中解析

`NewClientResolver` 显式接收启动 `modelcatalog.Snapshot`，构造只含完整专属连接的 `map[string]modelcatalog.Entry`（或等价的窄连接结构），键只使用 `Entry.Name`。`StreamChat` 调用 `resolve(ctx, req.Model)`。

解析顺序固定为：

1. 若 `req.Model` 命中专属连接，复制全局 `OpenAIConfig`，同时替换 `BaseURL` 和 `APIKey`，通过现有 client factory 和 raw-capture sink 构造客户端并立即返回；不得查询用户 token。
2. 未命中时执行现有逻辑：无 token store/用户 ID/token 时复用全局 fallback client；存在用户 token 时只替换 key，URL 仍为全局值。
3. 普通模型的 token 读取错误继续显式失败；专属模型不经过该读取，因此与其无关。

现有 `newUserClient` factory 的语义扩展为通用 `newClient`，`SetClientFactory` 继续供测试观察最终配置。专属客户端也按调用构造，与当前用户客户端一致；`OpenAIClient` 是无业务状态的配置壳，无需新增缓存、失效或热更新机制。复制全局配置会自然保留 `stream_idle_timeout`，raw sink 也保持不变。

**备选方案：**把 URL/key 随 Selection → ModelOverride → LLMRequest 传递会把秘密扩散到 turn 和辅助调用，且增加持久化/日志误暴露面；另包一层 model resolver 又会形成两套用户凭据优先级。集中在现有 ClientResolver 是单一且完整的截点。

### 4. 辅助调用按自己的实际模型名命中

不为每个调用点添加连接参数。根 Agent 和子 Agent 因 turn 内模型一致而使用同一专属连接；标题、compaction、vision、webfetch、scheduled 和格式修正等调用分别按自己的 `LLMRequest.Model` 查找。

当 `title_model` 等于某目录条目的 `name` 时，它自然命中该条目的连接；当它是目录外独立模型 ID 时，不命中映射，继续使用普通规则。该边界写入运行手册和测试，避免误以为目录外标题模型也能配置专属连接。

### 5. 失败不跨连接回退

专属模型客户端沿用现有 round retry 和错误通道，但每次尝试都固定使用同一模型连接。认证失败、连接失败或模型权限错误不得触发用户 token、全局 URL/key 或其他模型连接的重试。

启动日志仍只记录条目数和非秘密默认项；半配置错误只指出模型名及缺失维度。raw capture 继续记录请求参数、响应和网关错误，不记录 `OpenAIConfig`、Authorization header 或 key。

## Risks / Trade-offs

- **只覆盖 URL 或 key 会把现有网关凭据发送给不同服务** → 强制成对配置，命中后同时覆盖并短路用户 token；测试所有半配置和优先级组合。
- **新增导出字段被 Snapshot JSON 自动带入 Redis** → 两个字段均标记 `json:"-"`，用敏感哨兵检查完整 Redis payload，而不仅是检查 key 字段名。
- **不同调用点绕过统一规则** → 连接选择只存在于共享 ClientResolver；通过实际模型名的单元/集成测试覆盖主对话和辅助调用，不在工具内另建 OpenAI client。
- **display 或目录外 title_model 被错误当成连接键** → 映射只由 `Entry.Name` 构造，并分别测试 display 不命中、目录内 title 命中和目录外 title 回退。
- **专属模型被无关的用户 token 存储故障阻塞** → 在 token 查询之前返回专属客户端，并用会报错的 fake token store 验证调用不发生。
- **滚动重启期间不同副本连接不同** → 延续现有固定快照语义，要求所有 API/Agent 协调重启；不伪造热更新或强一致。
- **MySQL 明文 key 随备份/SQL 运维扩散** → 不增加 Redis/HTTP/日志副本，限制表、备份和运维 SQL 的访问；示例只使用占位值。加密或 KMS 留作独立能力。
- **共享 loader 使 API 进程也能读取模型 key** → API 不构造客户端、不公开字段，且现有数据库权限已能读取同表；若未来需要进程级秘密隔离，应另行设计 Agent-only 连接读取，不在本期隐式增加半套隔离。

## Migration Plan

1. 备份相关目录行，并确认计划写入的每个模型要么两列为空，要么两列都有有效值。
2. 既有数据库手工执行新增 migration；fresh Docker volume 仍由 initdb 顺序执行。加法列不影响旧二进制的显式字段查询。
3. 使用受控 SQL 为需要的模型同时设置 URL/key，其他模型保持空串；示例不得包含真实凭据。
4. 协调重启全部 API/Agent 副本。任一半配置都会在监听前失败，且不会发布新 Redis 快照；Scheduler 无需因此重启。
5. 验证启动日志、Redis JSON 和 `/models` 不含连接秘密，再分别请求专属模型与普通模型，确认 Host/URL 和 Authorization 符合优先级矩阵。

回滚代码时可直接恢复原 API/Agent 二进制并协调重启，保留新增列，不执行破坏性 down migration。只回滚配置时，把目标条目的两列恢复为空串或先前的完整值并重启；不得留下半配置作为故障降级手段。

## Open Questions

无。成对配置、专属连接优先于用户 token、Redis/API 保密以及目录外 `title_model` 的边界均已确定。
