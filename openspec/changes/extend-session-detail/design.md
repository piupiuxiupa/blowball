## Context

`model`、`reasoning_effort`、`output_format` 是 `POST /api/v1/sessions/:session_id/messages` 的按请求参数。请求通过校验后，原始值只存在于内存和有 TTL 的 Redis 结构里（`QueueEntry` 的 `RequestedModel`/`RequestedEffort`、run meta）；durable 层面只有解析后的模型名落在 `turn_usage.model`，思考等级和产物类型没有任何落脚点。

前端因此无法在打开或切换会话时恢复选择：模型与思考等级是全局临时状态，产物类型是输入框组件状态，刷新即丢失。上下文用量则相反——它已经持久化在最新一条 `turn_usage` 里并由 `GET /api/v1/sessions/:session_id/context-usage` 读取，只是不随会话详情一起返回。

`GET /api/v1/sessions/:session_id` 目前返回 `sessions` 行（`GetSessionByID`）、标题和 Redis 活跃 run 认领，响应是列表条目的超集。交互 turn 的三条启动路径（HTTP 快路径、队列 pump、无互斥降级路径）都汇合在 `handler.startTurn`；定时任务直接调用 `pkg/turn.Executor`，不经过它。

约束：

- `turn-artifact-format-selection` 与 `per-request-model-selection` 已规定省略参数时的默认（`auto` / `default_model`），并明确禁止从上一 turn 或会话级配置继承。
- api 角色提供详情读取，agent 角色提供消息发送；两者共享同一个 MySQL。
- 迁移在存量数据库上手工执行；`GetSessionByID` 位于 `POST /messages` 归属校验等热路径。

## Goals / Non-Goals

**Goals:**

- 持久记录每个普通会话最近一次启动的 turn 所携带的原始请求选择。
- 让 `GET /api/v1/sessions/{session_id}` 一次返回该选择和最近持久化 turn 的上下文快照。
- 保持 turn 管线、会话列表、独立上下文端点和定时任务会话的行为不变。

**Non-Goals:**

- 不让服务端在请求省略参数时沿用会话上次的模型、思考等级或产物格式。
- 不在 `sessions` 上保存上下文用量的副本，不新增或修改 `/context-usage` 的契约。
- 不为会话列表条目增加模型或上下文字段。
- 不给 `scheduled_sessions` 增加列，不改变定时任务的执行或会话转换。
- 不回填存量会话的选择。
- 不包含前端改动；选择器恢复与改用详情内 `context_usage` 属于 `blowball-frontend` 仓库的独立提案。

## Decisions

### D1: `sessions` 上三个可空标量列，而不是 JSON 列或按 turn 的台账

新增 `last_model VARCHAR(128) NULL`、`last_reasoning_effort VARCHAR(16) NULL`、`last_output_format VARCHAR(8) NULL`，`NULL` 表示该参数未指定。长度分别对齐 `model_catalog_entries.name` 与 `model_catalog_settings.default_reasoning_effort`。`sessions_deleted` 同步加这三列。

三个值都有封闭取值域且只会整组覆盖，类型化列与 `context_compacted`、`converted_from_scheduled_session_id` 的既有做法一致。仓库只在真正无结构的数据上使用 JSON 列（`usage_json`、`tools_json`、`attachments_json`）。

备选方案：

- 单个 JSON 列：没有带来校验或查询收益，归档与排查更困难。
- 按 turn 的台账（给 `turn_usage` 增加 effort/format 列，读取最新行）：`turn_usage` 只在有 usage 的 turn 才有行，写入发生在 turn 结束且失败不回滚，运行中的 turn 不可见，还会把请求属性混进成本观测表。若将来需要"每条消息用的是哪个模型"，应另立提案。
- 不加列、从 Redis 恢复：队列条目与 run meta 都有 TTL，不能作为展示状态的来源。

### D2: 记录原始请求轴，不记录解析值

镜像记录的是请求里 `model` / `reasoning_effort` / `output_format` 的值：`modelselect.Resolve` 会先对前两者做 `TrimSpace`，镜像按同一口径取 trim 后的值；省略、空串和 `auto` 统一记为 `NULL`。`output_format` 在准入时已被 `ParseOutputFormat` 规范为封闭集合或空。

理由：

- 镜像是展示状态，恢复选择器之后发出的下一个请求，必须与不刷新时本会发出的请求完全一致。若记录解析值，恢复会把"省略"变成"显式"，旧会话从此钉在上次解析出的模型与思考等级上，不再跟随部署默认（思考等级还影响成本）。一个只读功能不应自己改变请求行为。
- 与现有设计同构：`QueueEntry.RequestedModel`/`RequestedEffort` 保存的就是原始轴，pump 用它们重新解析；解析值是（原始轴，目录快照）的函数，不应被固化。

