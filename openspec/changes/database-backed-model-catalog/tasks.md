## 1. 数据库表与维护 SQL

- [x] 1.1 使用下一个可用 migration 序号创建 `model_catalog_entries` 和 `model_catalog_settings`：名称主键、正配额语义、thinking/vision、两个续写参数、sort_order，以及单行 default_model/default_reasoning_effort/title_model；用 fresh/存量 schema 测试验证结构、默认值和稳定排序。
- [x] 1.2 提供与当前 example 字段一一对应的示例 INSERT/UPSERT SQL，展示目录顺序、默认项和续写参数迁移；示例不得自动猜测或覆盖生产值，空目录拒绝启动的部署前提保持显式。

## 2. 快照领域、MySQL 加载与 Redis 发布

- [x] 2.1 新增与 YAML 解耦的模型 Snapshot/Entry/Settings 值对象及集中测试构造器，先写测试再实现稳定排序、default model/effort/title 回退、逐条目续写缺省和完整非法输入校验。
- [x] 2.2 在 `pkg/store/mysql` 实现同一只读事务内读取 settings + entries 的加载器；测试设置行缺失、空目录、非法行、未知默认模型、读取错误和一致事务边界，返回领域错误且不泄露 DSN。
- [x] 2.3 在 `pkg/store/redis` 实现 `model_catalog:snapshot` 单 JSON 覆盖发布，expiration 为 0；测试旧值被完整替换、TTL 为 -1、续写字段保留、payload 不含 API key/token/DSN，以及 SET 错误向启动层传播。

## 3. 配置破坏性迁移与校验搬家

- [x] 3.1 从 `OpenAIConfig` 和配置默认/校验中移除 Models、DefaultModel、DefaultReasoningEffort、TitleModel；保留 Agent 的 api_key/base_url/stream_idle_timeout 和共享 any_output_schema，更新 role ownership 矩阵。
- [x] 3.2 在 typed decode 前为四个已入库 openai key 添加显式迁移错误，同时保留旧 agent/openai 字段的拒绝并改指数据库；覆盖 API/Agent、本地文件和 Nacos Parse，确保不存在 YAML fallback。
- [x] 3.3 将 default effort × any_output_schema/实际 output_schema、view_image model、webfetch digest model 等目录依赖校验从 `config.Parse` 移到启动快照校验入口；纯 YAML 的 any_output_schema × 实际 schema 一致性检查继续保留。
- [x] 3.4 添加 `blowball-api seed` 回归测试：模型表为空不影响用户创建流程，但配置中的已删除模型字段仍给出迁移错误。

## 4. Boot 启动快照与固定读源

- [x] 4.1 在 `boot.Runtime` 保存只读模型 Snapshot，并在 MySQL/Redis 初始化后、业务 Wire/监听前依次执行一致读取、校验、角色交叉校验、Redis 发布和 Runtime 赋值；任一阶段失败均中止启动。
- [x] 4.2 添加启动顺序和失败测试，证明无效数据库快照不覆盖旧 Redis、Redis 发布失败不就绪、内存使用本地已验证值而非读回 Redis，启动日志只含非秘密模型信息。
- [x] 4.3 添加无热更新测试：运行中的 resolver/model-list/sidecar 在数据库 UPDATE/INSERT/DELETE 和 Redis 覆盖/删除后仍使用原快照；再次执行启动加载才生成新快照并覆盖 Redis，不存在 watcher、轮询或 cache-miss fallback。

## 5. 全部模型消费者改接 Snapshot

- [x] 5.1 重构 `pkg/modelselect` 和 handler 适配，使 resolver 从 Snapshot + any_output_schema 构造而非读取 `*config.Config` 模型字段；保持模型/effort 双轴、错误码、vision 门禁和 turn 级 ModelOverride 测试全部通过。
- [x] 5.2 改接 `services/apiserver` 的 ModelListHandler、scheduled-task 默认模型和 SchedulerControl 校验；测试 `/models` 使用启动快照、隐藏 length_continue/title_model、不请求网关，列表和任务校验共享同一进程快照。
- [x] 5.3 改接 `services/agent` 普通消息、queue pump 和 `pkg/scheduledruntime` 的模型解析，确保根/子 Agent、重试、轮数收尾和 scheduled 执行都从同一 Snapshot 取得模型、effort、配额与续写配置。
- [x] 5.4 改接 TitleService 与 CompactionService 的 title/default summary model 和 fallback context window；保留 title_model 可不在目录、turn 已选模型优先及 per-user ClientResolver 凭证行为，并运行对应单元测试。
- [x] 5.5 改接 VisionClient 与 WebfetchPromptClient，从 Snapshot 解析工具配置引用和默认条目；覆盖未知模型启动失败、thinking wire、续写/输出预算及数据库运行期修改不影响已构造 sidecar。

