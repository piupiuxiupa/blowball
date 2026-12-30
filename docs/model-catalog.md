# 数据库模型目录运行手册

MySQL 是模型目录、默认模型、默认 reasoning effort、逐模型支持的 effort 与模型级默认、标题模型、可选逐模型连接和逐模型协议覆盖的唯一权威来源。API 与 Agent 不再从本地 YAML 或 Nacos 读取这些值，也没有模型管理 CRUD 或热更新 HTTP API。

## 启动不变量

每个 API/Agent 进程在业务装配和监听前依次执行：

1. 在同一个 MySQL `REPEATABLE READ`、只读事务中读取 `model_catalog_settings`、`model_catalog_entries` 与 `model_catalog_entry_efforts`，条目按 `sort_order, name` 排序。
2. 完整校验目录、设置、逐模型连接成对完整性、协议枚举和逐模型 effort 配置（支持集合、模型级默认与有效默认），应用缺省值与空白清理。
3. 结合当前角色的 YAML 校验 `openai.any_output_schema`、Agent 实际 `output_schema`、启用的 `tools.xizhi.view_image.model` 和显式 `tools.webfetch.digest.model`。
4. 将同一份不含连接字段的公开元数据 JSON 用 `SET model_catalog:snapshot <json>` 覆盖写入 Redis，expiration 为 0。
5. 只有 Redis 发布成功后，才把本地已验证快照赋给进程 Runtime。

任一阶段失败都阻止该进程就绪。不会从旧 YAML、Nacos、旧 Redis 或隐式合成目录降级，也不会在发布后再读回 Redis。

## 初始部署 / fresh install 与既有库升级

全新空库使用后端对应的 one-shot bootstrap 快照（完整 schema，已包含 033/037/039/044 及所有其他表/索引）：

```bash
# MySQL 8.0 空库
mysql -h 127.0.0.1 -u root -p blowball < migrations/bootstrap/mysql.sql
# PostgreSQL 17 空库
psql -h 127.0.0.1 -U postgres -d blowball -v ON_ERROR_STOP=1 -f migrations/bootstrap/postgres.sql
```

既有数据库**不要**执行 bootstrap 文件，继续按编号增量迁移手动应用；Docker initdb 只在全新 volume 上运行顶层 migration。尚未包含模型目录的 MySQL 旧库依次应用 033、037、039、044；已包含模型目录的库只应用 044：

```bash
mysql -h 127.0.0.1 -u root -p blowball < migrations/mysql/033_model_catalog.sql
mysql -h 127.0.0.1 -u root -p blowball < migrations/mysql/037_model_catalog_entry_connections.sql
mysql -h 127.0.0.1 -u root -p blowball < migrations/mysql/039_model_catalog_entry_protocol.sql
mysql -h 127.0.0.1 -u root -p blowball < migrations/mysql/044_model_catalog_entry_efforts.sql
# PostgreSQL 已有库按同编号应用新迁移（040 基线已包含 033/037/039）
psql -h 127.0.0.1 -U postgres -d blowball -v ON_ERROR_STOP=1 -f migrations/postgres/044_model_catalog_entry_efforts.sql
```

037、039 和 044 都是加法变更：既有条目的 `base_url`/`api_key`/`protocol` 自动为 `''`，继续沿用原全局连接和 Chat Completions 行为。044 为既有 `thinking: true` 条目回填旧的完整支持集合（`none/low/medium/high/xhigh/max`），`thinking: false` 条目没有 effort 行和模型级默认。旧二进制使用显式列查询，因此回滚旧代码时可以保留这些新增列和表。

然后编辑并执行 [`model-catalog.example.sql`](model-catalog.example.sql)，或用等价的部署 SQL。示例保留原 example 中的 `gpt-5`、`glm-4.7`、默认 `none`、标题 `gpt-4o-mini`、`gpt-5` 续写参数和完整的支持 effort 行；它们不是生产环境自动探测结果。

```bash
mysql -h 127.0.0.1 -u root -p blowball < docs/model-catalog.example.sql
# PostgreSQL 等价示例（布尔值为 TRUE/FALSE、无反引号）
psql -h 127.0.0.1 -U postgres -d blowball -v ON_ERROR_STOP=1 -f docs/model-catalog.example.postgres.sql
```

示例故意使用 **INSERT-only**：重名会报错，不会通过 UPSERT 覆盖已有生产行。执行前逐项替换模型名、配额、能力、顺序和默认项。`model_catalog_entries` 为空时 API/Agent 拒绝启动，这是预期行为。`blowball-api seed` 只加载配置，不要求模型表非空，因此可先创建用户，再准备目录。