代价是详情不直接说明"实际用了哪个模型"。需要时 `context_usage.model` 给出最近持久化 turn 的解析模型，`GET /api/v1/models` 给出当前默认。

### D3: 唯一写入点是 `handler.startTurn` 注入的 `BeforeRun`，在后台 turn 启动前写

`handler.startTurn`（`pkg/handler/turn_adapter.go`）是三条交互启动路径的汇合点，定时任务不经过它，因此 `scheduled_sessions` 不需要列，执行器也无需感知来源。它通过 `turnexec.Request.BeforeRun` 把同步写入注入 `Executor.Start`；钩子位于所有启动拒绝检查之后、turn goroutine 启动之前，只有真正启动的 turn 才会更新镜像。

这样放置的原因：

- 会话 claim 保证正常情况下同一时刻只有一个启动者，而 `BeforeRun` 保证镜像写完后后台 turn 才能运行、结束并释放 claim：旧 turn 不会在新 turn 写入后迟到回写。镜像也不会与队列中尚未启动的条目错位：`generating: true` 时，返回的选择与 `run_id` 属于同一轮。
- 不破坏 `Executor.Start` 在 shutdown 检查点之前"没有 durable 写入"的约定；启动被拒绝的 turn 不更新镜像。

备选方案：

- 准入成功后在请求 goroutine 写：排队条目的选择立刻可见，但它与 `generating: true` + `run_id` 指向的运行中 turn 不一致，且两个并发准入之间存在乱序覆盖窗口。
- 写在 `Executor.Start` 内部：定时任务共享该函数，需要按来源分叉，而且 `turnexec.Request` 只带解析后的 `Selection`。
- 随 turn 终局的 usage 一起落库：运行中的 turn 不可见，刷新后选择器显示的是上一轮的值。

pump 路径必须补一处数据：`turnRequestFromQueueEntry` 目前只把原始轴当作局部变量用于重新校验，返回的 `turnRequest` 不带 `requestedModel` / `requestedEffort`。不补的话，每个排队后启动的 turn 都会把镜像写成"未指定"。legacy 队列条目（`RequestedModel == nil`）沿用现行口径，把 `entry.Model` / `entry.Selection.Effort` 当作显式值。

写入是尽力而为：使用 `context.WithoutCancel(ctx)`，失败只记 WARN，不重试，不影响 turn。

### D4: 镜像只读，turn 管线不消费

`SendMessage`、队列 pump 和 `modelselect` 都不读取这三列；`model.Session` 上的新字段只由 `GetSession` 的响应 DTO 使用。省略参数的请求继续按既有默认解析。

备选方案是会话级缺省继承：它会改变省略参数的现有客户端的行为，需要改写两份 spec 的默认条款，还要定义目录漂移时的回退规则和队列重解析语义，收益只是前端可以不传参。本变更只在新 capability 中用场景钉死"不从镜像继承"，不修改那两份 spec。

### D5: 详情内嵌上下文快照，同一读取、同一形状，不加列

`GetSession` 在归属校验之后调用现有的 `sessSvc.GetContextUsage`，把 `available` 与快照字段作为嵌套的 `context_usage` 返回。嵌套块不重复 `session_id`。`turn_usage` 仍是唯一来源，转换副本和存量会话自动正确。

内嵌读取失败（存储错误或 `usage_json` 解码失败）时，记 WARN 并省略 `context_usage` 块，详情本身仍返回 200。不返回 `available: false`，因为那是对"最新行不完整"的确定结论。详情端点会被前端在 `generating` 期间按 1.5 秒间隔轮询，不应因观测性子读取失败而整体失败，优先级与"标题读取失败降级为空标题"相同。独立端点 `GET .../context-usage` 的契约不变，解码失败仍返回 500。

备选方案是在 `sessions` 上冗余上下文列：那是第二份可能不一致的副本，还需要处理转换复制、存量回填，并改写 `session-context-usage` 的"只读最新 `turn_usage`"条款。单会话读取只多一次索引查询，而列表不需要这些值，所以不采用。

usage 写入先于释放 claim 的 `Finalize`，所以 `generating` 翻为 false 时，同一响应里的快照通常已是该轮终值。但 usage 写失败只记 WARN、进程也可能在落库途中崩溃，因此这不作为契约保证。

### D6: 读取路径与目录漂移

