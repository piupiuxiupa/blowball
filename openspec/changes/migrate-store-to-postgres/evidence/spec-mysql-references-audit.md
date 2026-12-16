# MySQL persistence references in other main specs (task 9.2)

The following normative references in main specs still name MySQL as the persistence location. They are intentionally not rewritten by migrate-store-to-postgres; the follow-up "remove MySQL backend" change must update them to the selected relational backend / PostgreSQL.

Files with references:
- `openspec/specs/agent-runtime-status/spec.md`: 7 reference(s)
- `openspec/specs/artifact-format-enforcement/spec.md`: 1 reference(s)
- `openspec/specs/context-compaction/spec.md`: 9 reference(s)
- `openspec/specs/context-request-budgeting/spec.md`: 1 reference(s)
- `openspec/specs/database-backed-model-catalog/spec.md`: 6 reference(s)
- `openspec/specs/image-attachments/spec.md`: 1 reference(s)
- `openspec/specs/llm-raw-capture/spec.md`: 5 reference(s)
- `openspec/specs/message-final-persistence/spec.md`: 7 reference(s)
- `openspec/specs/message-write-behind/spec.md`: 5 reference(s)
- `openspec/specs/per-model-connections/spec.md`: 1 reference(s)
- `openspec/specs/result-provenance/spec.md`: 2 reference(s)
- `openspec/specs/scheduled-agent-tasks/spec.md`: 2 reference(s)
- `openspec/specs/scheduled-session-conversion/spec.md`: 2 reference(s)
- `openspec/specs/scheduled-task-service/spec.md`: 2 reference(s)
- `openspec/specs/scheduled-task-sessions/spec.md`: 1 reference(s)
- `openspec/specs/service-deployment/spec.md`: 2 reference(s)
- `openspec/specs/service-roles/spec.md`: 3 reference(s)
- `openspec/specs/session-audit-logging/spec.md`: 2 reference(s)
- `openspec/specs/session-context-usage/spec.md`: 2 reference(s)
- `openspec/specs/session-crud/spec.md`: 3 reference(s)
- `openspec/specs/session-management/spec.md`: 13 reference(s)
- `openspec/specs/subagent-run-identity/spec.md`: 1 reference(s)
- `openspec/specs/turn-artifact-format-selection/spec.md`: 2 reference(s)
- `openspec/specs/turn-cost-tracking/spec.md`: 2 reference(s)
- `openspec/specs/turn-run-lifecycle/spec.md`: 3 reference(s)
- `openspec/specs/user-interaction-tools/spec.md`: 1 reference(s)
- `openspec/specs/user-llm-token/spec.md`: 1 reference(s)
- `openspec/specs/workspace-api/spec.md`: 1 reference(s)
- `openspec/specs/workspace-shared-storage/spec.md`: 2 reference(s)

Full occurrences (path:line:text):

