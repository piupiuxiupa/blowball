## Context

交互 turn 在 `pkg/turn/executor.go` 中通过 `context.WithCancel(context.Background())` 脱离 HTTP 请求运行。手动取消、优雅停机和定时任务超时都复用该上下文及已有的部分输出持久化、终态写入和 session 释放路径。run 心跳只证明 drainer 存活并续期 TTL，不代表 agent 主流程有进展。

## Goals / Non-Goals

Goals:

- 为每个普通交互 running turn 提供默认两小时、可配置的总时长兜底。
- 超时时停止遵守 context 的模型调用与工具执行，保留部分输出并释放 session。
- 给在线客户端友好提示，并将同一提示持久化，刷新后仍可看到。
- 不改变手动取消、排队和定时任务的既有语义。

Non-goals:

- 不限制 session 对象本身的存续时间，也不把同一 session 的多个 turn 合并计时。
- 不计算 queued 状态的等待时长。
- 不新增进程隔离或强杀完全忽略 context 的第三方代码。
- 不新增 run 终态或 SSE 事件类型，不改变定时任务的 `TASK_TIMEOUT` 规则。

## Decisions

### D1：配置位于 `messages.max_turn_duration`

该配置属于 agent 的消息执行入口，与输入上限和队列准入并列。使用 `*time.Duration` 区分省略与显式值：省略返回 `2h`；显式正值生效；显式 `0` 或负值拒绝加载，避免误关闭安全兜底。API 角色配置出现该字段时按 agent 独占字段拒绝。

`turn.Executor` 自身也使用两小时默认值，避免手工装配时意外失去兜底；agent 生产装配通过链式 `WithMaxTurnDuration` 传入解析后的值，避免修改现有构造函数的大量测试调用点。

### D2：在 turn 根上下文上使用带原因的 deadline

普通交互 turn 使用 `context.WithTimeoutCause`，cause 为包内 `errTurnTimeout`；scheduled source 保持 `context.WithCancel`。deadline 在现有 detached turn context 创建点启动，即 running 状态发布之后，因此不含历史准备和排队等待。

使用 context cause 而不是由 agent 循环自行计时，可以覆盖模型、工具、compaction 和 orchestration，并可靠区分自动超时与手动取消。正常终局调用 cancel 会停止计时器。

### D3：超时提示走现有运行事件流和持久化批次

orchestrator 返回后，若 `context.Cause(turnCtx)` 是 `errTurnTimeout`：

1. 构造 `stream.AgentErrorEvent(stream.AgentConfucius, friendlyMessage, "turn_timeout")`。
2. 用 `hub.SendCtx(saveCtx, event)` 写入外层 run hub。`saveCtx` 不受已取消 turn context 影响；缓冲区满时等待 drainer 腾出空间，不得丢弃唯一的在线/恢复提示。Drainer 将其追加到 Redis 事件流，在线 SSE 因而可见。
3. 将同一事件追加到 adapter 返回的 `events`，再走既有 `BuildRoundFinalBatch`；现有 `event_type=agent_error` 持久化因此保留相同提示内容。历史消息沿用现有字段，不持久化 SSE 的 `meta.error_code`，也不增加数据库列。

提示固定为：`本次处理已超过配置的最长运行时间，系统已自动停止。你可以发送新消息，让我基于已有进度继续。`

不合成额外 `done`：超时仍按取消处理，订阅者收到 `agent_error` 后由既有 terminal-status 路径关闭。手动取消和进程停机不追加该事件。

### D4：超时复用 cancelled 终局，但保留可观测差异

终局状态映射在原有 `context.Canceled` 判断之外识别 `errTurnTimeout`，写 `run.StatusCancelled`。日志使用专门的超时 WARN，并携带配置时长；部分输出按 interrupted 持久化。正常终局停止 deadline，不产生提示。

### D5：保持协作式取消边界

LLM 流、registry 工具和子 agent 通过既有 context 传播收到取消。完全忽略 context 的外部代码无法在当前进程内强杀；本次与手动取消保持一致，不承诺对此类代码的强制终止。

## Alternatives

- **Redis TTL / 后台扫描器**：会把崩溃清理与业务超时耦合，且活跃心跳会续期；不采用。
- **agent 循环内计时**：无法完整覆盖工具和 orchestration，并需要修改多个 agent；不采用。
- **新增 `timeout` run 状态或 SSE 事件**：扩大 API 和前端契约，而现有 cancelled + agent_error 已能表达；不采用。
- **只在线提示、不落库**：刷新后丢失提示，不符合友好提示的用途；不采用。

## Risks / Trade-offs

- 默认从“不限时”变为两小时，这是本次有意行为变更。
- 超时与正常终局同时发生时，以 context cause 判定；已到 deadline 的未完成 turn 显示超时提示。
- 超时事件在 orchestrator 返回后发送；若外部代码永久忽略 context，提示也无法完成收尾，这与协作式取消边界一致。

## Testing Strategy

按仓库约定，先完成本功能的全部实现与测试代码，再统一运行测试。覆盖配置默认/自定义/非法值与角色归属、交互超时的事件流和持久化、手动取消不提示、正常完成不提示、scheduled source 不使用该交互 deadline。最后运行 `make test`、`make lint`、严格 OpenSpec 校验与 diff 检查。

## Migration Plan

无需数据库或 API 结构迁移。配置可保持省略以取得两小时默认值；需自定义时发布 agent 的完整 YAML 并重启 agent。Nacos 不热更新。回滚旧二进制前移除 `messages.max_turn_duration`，因为旧配置加载器会拒绝未知 key。

## Open Questions

无。