### 字段与校验

`model_catalog_entries`：

| 字段 | 规则 |
| --- | --- |
| `name` | 非空、全局唯一的主键和稳定模型 ID；客户端提交及发往网关都使用该值，如 `glm-5.3` |
| `display` | 非空且非纯空白的用户展示名，如 `GLM 5.3`；可重复，不参与查找、排序、默认项或连接匹配，也不是请求别名 |
| `base_url` | 可选模型专属 OpenAI-compatible 地址，`VARCHAR(2048)`；与 `api_key` 必须成对为空或非空 |
| `api_key` | 可选模型专属 key，`VARCHAR(512)`；与 `base_url` 必须成对为空或非空，属于明文秘密 |
| `protocol` | 可选协议覆盖，去首尾空白后仅允许 `chat_completions` 或 `responses`；空串表示继承 Agent 的 `openai.protocol` |
| `max_context_tokens` | 正整数 |
| `max_completion_tokens` | 正整数；Chat thinking 条目使用 `max_completion_tokens`、非 thinking 条目使用 `max_tokens`；Responses 条目统一映射为 `max_output_tokens` |
| `thinking` | 必填布尔值，决定 reasoning 能力和 wire 家族 |
| `default_reasoning_effort` | 可选模型级默认 effort，空串表示继承部署默认；仅 `thinking: true` 条目可设置，且必须属于该模型支持集合 |
| `vision` | 布尔值，SQL 默认 `false`；控制图片附件门禁 |
| `length_continue_expand_step` | 非负整数 |
| `length_continue_max_retries` | 非负整数 |
| `sort_order` | 整数；按 `sort_order, name` 稳定排序 |

两个续写字段全零表示禁用；任一非零即启用，零值兄弟字段在快照构造时分别补为 `8192` 和 `3`。负值拒绝启动。

`model_catalog_entry_efforts`（044）：

| 字段 | 规则 |
| --- | --- |
| `model_name` | 引用 `model_catalog_entries.name`，条目删除时级联删除 |
| `effort` | `none`、`low`、`medium`、`high`、`xhigh`、`max` 之一；主键 `(model_name, effort)` 拒绝重复对 |

- 每个 `thinking: true` 条目必须至少有一行支持集合，可以是上述封闭集合的非空子集；`thinking: false` 条目不得有 effort 行，也不得声明 `default_reasoning_effort`。
- 支持集合按 `none, low, medium, high, xhigh, max` 规范顺序进入快照和 `/api/v1/models`。
- thinking 模型的有效默认 effort 按“模型级默认 > 部署级默认”解析；未配置模型级默认时部署级默认必须属于该模型支持集合，否则 API/Agent 启动失败并指出该模型，不静默改用 `none`。非 thinking 模型没有有效默认值（公开为 `null`）。
- 部署升级到 044 后，运维应先把实际支持集合收窄，并为不能使用部署默认的模型设置模型级默认，再协调重启 API/Agent。

### 模型协议选择

Agent 配置的 `openai.protocol` 是全局缺省，允许 `chat_completions` 和 `responses`；未配置、空串或纯空白均为 `chat_completions`，因此旧部署无需修改。该字段仅属于 Agent，API 配置携带它会被拒绝。目录条目的非空 `protocol` 优先于全局缺省；目录外 `title_model` 等调用使用全局缺省。协议与连接选择相互独立：Responses 模型可以使用全局连接、用户 token 或完整专属连接，失败不会自动改发 Chat Completions、其他连接或默认模型。

协议是启动快照中的运维元数据，不进入 Redis 公开快照或 `/api/v1/models`。非法条目协议会阻止 API/Agent 就绪且不发布新 Redis 快照；非法全局协议在 Agent 配置加载时失败。修改条目协议或全局缺省后，必须重启全部 API/Agent 副本；Nacos/SQL 都不会触发现有进程热更新。

Responses 回放使用 Blowball 自身的历史消息：assistant 工具调用与 `role=tool` 结果分别重建为 `function_call` 和 `function_call_output`，不使用 `previous_response_id` 或供应商 conversation 状态。当前目标网关上的 `deepseek-v4.1-flash-oai` 已于 2026-12-10 通过本变更的 opt-in 契约验证（流式正文/reasoning、普通函数调用及无状态工具结果回放）；这不构成对其他供应商的通用保证。首版不保存或回放 encrypted reasoning item，也不会把内部 `ReasoningContent` 伪造成原生 reasoning item。要求完整原生 reasoning/encrypted content 回放的供应商或组织策略不在本版本兼容范围内，应显式报错，而不是丢弃工具历史或静默切换协议。

