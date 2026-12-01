## Context

任务会话由 `scheduled_sessions`、`scheduled_messages`、`scheduled_tool_calls`、标题、usage、压缩、子 Agent 和附件表组成，普通会话使用对应的非 scheduled 表组。现有 `ScheduledSessions` 只暴露列表、读取和删除，普通端点对 scheduled ID 返回 404，任务会话没有自由发送消息入口。

转换必须保留这套 source-bound 边界，同时生成一份可由现有交互 turn 引擎继续写入的完整副本。两类会话还共享 `msgs:{session_id}` 和 `compaction:{session_id}` 等缓存键，因此源会话与副本不能复用同一 session ID。

本变更主要影响 API 装配、handler/service、MySQL 和附件文件。Scheduler 继续拥有 occurrence/execution facts；workspace 与 artifact 版本本来就是用户级共享状态，不属于会话复制范围。

## Goals / Non-Goals

**Goals:**

- 为已停止且归属当前用户的任务会话提供显式、可重试的转换端点。
- 保留源任务会话及 occurrence 历史，新正式会话获得独立 UUID 和独立生命周期。
- 复制后续 turn 所需的全部持久化上下文，而非只复制可见的用户/助手文本。
- 保证消息自增 ID 变化后，压缩边界和附件消息引用仍指向正确的新行。
- 用数据库唯一约束收敛重复及并发转换，不产生重复正式会话或半提交数据库状态。
- 转换后完全复用普通会话历史、发送、取消、删除和缓存路径。

**Non-Goals:**

- 不开放向 scheduled 会话直接发送消息，不修改 occurrence，不提供手动重跑。
- 不移动或删除源会话，不把源 task/occurrence/run 身份写入普通会话的任务字段。
- 不复制 Redis run claims、事件流、消息队列、runtime status 或源缓存。
- 不复制 workspace/artifact 版本，不继承 scheduled 资源版本或执行守卫。
- 不把历史任务模型固定到正式会话；后续 turn 仍按普通请求选择模型。
- 不实现独立 frontend 仓库中的 UI；本变更只提供后端和 HTTP 契约。
- 不为进程崩溃留下的无登记临时附件目录新增全局清理任务。

## Decisions

### D1：使用保留源的副本转换，而非移动或原地改类

新增 `POST /api/v1/scheduled-sessions/{session_id}/convert`，成功响应统一为 HTTP 200 和 `{"session_id":"<new-id>"}`，首次与重复转换使用相同响应形状。

源会话仍在 scheduled 列表和历史接口中只读；副本出现在普通会话列表，并由普通消息端点接收后续 turn。普通会话的 `SessionSource` 仍是 `interactive`，来源映射不代表其当前存储来源。

备选“移动并删除源会话”会破坏任务历史的可读性，也把转换与删除/归档耦合；备选“原 ID 原地改类”会撞上共享缓存键和瞬态 run 状态，均不采用。

### D2：用普通会话上的可空来源字段实现持久幂等

在 `sessions` 增加 `converted_from_scheduled_session_id CHAR(36) NULL` 及唯一索引，多个 NULL 仍允许普通新建会话。该字段不引用 scheduled 表，不建立跨表组 FK，避免任一方向删除受到限制。

`sessions_deleted` 同步增加对应普通字段，删除归档复制该值，但不给归档表加唯一约束。这样正式副本删除后，live 唯一约束释放，可从仍存在的源会话生成新副本；历史归档仍保留转换来源。

转换流程先在事务内验证源会话及 owner，再查询 live 来源映射：

- 已有映射：直接返回已有正式 session ID，不追加源会话此后可能新增的内容。
- 无映射：生成 UUID v7，完成首次复制并写入映射。
- 并发唯一冲突：回滚本事务，按源 ID + owner 回查胜者并返回；不得返回 500 或第二个副本。

唯一冲突回查若发现资源不属于当前用户，按 404 处理，不泄露映射。

### D3：复用执行停止证明，首次复制 fail-closed