## 6. Fixture 迁移与端到端回归

- [x] 6.1 用集中 Snapshot 测试构造器替换 config、handler、agent、scheduledruntime 和 integration fixture 中的 `OpenAIConfig.Models/DefaultModel/...` 直接初始化，不为兼容测试保留生产 YAML 读取 fallback。
- [x] 6.2 运行并必要时补充普通消息端到端测试：无参数默认、显式模型/effort、INVALID_MODEL/INVALID_EFFORT、MODEL_NOT_VISION、length continuation、根/子 Agent 一致覆盖、标题和 compaction 均保持原语义。
- [x] 6.3 添加定时任务全链路回归：API 保存校验、Scheduler 经 control RPC 无需模型表、Agent occurrence 执行使用启动快照；模型删除/改名后旧任务显式失败且历史 snapshot/usage 不改写、不静默默认回退。
- [x] 6.4 添加本地/Nacos 启动集成测试，覆盖旧字段迁移错误、空表失败、有效表启动、重启刷新和 Redis 无 TTL；模拟滚动重启，验证旧进程快照不被新进程 Redis 发布改变。
- [x] 6.5 验证不存在模型管理 CRUD/热更新路由，所有运行期模型读取均无 MySQL/Redis 调用；通过 fake 调用计数或集成断言防止未来回归。

## 7. 文档、部署与最终验证

- [x] 7.1 更新两份 `services/*/config.example.yaml`、README、CLAUDE.md、AGENTS.md 和 `docs/nacos-config.md`，移除双份模型目录约定并说明数据库权威、保留的配置字段和旧 key 迁移错误。
- [x] 7.2 新增/更新模型目录 runbook：初始 SQL、字段校验、修改后重启所有 API/Agent、Scheduler 无需重启、Redis TTL=-1 检查、滚动窗口、模型删除 fail-closed 和恢复旧二进制/配置的非破坏性回滚。
- [x] 7.3 运行相关 package 测试、`go test -race ./...`、`make lint`、`make build-all` 和必要的 OpenAPI/集成校验，保存并核对全部结果。
- [x] 7.4 运行 `openspec validate database-backed-model-catalog --type change --strict --no-interactive`，确认新增及 7 个 MODIFIED capability 的完整 requirement/scenario 和 tasks checkbox 均可解析。

## 8. 模型 ID 与展示名分离（追加）

- [x] 8.1 更新模型目录 migration 与示例维护 SQL，为 `model_catalog_entries` 增加必填 `display`（如 `name = glm-5.3`、`display = GLM 5.3`）；若初始 migration 已在目标环境执行，则使用新的顺序 migration 和显式数据回填，不依赖隐式空串默认值。
- [x] 8.2 扩展 `modelcatalog.Entry`/Snapshot、MySQL 一致事务加载和 Redis JSON 发布以携带 `display`；测试空白展示名拒绝启动、重复展示名不混淆不同 `name`、稳定排序仍按 `sort_order, name`，且运行期快照规则不变。
- [x] 8.3 修改 `GET /api/v1/models` 和 `api/openapi.yaml`，条目新增必填 `display`，`default` 继续返回 `name`；同步契约到 `blowball-frontend` 并运行 `npm run generate-api`，模型选择器以 `display` 为 label、以 `name` 为 value 和后续请求 `model`。
- [x] 8.4 添加解析与 wire 回归：`name = glm-5.3` 时供应商请求仍发送 `glm-5.3`，`display = GLM 5.3` 不进入 ModelOverride/LLMRequest；直接提交展示名返回 `INVALID_MODEL`，标题、compaction、vision、webfetch、定时任务和历史引用继续使用模型 ID。
- [x] 8.5 更新模型目录 runbook、README、CLAUDE.md、AGENTS.md 和相关 OpenSpec 说明，补充展示名修改只需重启且不使旧引用失效；运行相关测试及 `openspec validate database-backed-model-catalog --type change --strict --no-interactive`。