### 模型专属连接与凭据优先级

`base_url` 和 `api_key` 在启动快照构造时去首尾空白。两者均为空表示普通模型；两者均非空表示完整专属连接；只填一个（含另一个为纯空白）会使 API/Agent 在监听前失败，不发布新 Redis 快照，也不会由全局或用户凭据补全。校验错误只指出模型名和缺失字段，不包含 URL/key 的值。

| 实际请求的模型 | URL | Key | 用户 token |
| --- | --- | --- | --- |
| 配置了完整专属连接 | 条目 `base_url` | 条目 `api_key` | 不读取、不使用 |
| 未配置专属连接 | 全局 `openai.base_url` | 用户 token；未配置则全局 `openai.api_key` | 保持现有规则 |

Agent 的共享 `ClientResolver` 按每次调用的实际 `LLMRequest.Model`（只匹配条目 `name`，不匹配 `display`）选择连接。根 Agent、动态子 Agent、标题、compaction、vision、webfetch、scheduled turn 和共享客户端的格式修正都遵循同一规则；辅助调用按各自模型名独立命中，不交叉继承其他模型的连接。专属连接的认证、权限、连接失败及既有 transient retry 均留在同一连接上，不回退用户 token、全局 URL/key 或其他模型。

`title_model` 等于某目录条目的 `name` 时会继承该条目的专属连接；目录外独立 `title_model` 没有可继承的条目连接，继续使用普通全局/用户 token 规则。

模型 key 与现有用户 token 一样以明文保存在受控 MySQL 中。限制表、备份和运维 SQL 的访问；示例只能使用占位值。key 不得进入 Redis、任何 API 响应、结构化日志、raw capture、turn 配置或任务快照，模型 base URL 也不进入 Redis 快照和 `/models`。

`model_catalog_settings` 只有 `id = 1` 一行：

| 字段 | 空值/缺行语义 |
| --- | --- |
| `default_model` | 取排序后的第一条；显式值必须存在于目录 |
| `default_reasoning_effort` | 归一化为 `none`；合法集合为 `none/low/medium/high/xhigh/max` |
| `title_model` | 取最终默认模型；可指定不在可选目录中的网关模型名 |

设置行不存在等价于三个字段均为空。`default_model` 和缺省 `title_model` 都使用条目的 `name`；显式 `title_model` 也是网关模型 ID，可不在可选目录中。

`/api/v1/models` 条目同时返回 `name`、`display`、`reasoning_efforts`（按规范顺序的支持集合，非 thinking 条目为空数组）和有效 `default_reasoning_effort`（非 thinking 条目为 `null`），顶层 `default` 返回默认条目的 `name`，顶层 `default_reasoning_effort` 继续返回部署级默认。前端以 `display` 为 label、以 `name` 为 value、用条目内支持集合渲染 effort 选项；直接提交 `display` 会得到 `INVALID_MODEL`，它绝不会进入供应商请求。`title_model`、续写参数、`sort_order`、`base_url`、`api_key`、`protocol` 等运维字段不出现在该响应中。

### 启动后交叉校验

- `openai.any_output_schema` 仍是 API/Agent 必须一致的 YAML 字段；Agent 仍在配置加载时核对其与实际非空 schema 的存在状态。
- 当共享标志为 `true` 或 Agent 实际存在非空 `output_schema` 时，任一 `thinking: true` 模型的有效默认 effort 必须为 `none`，否则启动失败（模型级默认覆盖部署默认后按有效值判断）。
- 启用 `view_image` 时，其 `model` 必填且必须在启动目录中；每次识图调用前校验实际 effort（省略时为 `none`）属于该模型支持集合。
- webfetch digest 启用且显式设置 `model` 时，该名称必须存在；留空使用默认目录条目。摘要固定使用非思考模式，启动时要求所选 thinking 模型支持 `none`。
- citation review 未配置 `reasoning_effort` 且所选 thinking 模型不支持 `none` 时，使用该模型的有效默认 effort；显式配置不支持的值会在启动时失败，错误提示配置 `tools.cite_sources_review.model` 或 `tools.cite_sources_review.reasoning_effort`。

旧 YAML/Nacos key `openai.models`、`openai.default_model`、`openai.default_reasoning_effort`、`openai.title_model` 均在 typed decode 前报迁移错误。不存在 YAML fallback。

## 修改模型

