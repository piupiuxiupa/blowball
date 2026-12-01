# 数据库模型目录运行手册

MySQL 是模型目录、默认模型、默认 reasoning effort 和标题模型的唯一权威来源。API 与 Agent 不再从本地 YAML 或 Nacos 读取这些值，也没有模型管理 CRUD 或热更新 HTTP API。

## 启动不变量

每个 API/Agent 进程在业务装配和监听前依次执行：

1. 在同一个 MySQL `REPEATABLE READ`、只读事务中读取 `model_catalog_settings` 与 `model_catalog_entries`，按 `sort_order, name` 排序。
2. 完整校验目录和设置，应用缺省值。
3. 结合当前角色的 YAML 校验 `openai.any_output_schema`、Agent 实际 `output_schema`、启用的 `tools.xizhi.view_image.model` 和显式 `tools.webfetch.digest.model`。
4. 将同一份完整 JSON 用 `SET model_catalog:snapshot <json>` 覆盖写入 Redis，expiration 为 0。
5. 只有 Redis 发布成功后，才把本地已验证快照赋给进程 Runtime。

任一阶段失败都阻止该进程就绪。不会从旧 YAML、Nacos、旧 Redis 或隐式合成目录降级，也不会在发布后再读回 Redis。

## 初始部署 / fresh install

先应用 `migrations/033_model_catalog.sql`。已有数据库按项目惯例手动执行；Docker initdb 只在全新 volume 上运行 migration。

```bash
mysql -h 127.0.0.1 -u root -p blowball < migrations/033_model_catalog.sql
```

然后编辑并执行 [`model-catalog.example.sql`](model-catalog.example.sql)，或用等价的部署 SQL。示例保留原 example 中的 `gpt-5`、`glm-4.7`、默认 `none`、标题 `gpt-4o-mini` 和 `gpt-5` 续写参数；它们不是生产环境自动探测结果。

```bash
mysql -h 127.0.0.1 -u root -p blowball < docs/model-catalog.example.sql
```

示例故意使用 **INSERT-only**：重名会报错，不会通过 UPSERT 覆盖已有生产行。执行前逐项替换模型名、配额、能力、顺序和默认项。`model_catalog_entries` 为空时 API/Agent 拒绝启动，这是预期行为。`blowball-api seed` 只加载配置，不要求模型表非空，因此可先创建用户，再准备目录。

### 字段与校验

`model_catalog_entries`：

| 字段 | 规则 |
| --- | --- |
| `name` | 非空、全局唯一的主键和稳定模型 ID；客户端提交及发往网关都使用该值，如 `glm-5.3` |
| `display` | 非空且非纯空白的用户展示名，如 `GLM 5.3`；可重复，不参与查找、排序或默认项匹配，也不是请求别名 |
| `max_context_tokens` | 正整数 |
| `max_completion_tokens` | 正整数；thinking 条目在 wire 上使用 `max_completion_tokens`，非 thinking 条目使用 `max_tokens` |
| `thinking` | 必填布尔值，决定 reasoning 能力和 wire 家族 |
| `vision` | 布尔值，SQL 默认 `false`；控制图片附件门禁 |
| `length_continue_expand_step` | 非负整数 |
| `length_continue_max_retries` | 非负整数 |
| `sort_order` | 整数；按 `sort_order, name` 稳定排序 |

两个续写字段全零表示禁用；任一非零即启用，零值兄弟字段在快照构造时分别补为 `8192` 和 `3`。负值拒绝启动。

`model_catalog_settings` 只有 `id = 1` 一行：

| 字段 | 空值/缺行语义 |
| --- | --- |
| `default_model` | 取排序后的第一条；显式值必须存在于目录 |
| `default_reasoning_effort` | 归一化为 `none`；合法集合为 `none/low/medium/high/xhigh/max` |
| `title_model` | 取最终默认模型；可指定不在可选目录中的网关模型名 |

设置行不存在等价于三个字段均为空。`default_model` 和缺省 `title_model` 都使用条目的 `name`；显式 `title_model` 也是网关模型 ID，可不在可选目录中。

`/api/v1/models` 条目同时返回 `name` 和 `display`，顶层 `default` 返回默认条目的 `name`。前端以 `display` 为 label、以 `name` 为 value；直接提交 `display` 会得到 `INVALID_MODEL`，它绝不会进入供应商请求。`title_model`、续写参数、`sort_order` 等运维字段不出现在该响应中。

### 启动后交叉校验

- `openai.any_output_schema` 仍是 API/Agent 必须一致的 YAML 字段；Agent 仍在配置加载时核对其与实际非空 schema 的存在状态。
- 当共享标志为 `true` 或 Agent 实际存在非空 `output_schema` 时，数据库默认 effort 必须为 `none`，否则启动失败。
- 启用 `view_image` 时，其 `model` 必填且必须在启动目录中。
- webfetch digest 启用且显式设置 `model` 时，该名称必须存在；留空使用默认目录条目。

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
```

修改后 **协调重启所有 API/Agent 副本**。Scheduler 不读取模型表，仅因此修改时无需重启。每个进程确认出现 `model catalog snapshot ready` 日志，日志只含条目数和非秘密模型/默认项信息。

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

JSON 含完整有序条目（含 `name`/`display`）、默认模型/effort、标题模型和续写参数；不得含 API key、用户 token、MCP 凭据或 DSN。

运行请求不查询 MySQL 或 Redis。外部 UPDATE/INSERT/DELETE、覆盖或驱逐 Redis key、Nacos 发布都不会热更新已运行进程。只有下一次成功启动才重新读取 MySQL 并覆盖 Redis；不存在 watcher、轮询、Pub/Sub 或 cache-miss fallback。

## 非破坏性回滚

1. 恢复原 API/Agent 旧二进制及与之匹配的旧 YAML/Nacos 模型字段（从受控备份恢复，不重新猜测生产值）。
2. 按旧版本的启动顺序协调重启所有副本。
3. 保留新表和 `model_catalog:snapshot`，不执行破坏性 down migration；旧二进制不会读取它们。

若只需回滚一次模型 SQL 修改，也可恢复原目录行并重启当前二进制。空目录不能作为回滚或故障降级手段。