```text
openspec/specs/artifact-format-enforcement/spec.md:99:纠正前后的 assistant 内容、工具对和错误标记 SHALL 按现有 incremental/round-final 路径持久化；首次 retry mismatch SHALL 关闭其 round，并以 `messages.status=artifact_format_retry` 保留可恢复语义，避免与纠正工具占位共享 client_msg_id。synthetic 纠正指令 SHALL NOT 成为 MySQL 用户行，不得修改真实用户 content、标题或 memory 输入。
openspec/specs/workspace-shared-storage/spec.md:66:当多个 `api`/`agent` 角色实例共享同一 JuiceFS 挂载（同一 MinIO bucket + 同一元数据引擎）时，一个实例对工作空间的写 SHALL 对其他实例可读（共享文件系统提供 close-to-open 一致性）。会话/消息读取 SHALL 继续在命中 Redis 缓存前对 MySQL 重新校验归属，使跨实例的陈旧缓存条目（如某实例删除会话后另一实例的 Redis 缓存）被安全地视为 not-found，直至 TTL 过期。
openspec/specs/workspace-shared-storage/spec.md:74:- **THEN** 实例 B 读取该会话历史时，经 MySQL 归属校验判定为已删除，返回 not-found（与单节点删除语义一致）
openspec/specs/context-request-budgeting/spec.md:124:- **WHEN** 状态日志 miss 或锚点失效，系统从 MySQL canonical 历史生成新状态
openspec/specs/service-deployment/spec.md:4:定义部署物料布局：`deploy/<svc>/` 承载每个服务的 Dockerfile、Jenkinsfile 与独立部署片段（scheduler 的 systemd 单元），`deploy/compose/` 提供 `mysql-redis` 基础栈与共享数据卷的全栈 `all-in-one`；镜像统一以仓库根为构建上下文并注入版本信息，Jenkins 流水线按服务独立构建发布。
openspec/specs/service-deployment/spec.md:20:`deploy/compose/all-in-one.yaml` SHALL 一键拉起 apiserver、agent、scheduler、officevers、mysql、redis 全部组件:apiserver 暴露 server.port、agent 暴露 server.agent_port、officevers 暴露 :8088;apiserver 与 agent SHALL 挂载同一共享数据卷(工作区文件双向可见);mysql 初始化 SHALL 继续挂载根 migrations/。apiserver 与 agent SHALL 分别挂载各自服务的配置模板(`services/apiserver/config.example.yaml` 与 `services/agent/config.example.yaml`),且二者的 command SHALL 为裸运行形态(无 `serve` 子命令)。
openspec/specs/database-backed-model-catalog/spec.md:5:定义以 MySQL 为权威来源的模型目录与部署默认设置：启动时一致读取和完整校验、Redis 单一无 TTL 快照发布、请求路径使用进程内固定快照、全部模型消费者共享目录语义，以及模型 ID 与展示名分离和重启生效、fail-closed 的维护契约。
openspec/specs/database-backed-model-catalog/spec.md:9:### Requirement: MySQL 模型目录与设置的权威存储
openspec/specs/database-backed-model-catalog/spec.md:11:系统 SHALL 使用 MySQL `model_catalog_entries` 保存有序模型条目，每行包含唯一 `name`、非空且非纯空白的 `display`、正整数 `max_context_tokens` 和 `max_completion_tokens`、布尔 `thinking`/`vision`，以及非负的逐条目续写步长和次数。每行 SHALL 包含可选的 `base_url` 和 `api_key` 连接字段；二者均为空表示该条目没有专属连接，二者均非空表示完整专属连接，具体优先级与保密规则由 `per-model-connections` 定义。`name` SHALL 作为稳定模型 ID、客户端选择值、内部引用、专属连接查找键和发往供应商的网关模型 ID；`display` SHALL 只作为用户可读展示名，不要求唯一，不参与查找、排序、默认项、请求匹配或连接查找。系统 SHALL 使用 `model_catalog_settings` 的单行记录保存可空/空串语义的 `default_model`、`default_reasoning_effort` 和 `title_model`。条目 SHALL 按 `sort_order, name` 稳定排序；设置行缺失 SHALL 等价于三个设置为空。默认模型为空时 SHALL 取排序后第一条，默认 effort 为空时 SHALL 为 `none`，标题模型为空时 SHALL 取最终默认模型的 `name`。`default_model` SHALL 引用目录条目的 `name`；`title_model` SHALL 使用网关模型 ID，且 SHALL NOT 被要求属于可选目录。
openspec/specs/database-backed-model-catalog/spec.md:40:API 和 Agent SHALL 各自在 MySQL/Redis 初始化后、业务装配和监听前，通过同一 MySQL 只读事务读取目录与设置并构造启动快照。系统 SHALL 校验目录至少一条、`name` 非空唯一、`display` 非空且非纯空白、上下文和输出配额为正整数、续写参数非负、每条目的 `base_url`/`api_key` 成对为空或成对非空、显式默认模型存在、默认 effort 属于 `none|low|medium|high|xhigh|max`。任一数据库读取或校验失败 SHALL 使该进程启动失败，SHALL NOT 使用旧 Redis、YAML/Nacos 或隐式合成目录降级，也 SHALL NOT 以 `name` 隐式回填空白 `display` 或用全局 URL/key 补全半配置连接。
openspec/specs/database-backed-model-catalog/spec.md:78:服务完成启动后，所有模型解析 SHALL 使用本进程启动时保存的不可变快照，请求路径 SHALL NOT 读取 MySQL 或 Redis，也 SHALL NOT 通过 watcher、轮询、cache miss 或 Pub/Sub 刷新。数据库或 Redis 的外部变化 SHALL 在当前进程重启前保持无效；下次成功启动 SHALL 重新读取 MySQL、覆盖 Redis 并建立新进程快照。
openspec/specs/database-backed-model-catalog/spec.md:88:- **THEN** 已运行进程的模型选择不变，也不因 cache miss 回读数据库；下次启动从 MySQL 恢复 Redis 快照
openspec/specs/scheduled-task-sessions/spec.md:56:任务会话 SHALL 遵守现行 round 终稿事务、工具顺序、子 Agent 分流、压缩锚点和用户原文规则，不复活全局 chunk 入库队列。current_status/tool_budget SHALL 继续只存在于 active transcript 和独立 runtime cache；SHALL NOT 写入任何 MySQL/消息缓存、SSE、标题、真实用户序号或子 Agent transcript。任务的跨会话记忆 SHALL 继承现有开关、授权和读写策略，不因分表另行改变。
openspec/specs/session-management/spec.md:5:定义会话管理能力，包括按需创建会话、SSE 流式响应、会话列表、自动标题生成、Redis-first 双层消息存储（Redis 读缓存 + 入库队列 → MySQL，见 message-write-behind）、消息恢复降级策略以及消息数据模型。
openspec/specs/session-management/spec.md:129:- **AND** 系统不在 MySQL 查询后先构造全部 25 项的运行状态再分页
openspec/specs/session-management/spec.md:146:- **THEN** 消息 flusher 在该批消息插入 MySQL 成功后 SHALL 刷新该会话的 `sessions.update_time`
openspec/specs/session-management/spec.md:292:消息 SHALL 按顺序写入 Redis 的两类 key：`msgs:{session_id}`（读热层，24h TTL）与 `msgs:buffer`（入库队列，无 TTL），二者在同一 pipeline 中批量 RPUSH。**用户消息 SHALL 在 session-run claim 成功后、orchestrator 启动前，作为独立批次先行双写**（`client_msg_id = {trace_id}:0`，msg_index=0，msg_time=请求到达时刻）；**assistant 事件在 orchestrator 结束后作为后缀批次双写**（含 mid-turn 上下文压缩触发的中间批次，见 context-compaction 能力），后续批次 SHALL NOT 再次包含已先行持久化的用户消息行——`msgs:{session_id}` list 无去重语义，该 turn 的用户消息行 SHALL 恰好 append 一次。先行写入返回错误时，turn 结束批次 SHALL 照旧包含用户消息行（确定性幂等键使 MySQL 不产生重复行）。MySQL 写入由后台 flusher 异步批量完成（见 message-write-behind 能力）；系统 SHALL NOT 再写任何文件系统会话文件。orchestrator 失败（含客户端中断）时，已产生的部分事件 SHALL 照常持久化（用户消息此时已先行持久化；与 interrupted-turn-persistence 能力一致）。
openspec/specs/session-management/spec.md:298:- **AND** 该行在 turn 运行全程对消息恢复可见；MySQL 侧于 ≤ `messages.flush_interval` 窗口内可读
openspec/specs/session-management/spec.md:310:- **AND** 确定性幂等键（`uk_messages_client_msg_id`）使 MySQL 侧不产生重复行
openspec/specs/session-management/spec.md:332:- **THEN** 系统 SHALL 降级为同步直写 MySQL（幂等 INSERT），记录错误日志，不丢弃该批消息，不阻塞响应
openspec/specs/session-management/spec.md:340:系统 SHALL 按优先级恢复会话消息：Redis → MySQL，并按 `(msg_time, msg_index)` 升序排列。Redis 未命中时，系统 SHALL 先执行一次有界同步 drain（将入库队列中当前全部记录插入 MySQL，见 message-write-behind 的同步 drain 原语），再从 MySQL 读取并回填 Redis 缓存。文件系统不再参与恢复。
openspec/specs/session-management/spec.md:346:#### Scenario: Drain before MySQL fallback
openspec/specs/session-management/spec.md:348:- **THEN** 系统 SHALL 先同步 drain 入库队列（buffer 与 processing），确保这些消息进入 MySQL 后再执行 MySQL 读取，避免回填覆盖未入库消息
openspec/specs/session-management/spec.md:350:#### Scenario: Final fallback to MySQL
openspec/specs/session-management/spec.md:352:- **THEN** 系统从 MySQL messages 表查询（`ORDER BY msg_time ASC, msg_index ASC`）并回填 Redis 缓存（`SetMessages`）
openspec/specs/session-management/spec.md:362:- **WHEN** 消息写入 MySQL
openspec/specs/per-model-connections/spec.md:111:模型 `api_key` SHALL 只保存在受控 MySQL 目录行、启动加载使用的进程内模型目录快照和 Agent 私有连接结构中，SHALL NOT 出现在 Redis 模型快照、任何 API 响应、结构化日志、LLM raw capture、`ModelOverride`、`LLMRequest`、scheduled occurrence snapshot 或其他消息/事件持久化中。模型 `base_url` SHALL NOT 出现在 Redis 模型快照或 `/models` 响应中。连接字段的保密 SHALL NOT 依赖调用方记得手工清理。
openspec/specs/scheduled-session-conversion/spec.md:31:每个首次转换生成的正式会话 SHALL 使用新的 UUID v7，SHALL NOT 复用 scheduled 源 session ID。普通副本的当前来源 SHALL 为 `interactive`，不得携带 scheduled task/occurrence/run 作为普通会话任务身份。源与副本的消息、session 和 compaction 缓存 SHALL 因新 ID 完全隔离；转换 SHALL NOT 移动、复制或清理源缓存，目标缓存 SHALL 按普通 MySQL read-through 规则重建。
openspec/specs/scheduled-session-conversion/spec.md:41:- **THEN** 转换不复制或改名这些源 key，目标首次读取从普通 MySQL 表重建自己的缓存
openspec/specs/scheduled-agent-tasks/spec.md:49:任务和触发 SHALL 持久化到 Scheduler 所有的 MySQL 表，不依赖内存表或 Redis Run TTL。Scheduler SHALL 在同一事务领取到期任务、保存 immutable 配置/资源快照及稳定 run/session 身份、插入触发并推进 next_run_at；(task_id, scheduled_for) SHALL 唯一。at 物化后清空 next_run_at，cron 推进到严格晚于当前时间的下一槽位。
openspec/specs/scheduled-agent-tasks/spec.md:186:- **THEN** MySQL 触发历史和未删除的任务会话仍可读，不以 TTL 删除事实
openspec/specs/message-write-behind/spec.md:5:定义消息 Redis-first write-behind 持久化能力的**退役状态**：全局入库队列（`msgs:buffer`/`msgs:processing`）与后台 flusher 已由 `refactor-message-storage` / `harden-turn-persistence` 变更移除，round 终稿改为事务直写 MySQL（持久化行为见 `message-final-persistence` 与 `message-storage-optimization`）；本能力仅保留仍存活的两个切面——确定性幂等键约束与 per-session 读缓存的 best-effort 语义。
openspec/specs/message-write-behind/spec.md:39:Redis `msgs:{session_id}`（24h TTL）SHALL 仅作为 MySQL 之上的读缓存：终稿持久化后以 best-effort 方式追加缓存，缓存写入失败 SHALL 仅记录降级日志并继续，SHALL NOT 影响落库或 turn 结果；读路径遇缓存 miss 或错误 SHALL 回源 MySQL 并回填。
openspec/specs/message-write-behind/spec.md:43:- **WHEN** round 终稿已写入 MySQL，追加 Redis 缓存时 Redis 报错
openspec/specs/message-write-behind/spec.md:44:- **THEN** turn 正常完成，后续读路径回源 MySQL 重建缓存
openspec/specs/message-write-behind/spec.md:49:- **THEN** 从 MySQL 读取并在成功后回填缓存
openspec/specs/session-crud/spec.md:64:系统 SHALL 提供已鉴权的会话删除端点 `DELETE /api/v1/sessions/:session_id`，仅允许会话所有者删除。删除 SHALL 按以下次序执行：①先同步 drain 消息入库队列（使该会话尚未入库的消息先落 MySQL，保证归档完整，见 message-write-behind 的同步 drain 原语）→ ②在单个 MySQL 事务中将数据归档到 `*_deleted` 镜像表并删除源数据——该事务 SHALL 同步覆盖 `attachments` 行（写入 `attachments_deleted` 后删除 live 行）→ ③删除 Redis 中的 `session:{id}` 与 `msgs:{id}` 缓存 key（先库后缓存）→ ④移除该会话的附件目录 `data/{userID}/attachments/{session_id}`（幂等；失败仅记录日志，不使删除请求失败）。工作区文件不属于会话删除范围。
openspec/specs/session-crud/spec.md:73:- **WHEN** 删除时刻该会话仍有停留在入库队列（buffer 或 processing）中、尚未写入 MySQL 的消息
openspec/specs/session-crud/spec.md:74:- **THEN** drain 步骤先将这些消息插入 MySQL，归档镜像表中 SHALL 包含它们，不因异步入库时序而遗漏
openspec/specs/scheduled-task-service/spec.md:26:Scheduler SHALL 独占任务定义、时间规则、触发物化、领取、启动授权和调度状态投影的写入；主服务 SHALL 独占任务会话、资源版本和 Runtime 执行凭证。两者可以共用 MySQL 实例，但 SHALL NOT 直接写入或 JOIN 对方业务表，也 SHALL NOT 用跨服务级联删除代替生命周期协议。
openspec/specs/scheduled-task-service/spec.md:115:Token SHALL 仅用于进程配置和认证 metadata，SHALL NOT 进入业务 proto、任务/执行快照、MySQL/Redis 业务记录、SSE、标题、模型或子 Agent 上下文、工具参数。新增代码 SHALL NOT 自动向工具环境注入 Token 或扩大环境变量白名单。配置、认证和传输错误 SHALL NOT 在日志、错误响应或调试配置输出中泄露 Token、完整凭据配置或原始认证 metadata；运行程序 SHALL NOT 自动签发 Token、证书或 CA。
openspec/specs/image-attachments/spec.md:63:系统 SHALL 以 `attachments` 表作为附件注册表（`id`、`user_id`、`session_id`、`filename`、`mime`、`size`、`create_time`），其中 `session_id` 可空——NULL 表示"已上传、未绑定"的暂存态（见"会话无关的暂存图片上传"），非 NULL 表示已绑定会话；以 `messages.attachments_json` 引用数组（`[{id, filename, mime}]`）承载消息与附件的链接。引用 MUST 随消息行经现有 write-behind 持久化路径原子落库；系统 MUST NOT 在 MySQL、Redis 或任何持久层存储 base64 图片内容。
openspec/specs/agent-runtime-status/spec.md:31:系统 SHALL 使用独立于 `msgs:{session_id}` 的 session-scoped Redis 状态日志保存 root 状态。每项 SHALL 包含确定性 `status_id`、不可变内容、单调序号和 canonical 锚点。`current_status` SHALL 以 `after_client_msg_id` 锚定真实用户消息之后，`tool_budget` SHALL 以 `after_tool_call_id` 锚定对应工具组最后一条 tool result 之后。现有 `msgs:{sid}` SHALL 继续只表示 MySQL 消息行缓存。
openspec/specs/agent-runtime-status/spec.md:48:- **THEN** 系统从 MySQL canonical 历史继续对话并在真实当前用户消息后生成新的当前状态
openspec/specs/agent-runtime-status/spec.md:63:- **THEN** 既有消息缓存和 runtime 状态 key 都被清理，MySQL 中不存在需要额外清理的状态行
openspec/specs/agent-runtime-status/spec.md:102:运行时状态 SHALL NOT 写入 MySQL `messages`、`tool_calls`、`subagent_runs` 或其他会话 transcript，不得产生 SSE 事件、前端历史项、真实用户消息 ordinal 或标题输入。状态缺失时不得影响真实会话恢复。既有 `llm_raw_log` SHALL 继续捕获实际发送的完整请求，包括状态消息。
openspec/specs/agent-runtime-status/spec.md:104:send-time 用户终稿 SHALL 只保存用户提交的正文及既有附件元数据，不再拼接 `prompt.RenderStatus()` 或等价内容。已有包含旧式内联 `<current_status>` 的 MySQL 记录 SHALL 按原字节读取，不做迁移。
openspec/specs/agent-runtime-status/spec.md:108:- **THEN** send-time MySQL 用户行与现有 `msgs:{sid}` 对应行只包含 `hello`
openspec/specs/agent-runtime-status/spec.md:113:- **THEN** MySQL/Redis durable 消息、SSE 和前端历史不包含 synthetic 状态
openspec/specs/message-final-persistence/spec.md:4:定义以 round 为持久化单位的消息终稿模型：一轮完整 LLM 回复及其全部工具执行结果在单事务内直写 MySQL（`messages` 存终稿行与工具占位行、`tool_calls` 为工具交互唯一权威存储），流式 chunk 不落库；替代早期逐事件行/token 行持久化模型（遗留行的读取适配见 `agent-conversation-memory` 与 `message-storage-optimization`）。
openspec/specs/message-final-persistence/spec.md:7:系统 SHALL 以 round 为最小持久化单位：一轮（一次完整 LLM 回复及其全部工具执行结果）完成后，将该 round 的终稿写入 MySQL。持久化批 SHALL 在单事务内跨 `messages` 与 `tool_calls` 两表写入。新数据 SHALL NOT 产生 `token`、`reasoning`、`tool_result`、`agent_start`、`agent_end` 或 `plan_updated` 事件行；例外：`agent_error` SHALL 作为错误留痕行持久化（role 为空、content 为错误文本、随所属 round 批次落库），`tool_call` 仅以占位行形式存在（见下）。当一个 tool result 之后出现下一轮 LLM 响应的 tool_call 时，系统 SHALL 将其视为新 round 并关闭前一个 round。
openspec/specs/message-final-persistence/spec.md:11:- **THEN** round 1 的 assistant 终稿行与其 2 条 `tool_calls` 行已在单事务内写入 MySQL
openspec/specs/message-final-persistence/spec.md:52:- **THEN** 对应 send-time 用户行只包含用户原文，且 MySQL 与现有 `msgs:{sid}` 不存在额外的状态用户行或工具行
openspec/specs/message-final-persistence/spec.md:63:`agent-runtime-status` 的 synthetic 状态 SHALL NOT 写入上述 durable 表或现有 `msgs:{sid}` 消息行缓存。独立 Redis 状态日志命中且全部锚点有效时，系统 SHALL 按原内容、原顺序、原锚点将其合并回 active model transcript，使状态参与后的上一完整 live 请求仍可成为下一请求前缀。Redis miss 或锚点失效 SHALL 被显式视为新缓存纪元：系统只保证 durable canonical 前缀，从干净 MySQL 历史生成新状态，不得宣称旧 cache-only 状态仍存在或影响 durable 数据正确性。
openspec/specs/message-final-persistence/spec.md:80:- **WHEN** 一个包含 narrated tool round 的 turn 完成，下一 turn 从 Redis 或 MySQL 恢复历史并发起请求
openspec/specs/message-final-persistence/spec.md:87:- **AND THEN** 这些状态仍不出现在 MySQL 或 `msgs:{sid}` durable 行中
openspec/specs/subagent-run-identity/spec.md:39:子 Agent 事件的实例身份与 run 身份 SHALL 随消息行持久化到 `messages` 表（`agent_instance_id` 与 `run_id` 列），并随消息读取路径（MySQL 直读与 Redis 读缓存）往返不丢失。存量行与新回合中非子 agent 事件的两个字段为 NULL，语义等同"无身份"的现行为。
openspec/specs/service-roles/spec.md:61:`api` 与 `agent` 角色 SHALL 从同一个 `-d`/`--data-dir` 派生 `data`、`logs`、`skills`、`tools`、`skills-market` 五类落盘位置，并连接同一份 MySQL、Redis 与共享 POSIX 文件系统存储；两角色之间不存在数据面隔离，三层持久化、xizhi 工作空间工具、executor 沙箱与 Landlock 策略的行为均与单进程时一致。该共享 POSIX 文件系统默认为本地磁盘；当配置为共享模式（见 `workspace-shared-storage`，实现为 MinIO 支撑的 JuiceFS 挂载）时，`data` 子树 SHALL 由 operator 在进程启动前挂载就绪，使跨机器的 `api`/`agent` 实例读写同一份 per-user 数据；`skills-market` 子树不参与该共享模式检查，由 operator 在每台主机各自同步维护（同 `tools` 约定）。当 `skill_market.url` 启用时，`api` 角色 SHALL 为 skills 列表端点构造市场客户端（仅 HTTP 客户端装配，不引入 orchestrator/OpenAI 依赖），`agent` 角色 SHALL 为 luban 工具与 executor 沙箱构造同一客户端。
openspec/specs/service-roles/spec.md:69:- **THEN** 两者连接配置中同一 MySQL 与 Redis；agent 角色写入的 turn 结果可被 api 角色读取
openspec/specs/service-roles/spec.md:117:- **THEN** 标题生成由 `agent` 角色进程中的 `TitleService` 异步触发并写入 MySQL，不依赖 `api` 角色进程
openspec/specs/result-provenance/spec.md:299:`cite_sources` 的 assistant tool_call 和规范化 tool result SHALL 带 `internal` 标记进入既有 run 事件流，并通过现有 round-final batch 写入 `tool_calls`；这些工具事件 SHALL NOT 下发给客户端。历史消息接口 SHALL 省略 cite_sources 的占位行。系统 SHALL NOT 为引用新增独立 MySQL 消息类型、SSE 事件、Redis key 或数据库表。
openspec/specs/result-provenance/spec.md:301:后续历史重建 SHALL 将引用工具对作为普通模型 transcript 重放，最终回答中的 Markdown 作为 assistant 正文保留。来源台账 SHALL NOT 跨 turn 重建；旧 turn 的工具结果即使仍在 MySQL 中，也不能在后续 turn 被 `cite_sources` 当作本轮来源使用。
openspec/specs/session-context-usage/spec.md:5:定义普通会话最近已持久化 turn 的上下文观测查询：从 MySQL turn_usage 读取当轮 provider 用量与保存的窗口/输入预算，返回非负剩余量和明确的 run/time 时点，不依赖 Redis 或实时模型上下文重建。
openspec/specs/session-context-usage/spec.md:42:- **THEN** 接口根据 MySQL 返回同样的 durable 快照
openspec/specs/turn-run-lifecycle/spec.md:188:turn 到达终局时系统 SHALL：先在 turn goroutine 内完成终局消息批次持久化（见 Session 单活动 run 互斥的时序要求，可含有界同步 drain 使 MySQL 在 claim 释放前持有该批），再将终态写入 meta、释放 session 认领、在固定保留窗口（60 秒）后清理 run 的事件日志与 meta（崩溃残留时由 1 小时基准 ±10% 抖动的 TTL 兜底）。进程优雅关闭时 SHALL 在有界时间内取消全部运行中 turn（各 turn 走 interrupted-turn 持久化路径），且停机等待 SHALL 覆盖各 turn 的终局持久化完成——不得依赖固定 sleep 启发式估测持久化 goroutine 的完成。
openspec/specs/turn-run-lifecycle/spec.md:195:#### Scenario: 终局 drain 保证 MySQL 可见性
openspec/specs/turn-run-lifecycle/spec.md:198:- **THEN** 系统执行一次有界（`turnEndDrainTimeout` = 5s）同步 drain，使该批在 MySQL 中落地
openspec/specs/llm-raw-capture/spec.md:5:将每次 LLM 调用的原始请求/终态响应或错误 payload 作为默认常开、不阻塞主路径的观测旁路，留存实发全量请求 JSON、缝合响应、错误 body 及上下文关联信息（trace/session/user/agent），用于网关/模型行为问题的事后排查与回放。新记录由 `session-audit-logging` 按配置写入本地 JSONL 或 Doris 4.1.0；历史 MySQL `llm_raw_log` 表不挂会话外键、永不自动清理，并保留旧部署写入的历史 SSE chunk 行。
openspec/specs/llm-raw-capture/spec.md:13:同一调用的事件 MUST 共享 `call_id` 与 turn 内 `call_seq`，并携带 `trace_id`、`session_id`、`user_id`、`agent`、适用的 agent run/round/step、`model` 和调用 `purpose`。事件顺序由统一 `event_seq` 确定；新事件不再依赖旧 MySQL 的 `frame_index` 或进程级 `seq` 进行回放。捕获与持久化可靠性 SHALL 遵循 `session-audit-logging`，不得因存储后端变化补造未发生的终态。
openspec/specs/llm-raw-capture/spec.md:39:`llm_response` 事件的 `response_json` MUST 为由流式分片缝合重构的完整响应等价 JSON，保留聚合结构（内容、tool_calls、finish_reason、usage、reasoning 及网关扩展字段）；`llm_error` 保存完整错误 payload。local JSONL 与 Doris `STRING` 字段 MUST NOT 压缩或截断这些全文（图片字段级脱敏不属于截断）。系统 MUST NOT 产生新的 chunk 事件；历史 MySQL `kind=chunk` 行 SHALL 继续按旧结构读取。
openspec/specs/llm-raw-capture/spec.md:58:- **WHEN** 运维查询旧 MySQL `llm_raw_log` 中的历史 chunk 行
openspec/specs/llm-raw-capture/spec.md:91:The historical requirement name “error row” refers to the legacy MySQL representation; new deployments store the same terminal semantics as a session audit event in the selected backend.
openspec/specs/user-interaction-tools/spec.md:191:两类工具的调用和结果 SHALL 通过现有 round-final batch 写入 tool_calls。交互事件本身 SHALL NOT 生成额外 MySQL 用户/assistant 消息，也 SHALL NOT 在 MessagesToAgentMessages 中变成 token、tool result 或用户正文。长期历史 SHALL 能通过工具 name、arguments 和规范化 result 还原已接受的问题与建议。
openspec/specs/turn-cost-tracking/spec.md:31:`turn_usage` 的写入 SHALL 作为独立调用执行，SHALL NOT 与消息持久化共事务（消息批次自 Redis-first 改造后不再存在同步 MySQL 事务；即便消息仍处于入库队列中，usage 行也可独立先行落地）。usage 写入失败 SHALL NOT 影响消息持久化（usage 是观测数据，消息是业务数据，优先级不同）。
openspec/specs/turn-cost-tracking/spec.md:35:- **THEN** `turn_usage` 行通过独立的 `SaveTurnUsage` 调用写入 MySQL，其时序与消息 flusher 的异步入库互不依赖（usage 行可能先于消息行落地）
openspec/specs/turn-artifact-format-selection/spec.md:70:MySQL 用户消息、Redis canonical history、标题生成、memory recall/capture、真实用户消息内容及 durable 历史重建 SHALL 继续使用未修改的原始 `content`。格式块只存在于 cache-only runtime-status 内容和实际 LLM 请求捕获中。完整请求预算、current-status 保守测量和 compaction 状态开销预留 SHALL 覆盖实际格式块，并使用与最终请求一致的消息顺序。
openspec/specs/turn-artifact-format-selection/spec.md:77:- **AND** MySQL/Redis canonical 用户行、标题与记忆路径只接收“生成季度报告”
openspec/specs/user-llm-token/spec.md:10:系统 SHALL 在 MySQL `user_llm_credentials` 表中为每个用户保存至多一行 LLM API token（`user_id` 为主键），token 以明文存储。保存操作 SHALL 幂等覆盖旧值并刷新 `update_time`；删除操作 SHALL 使该用户回退到全局 `openai.api_key`，删除不存在的行 SHALL 视为成功。
openspec/specs/session-audit-logging/spec.md:225:Doris DDL MUST NOT 配置历史分区自动 drop、TTL 或正式日志清理任务，不得建立会话外键。DDL MUST NOT 混入现有 MySQL sequential migrations。
openspec/specs/session-audit-logging/spec.md:307:新能力 SHALL 只接管观测与取证日志。`messages`、`tool_calls`、`turn_usage` 的写入、查询、缓存、会话删除和权威 JSON 形状 MUST 保持不变，历史 MySQL `llm_raw_log` MUST 保留且不得自动清理或强制回填。
openspec/specs/workspace-api/spec.md:233:- **THEN** 系统不在 MySQL 写入任何归档记录（文件无源表），仅从文件系统移除
openspec/specs/context-compaction/spec.md:5:Define the context-compaction capability: when conversation context pressure reaches 80% of the request-selected catalog entry's `max_context_tokens` window, the compressible middle history is condensed into a structured checkpoint summary (first message and recent tail preserved) so long sessions never grow unbounded into the provider's hard window limit. Covers trigger conditions and authoritative measurement, range selection with tool-pairing boundaries, summary generation, compaction record storage (MySQL + Redis cache + session flag), stitched model context, the mid-turn pause-compact-continue flow, idempotent persistence, and best-effort failure degradation — with the display path untouched.
openspec/specs/context-compaction/spec.md:135:The system SHALL persist the compaction mark on the session row (`context_compacted`) set to 1 after the compaction record is inserted and the Redis cache is written, in that order. The flag SHALL never be reset to 0. When the flag is 1 but no compaction record is recoverable from Redis or MySQL, the system SHALL fall back to full-history context and MUST NOT fail the turn.
openspec/specs/context-compaction/spec.md:146:- **WHEN** the flag is 1 but both the Redis key and the MySQL record are unavailable
openspec/specs/context-compaction/spec.md:150:The system SHALL cache the latest compaction record under `compaction:{session_id}` with the same TTL family as `msgs:{session_id}`. A new compaction SHALL overwrite the key. On cache miss the system SHALL read the latest MySQL row and backfill the cache. Session deletion SHALL clear the key.
openspec/specs/context-compaction/spec.md:154:- **THEN** no MySQL read occurs for the compaction record
openspec/specs/context-compaction/spec.md:156:#### Scenario: Cache miss backfills from MySQL
openspec/specs/context-compaction/spec.md:158:- **THEN** the latest MySQL row is read and written back to the cache before stitching proceeds
openspec/specs/context-compaction/spec.md:187:Messages persisted by a mid-turn flush SHALL carry deterministic client message ids (`{trace_id}:{msg_index}`), and the turn-end batch save SHALL generate the same ids for the same messages so the MySQL unique index collapses duplicates. When a mid-turn flush occurred, the turn-end Redis dual-write SHALL push only the messages appended after the flush point.
openspec/specs/context-compaction/spec.md:189:#### Scenario: MySQL deduplicates re-saved messages
```