三列进入 `GetSessionByID` 的 SELECT，`model.Session` 增加三个 `*string` 字段（`json:"-"`），由 `GetSession` 的响应 DTO 显式映射；`GetScheduledSessionByID` 与列表查询不变。

服务端原样返回存储值，不按当前目录快照校验或改写。存储的模型可能已被移除，条目也可能不再支持思考；校验属于客户端，选择器对不上目录时回落到默认。这样目录变更既不会让存量会话的详情读取失败，也不会悄悄改写记录。

备选方案是详情专用的读取以隔离未迁移故障：需要多一个 store 方法和一条查询。未迁移时的失败是响亮且一致的（Unknown column），按"迁移先行"的既有发布纪律处理即可。

### D7: 响应形状

```json
{
  "session_id": "...",
  "title": "...",
  "create_time": "...",
  "update_time": "...",
  "generating": false,
  "model": "glm-5.3",
  "reasoning_effort": "high",
  "output_format": null,
  "context_usage": {
    "available": true,
    "run_id": "...",
    "model": "glm-5.3",
    "context_tokens": 90000,
    "max_context_tokens": 200000,
    "input_budget_tokens": 159904,
    "remaining_tokens": 69904,
    "measurement_basis": "last_turn_provider_usage",
    "measured_at": "..."
  }
}
```

顶层三个字段与 `POST /messages` 的请求参数同名、同取值域：未指定时显式为 `null` 而不是省略，客户端可以直接把 `null` 映射回"默认"。`context_usage` 不可用时为 `{"available": false}`，读取失败时整块省略。

备选方案是再包一层 `selection` 对象，但没有信息增益。顶层 `model` 是原始选择，`context_usage.model` 是最近持久化 turn 的解析模型，两者靠命名空间区分，OpenAPI 描述写明。

### D8: 归档与 `update_time`

- `sessions_deleted` 同步加三列，并加入 `DeleteSession` 归档语句的列清单。`deletion-archive` 要求镜像表逐列一致，032 也是两张表同时加列。
- `sessions.update_time` 带 `ON UPDATE CURRENT_TIMESTAMP`。镜像的 UPDATE 显式写 `update_time = update_time`，保证它不会改变会话列表排序；排序时间仍只由既有的消息落库路径刷新，而 send-time 写入在同一时点已经刷新过它。
- `ConvertScheduledSession` 使用显式列名的 INSERT，副本的三列为 `NULL`：该会话还没有启动过交互 turn。转换代码不改。

## Risks / Trade-offs

- [未执行迁移就发布新二进制，`GetSessionByID` 报 Unknown column，消息发送与所有会话读取返回 500] → 迁移先于 api 与 agent 发布；列可空且纯 additive，回滚旧二进制无需处理。
- [pump 路径丢失原始轴，排队 turn 把镜像清成"未指定"] → `turnRequestFromQueueEntry` 补齐原始轴，并用队列测试覆盖"排队条目的选择在其启动后被记录"。
- [镜像写入失败，详情滞后一轮] → 尽力而为加 WARN，不重试不阻断；下一次启动自然纠正。
- [无互斥降级路径下两个 turn 并发启动] → 后写覆盖先写。它是展示状态，可以接受。
- [开启队列时排队条目的选择要等它启动才可见] → 接受，换取 `generating: true` 时选择与 `run_id` 同属一轮。
- [目录漂移，存储的模型或等级已不合法] → 服务端原样返回，客户端回落默认，读取路径不做校验。
- [详情在 `generating` 期间被高频轮询，每次多读一行 usage] → 单行索引读取；失败时降级为省略块。
- [最新 usage 行损坏时，每次详情读取都打 WARN] → 只发生在轮询或聚焦期间；独立端点仍返回明确的 500，便于定位。
- [`ON UPDATE` 子句隐式刷新 `update_time`，改变列表排序] → 镜像 UPDATE 显式保持 `update_time` 不变。

## Migration Plan

1. 在存量数据库上手工执行 `migrations/038_session_turn_selection.sql`；initdb 只在全新的 MySQL volume 上自动执行。
2. 迁移完成后再发布 api 与 agent。两个角色都经由 `GetSessionByID` 读取新列。
3. 存量会话的三列为 `NULL`，在其下一个 turn 启动时自动填充，无需回填。
4. 回滚：二进制可直接回退，旧代码不引用新列。若要撤销 schema，需先回退二进制，再按迁移文件尾部注释删除三列；镜像不是业务数据，丢失无影响。

## Open Questions

无。已确认采用只读镜像、原始请求轴、详情内嵌既有上下文快照，且范围限于单会话详情。