转换服务复用 scheduled 会话删除所使用的 execution-fact guard。首次复制前，运行中、`uncertain`、`hold` 或其他无可靠停止证明的状态返回 409，错误码沿用 `EXECUTION_STOP_NOT_PROVEN`，消息改为转换语义，不改变删除端点现有文案。

guard 读取失败不得退化为“假定停止”，不得开始复制。重复转换只返回已存在副本，不刷新快照，因此不重新复制一个正在变化的源。

源不存在、普通 ID 或跨用户 ID 均返回 404，且在 owner/source 验证前不得读取消息缓存或写入任何目标资源。

### D4：数据库复制由一个窄跨源事务完成

在 raw MySQL store 上增加专用转换方法，由独立 conversion service 使用；不给 `ScheduledSessionStore` 增加普通表写权限，也不增加“查无后跨表”的通用读路径。

事务按以下顺序执行：

1. 锁定并复核 scheduled 源行、owner 和 live 转换映射。
2. 创建普通 session，root trace 使用本次转换请求，`create_time/update_time` 表示副本创建时间；复制 `context_compacted` 和来源映射，不携带 task/occurrence/run 字段。
3. 按源 `(msg_time,msg_index,id)` canonical 顺序复制消息，保留 `msg_time/msg_index/role/event_type/status/content/attachments_json/reasoning_content/trace_id/client_msg_id/run_id/agent_instance_id`，目标 `session_id` 使用新 UUID。
4. 复制 tool calls、标题、turn usage、子 Agent instances/runs 和附件登记；带数值自增主键的各表由目标表生成新主键，稳定字符串 ID（如 tool_call_id、agent_instance_id、sub-agent run_id）保持原值。附件 UUID 同样保留，以维持 `attachments_json` 引用，文件由新 session 目录隔离。
5. 复制 compaction checkpoint，按下一决策重写消息引用。
6. 任一读取、映射、校验或写入失败都回滚整个事务，源表不变，目标不留半份会话。

转换是低频管理操作，消息复制优先采用能可靠取得每个新 ID 的实现，而不是依赖 nullable `client_msg_id` 或批量插入 ID 连续性猜测。usage、compaction 和子 Agent 行按原自增 ID 顺序写入，以维持各表现有 latest-wins 查询语义。

### D5：显式维护旧消息 ID → 新消息 ID 映射

每次插入目标消息后记录 `old scheduled_messages.id → new messages.id`。该映射至少用于：

- `scheduled_context_compactions.boundary_msg_id` → `context_compactions.boundary_msg_id`；
- 非空 `scheduled_attachments.message_id` → `attachments.message_id`。

`boundary_msg_index` 与 `boundary_msg_time` 原样复制，并与新 ID 一起命中同一目标消息。映射缺失或指向他行必须使转换失败并回滚，不能依赖 stitch 的“退回完整历史”降级，因为那会静默改变后续模型上下文。

消息列表展示与历史重建继续使用复制后的 `attachments_json`、tool_call_id、trace_id 等 canonical 字段；旧数据库自增 ID 不进入缓存 cursor 或公开转换响应。

### D6：附件文件先于数据库提交准备，失败不留正式副本

附件 bytes 位于 `data/{user}/attachments/{sourceSession}/`，目标必须使用新 session 目录，不能只复制数据库登记。无附件时完全跳过文件阶段。

首次转换在数据库写入前读取源附件元数据并把文件复制到本次预分配的新 session 目录；文件缺失、读取或写入失败则不开始数据库复制。数据库事务确认回滚或并发竞争失败时，清理本次新建的目标目录，绝不触碰源目录。

`Commit` 返回错误不能单独证明回滚：网络中断或取消可能发生在服务端已提交之后。提交错误路径先对目标主键做短超时、去取消的锁定回查；目标与来源映射均匹配时返回已提交副本并保留文件，存在其他胜者时按普通竞争失败清理，确认两者均不存在时才按回滚清理。若回查本身失败，返回 `ErrScheduledConversionOutcomeUnknown` 并保留文件，重试可通过持久映射收敛，不能在疑似已提交时删除附件。