只通过受控 migration/SQL 修改。使用明确的 `INSERT`、`UPDATE` 或 `DELETE`，不要直接运行会覆盖既有行的示例 UPSERT。

```sql
UPDATE model_catalog_entries
SET max_completion_tokens = 32768,
    length_continue_expand_step = 8192,
    length_continue_max_retries = 2
WHERE name = 'gpt-5';

UPDATE model_catalog_settings
SET default_reasoning_effort = 'none'
WHERE id = 1;

-- 收窄单个模型的支持集合，并可设置模型级默认（必须属于支持集合）。
-- 应用 044 后，先备份/确认运营方认可的支持集合再删除行。
DELETE FROM model_catalog_entry_efforts
WHERE model_name = 'gpt-5' AND effort = 'low';
UPDATE model_catalog_entries
SET default_reasoning_effort = 'high'
WHERE name = 'gpt-5';
-- 需要新增支持值时 INSERT INTO model_catalog_entry_efforts (model_name, effort) VALUES ('gpt-5', 'low');

-- 可选：将单个模型切换到 Responses；先应用 039，再重启全部 API/Agent 副本。
-- UPDATE model_catalog_entries SET protocol = 'responses' WHERE name = 'gpt-5';

-- 可选：替换两个占位值后同时更新；不要只设置其中一列。
UPDATE model_catalog_entries
SET base_url = 'https://replace-with-model-gateway.example/v1',
    api_key = 'REPLACE_WITH_MODEL_KEY'
WHERE name = 'glm-4.7';
```

修改后 **协调重启所有 API/Agent 副本**，连接变更也只在重启后生效。Scheduler 不读取模型表，仅因此修改时无需重启。每个进程确认出现 `model catalog snapshot ready` 日志，日志只含条目数和非秘密模型/默认项信息，不含模型 key。

仅修改 `display` 也遵循同样的重启生效规则，但只要 `name` 不变，既有任务、occurrence、消息和 usage 引用就继续有效；这不会触发下述模型 ID 删除/改名的失败路径，也不会把新展示名写回历史记录。

### 滚动窗口

滚动期间，未重启副本继续使用旧内存快照，新副本使用新快照。Redis 始终是最后成功启动者发布的内容，但不是多副本协调协议。尽快完成全部副本重启，避免 `/models`、任务保存校验和执行暂时不同。

### 删除或改名：fail-closed

删除/改名不会重写已有任务、occurrence、消息或 usage。全部相关进程重启后：

- `/models` 不再返回旧名称；
- 显式请求旧名称返回 `INVALID_MODEL`；
- 更新仍引用旧名称的任务时校验失败；
- 已物化 occurrence 执行通过 scheduled 错误通道显式失败，不静默默认回退。

如需恢复，重新 INSERT 原名或逐任务显式改选有效模型，并协调重启。

## Redis 检查与无热更新

```bash
redis-cli GET model_catalog:snapshot
redis-cli TTL model_catalog:snapshot   # 必须为 -1
```

JSON 含完整有序条目的公开元数据（含 `name`/`display`/`reasoning_efforts`/有效 `default_reasoning_effort`）、部署默认模型/effort、标题模型和续写参数；不得含条目 `base_url`/`api_key`/`protocol`、全局 API key、用户 token、MCP 凭据或 DSN。

运行请求不查询 MySQL 或 Redis。外部 UPDATE/INSERT/DELETE、覆盖或驱逐 Redis key、Nacos 发布都不会热更新已运行进程。只有下一次成功启动才重新读取 MySQL 并覆盖 Redis；不存在 watcher、轮询、Pub/Sub 或 cache-miss fallback。

## 非破坏性回滚

1. 若本次启用了 Responses，先把受影响条目的 `protocol` 恢复为 `chat_completions`（或空串并确保旧默认链路为 Chat），再协调重启当前副本，确认不再依赖 Responses。
2. 恢复原 API/Agent 旧二进制及与之匹配的旧 YAML/Nacos 模型字段（从受控备份恢复，不重新猜测生产值）。
3. 按旧版本的启动顺序协调重启所有副本。
4. 保留新表、037/039/044 新增列/关系（`model_catalog_entry_efforts`、`model_catalog_entries.default_reasoning_effort`）和 `model_catalog:snapshot`，不执行破坏性 down migration；旧二进制的显式列查询不受新增列影响。只有确认不再使用新字段后，才单独规划删列删表。

若只需回滚一次模型 SQL 修改，也可恢复原目录行并重启当前二进制。回滚专属连接时把两列同时恢复为空串或先前的完整值，不得留下半配置。空目录不能作为回滚或故障降级手段。
