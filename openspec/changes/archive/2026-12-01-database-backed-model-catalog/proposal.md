## Why

模型目录及默认项目前必须由 API、Agent 双份 YAML/Nacos 配置重复维护，既增加协调成本，也允许模型列表、任务校验和执行链路在运行时漂移。需要将模型管理收敛到 MySQL 的单一权威数据源，同时用明确的启动快照语义避免运行中配置变化造成不可预测行为。

## What Changes

- **BREAKING**：从配置文件中移除 `openai.models`、`openai.default_model`、`openai.default_reasoning_effort` 和 Agent 的 `openai.title_model`；残留字段在配置加载时以迁移指引拒绝，不提供 YAML/Nacos fallback。
- 新增数据库模型目录表和单行模型设置表，管理模型 ID（`name`，如 `glm-5.3`）、独立展示名（`display`，如 `GLM 5.3`）、上下文/输出配额、thinking、vision、逐模型续写参数、稳定排序、默认模型、默认 reasoning effort 和标题模型。`name` 是主键、客户端选择值和发往供应商的模型 ID；`display` 只用于前端展示。
- API 与 Agent 各自在启动时连接 MySQL 后一次性读取并完整校验目录和设置；空目录、空白展示名、非法配额、重名、未知默认模型、非法 effort 及 output_schema 冲突均拒绝启动。
- 校验通过后，将完整目录（含 `name`/`display`）与默认项作为一个 JSON 快照覆盖写入 Redis 单一 key，不设置 TTL；不得使用仅缺失时写入的语义，否则重启不能刷新。
- 请求运行时使用进程启动后固定的内存快照，不在请求路径读取 MySQL 或 Redis；数据库或 Redis 的外部修改不触发热更新，重启 API/Agent 后才生效。
- `GET /api/v1/models` 条目新增必填 `display`；前端以 `display` 展示、以 `name` 作为选择值，`default` 仍返回模型 ID。消息/任务中的 `model` 只接受 `name`，`display` 不是请求别名，也绝不发往供应商；`length_continue` 仍不暴露，列表仍由启动快照提供、不请求模型网关。
- 普通消息、定时任务保存校验、定时执行、标题生成、上下文压缩、图片理解和 webfetch 摘要统一使用同一启动快照；工具配置中的模型引用仍使用目录条目的 `name`。
- `openai.api_key`、`base_url`、`stream_idle_timeout` 保持 Agent 配置；`openai.any_output_schema` 保持 API/Agent 共享配置，但与数据库默认 effort 的交叉校验移至模型快照加载阶段。
- 首期仅通过 migration 和 SQL 维护模型数据，不新增管理 CRUD API、管理员权限体系或热更新机制。空表环境必须先写入模型数据才能启动。
- 删除或重命名模型 ID（`name`）不提供静默默认模型回退；仍引用旧 ID 的任务在重启后的校验/执行中显式失败，历史 occurrence、消息与 usage 记录不改写。仅修改 `display` 不影响既有引用，重启后只改变展示名。

## Capabilities

### New Capabilities

- `database-backed-model-catalog`: 定义 MySQL 模型目录/设置的权威存储、启动一致读取和校验、Redis 无 TTL 覆盖快照、进程内固定读源、重启生效、初始数据要求及模型移除后的 fail-closed 行为。

### Modified Capabilities

- `per-request-model-selection`: 模型目录与默认项的来源由必填 `openai.models` YAML 改为数据库启动快照；请求双轴解析、vision 门禁和 turn 级覆盖保持，模型列表条目新增 `display`，但选择与供应商请求仍只使用 `name`；配置残留及校验阶段随之改变。
- `per-service-config`: 从双份共享配置矩阵删除已入库字段，保留 `openai.any_output_schema` 等真正共享字段；数据库成为 API/Agent 模型一致性来源。
- `agent-reasoning-configuration`: 部署默认 reasoning effort 改由数据库设置提供，非法值及 output_schema 冲突在启动模型快照校验时失败，wire 派生规则不变。
- `llm-length-continuation`: 逐模型续写参数改由数据库目录条目承载，启用、缺省、禁用和非法值语义不变；校验由 YAML 加载迁至启动快照加载。
- `xizhi-view-image`: `tools.xizhi.view_image.model` 仍留在 Agent 配置，但其目录引用在数据库快照加载后校验，未知模型拒绝启动。
- `user-llm-token`: `/models` 改为全局数据库启动快照的回显，仍不受用户 token 影响且不请求网关；凭证隔离语义不变。
- `agent-orchestration`: 已删除 Agent 模型字段的迁移指引改为数据库模型目录，Agent 不携带模型/thinking/输出配额字段的规则不变。

## Impact

- **数据库与运维**：新增顺序 migration 和表结构；fresh install 与现有部署都必须通过 SQL 准备非空目录（含每行非空 `display`）及有效设置。现有环境在删除旧配置前需完成目录搬迁，并协调重启全部 API/Agent 副本。
- **API/前端**：`GET /api/v1/models` 条目新增 `display`，属于增量响应字段；同步 `api/openapi.yaml` 到 `blowball-frontend` 并重新生成客户端。选择器以 `display` 为 label、以 `name` 为 value；任务、消息和历史记录继续保存模型 ID，不保存展示名副本。
- **启动链路**：`pkg/config` 移除目录字段及 YAML 校验；`pkg/boot` 在 MySQL/Redis 初始化后加载、校验、发布并保存模型快照。`blowball-api seed` 仅做配置加载，不依赖模型表。
- **运行时**：`pkg/modelselect`、`services/apiserver`、`services/agent`、`pkg/scheduledruntime`、标题、压缩、vision 和 webfetch 的 wiring 改读启动快照；Scheduler 不直接持有模型目录。
- **Redis**：新增单个无 TTL JSON key，仅作启动发布的快照；其被驱逐或外部修改不改变已运行进程。
- **配置与文档**：更新两份 example、Nacos 角色 YAML 示例、README、CLAUDE/AGENTS 和部署 runbook；滚动重启期间不同副本可暂时持有不同快照。
- **测试**：配置、modelselect、服务装配、定时任务和集成测试的 fixture 需改为显式数据库/启动快照输入，并覆盖无热更新、启动失败和旧配置拒绝。