进程在文件准备后、数据库提交前崩溃，或提交结果与回查均不可读，可能留下无登记目标目录，这属于可人工清理的 orphan；相反顺序（先提交数据库再复制文件）会留下对外可见但附件断链的正式会话，因此不采用。源会话删除与转换并发时，任一失败路径都不得产生半份正式数据库状态。

### D7：缓存与运行态完全分离

新 UUID 天然隔离 `msgs:`、`session:`、`compaction:` 等键。转换成功后不复制源缓存，也不把源缓存内容改名；目标首次普通历史/turn 读取按现有 MySQL read-through 规则重建。

不创建目标 run claim、queue、event stream 或 runtime status，目标没有 generating 状态。源 Redis 键和运行事实不变。后续目标 turn 生成新的 trace/run/client_msg_id 序列，历史消息中的原 run/trace 只作为历史元数据保留。

### D8：workspace、artifact 和后续模型保持普通会话语义

最终回复中的 `blowball://workspace/<rel>` 链接和 file_versions 均按用户及 workspace path 解析，因此不复制、不改写。新 turn 使用当前用户的普通 workspace 和工具权限，不继承任务 occurrence 的 `.cron` 资源快照。

转换响应只需新 session ID；前端已经能从源详情得到历史实际模型并决定是否预选。后端不在 session 上保存模型，也不在无参数请求中强制复用历史模型。

### D9：API 错误映射保持现有约定

- 未认证：401，由现有 JWT middleware 处理。
- 缺失、错误来源或跨用户：404 `NOT_FOUND`。
- 无停止证明：409 `EXECUTION_STOP_NOT_PROVEN`。
- guard、数据库或文件失败：500 `INTERNAL`，不泄露 SQL、路径或执行细节。

路由挂在 API partition 的 authenticated scheduled-sessions 组；Agent partition 不新增转换或 scheduled 发送路由。OpenAPI 是权威契约，更新后同步 frontend 并运行其生成命令。

## Risks / Trade-offs

- [完整副本事务可能较大、持有数据库锁较久] → 转换仅限已停止会话且为低频显式操作；按稳定顺序写入，不为大会话引入异步任务系统；通过真实数据库测试覆盖锁等待与回滚。
- [消息 ID 重映射遗漏会静默破坏压缩后的上下文] → 将映射缺失定义为硬错误；增加带多次 compaction、工具对和附件的端到端后续 turn 测试。
- [MySQL 与文件系统不能共享原子事务] → 文件先准备、数据库后提交、失败清理目标；接受并记录极端崩溃下的无登记目录，不让数据库暴露断链副本。
- [并发转换、删除或重试可能造成竞争] → owner/source 事务复核、live 唯一索引、冲突回查和源行锁共同收敛；测试两个并发转换只返回一个 ID。
- [复制历史 run_id 可能让客户端误以为旧 SSE 流属于新会话] → 不复制任何 run 状态，普通 active-run 发现只看新 session 的 claim；历史 run_id 仅作消息元数据。
- [副本与普通新建会话的时间语义不同可能影响排序] → root 创建/更新时间为转换时刻，历史消息时间保持原值，确保新副本立即可见且消息顺序不变。
- [归档增加字段可能漏改删除 SQL] → migration 同时更新 live/deleted 结构，删除测试验证来源字段归档且 re-convert 不受归档唯一约束影响。

## Migration Plan

1. 使用下一个可用序号新增 migration；若与另一变更并行，合入时重新编号，保持顺序唯一。
2. 对 `sessions` 和 `sessions_deleted` 增加可空来源字段，只对 live `sessions` 建唯一索引；存量行均为 NULL。
3. 部署包含事务转换与新路由的 API；普通 Agent 可滚动升级，新增 nullable 列不改变旧读写语句。
4. 更新 OpenAPI 和 frontend 客户端，再开放 UI 转换入口。
5. 验证首次转换、重复/并发转换、活动态 409、跨用户 404、压缩后续 turn、附件与删除归档。
6. 回滚时移除新路由并恢复旧 API/前端；已生成副本是合法普通会话，继续可用。保留新增列和 Redis/文件现状，不执行破坏性 down migration。

## Open Questions

无。转换保留源、单副本幂等、停止守卫和完整上下文复制均已在探索阶段确定。
