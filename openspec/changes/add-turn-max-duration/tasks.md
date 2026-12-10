# Turn Maximum Duration Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 为普通交互 running turn 增加默认两小时的自动停止兜底，并提供实时且持久化的友好超时提示。

**Architecture:** 在 turn 根 context 上使用 `context.WithTimeoutCause`，通过 context cause 区分自动超时与手动取消。orchestrator 返回后，将同一个现有 `agent_error(turn_timeout)` 写入外层 run hub 和终局持久化事件列表，再复用 cancelled/interrupted 收尾。

**Tech Stack:** Go 1.26、标准库 context/time、现有 Redis run event stream、MySQL message persistence、OpenSpec。

**Spec:** `openspec/changes/add-turn-max-duration/design.md`；delta specs 位于本 change 的 `specs/`。

## Global Constraints

- 默认 `2h`；仅普通交互 running turn 计时，不含 queued 和 running 前准备。
- 显式 `0` 或负配置拒绝加载；不提供关闭兜底配置。
- 超时终态为 `cancelled`，部分输出按 interrupted 保存；手动取消和 scheduled turn 行为不变。
- 友好提示固定为 `本次处理已超过配置的最长运行时间，系统已自动停止。你可以发送新消息，让我基于已有进度继续。`。
- 不新增数据库迁移、HTTP 路由、run 状态或 SSE 事件类型。
- 按仓库约定，先完成本功能全部实现和测试代码，再统一运行测试，不在任务间交替测试。
- 不主动进行代码 review；最终只检查本次 diff、运行规定 gates，并创建一个 scoped commit。

## Review Focus

- 超时 context 已取消：提示必须通过不依赖该 context 的外层 hub 发送，并由 `TestExecutor_InteractiveTurnTimeout` 验证 run 事件流与持久化均有提示。
- 手动取消与超时同时发生：只能依据 `context.Cause(turnCtx)` 添加提示；由 `TestExecutor_ManualCancelHasNoTimeoutNotification` 验证普通手动取消。
- 正常完成后的计时器清理：由 `TestExecutor_NormalCompletionHasNoTimeoutNotification` 验证无超时事件，并由现有 goleak/race 覆盖检查生命周期。
- scheduled source 具有独立 deadline：由 `TestExecutor_ScheduledTurnIgnoresInteractiveMaxDuration` 验证交互配置不改变定时任务语义。
- 错误配置或错误角色：由配置测试覆盖默认值、自定义值、零/负值和 API 角色拒绝。

---

### Task 1: 配置解析与生产装配

**Files:**
- Modify: `pkg/config/config.go`（`MessagesConfig`、默认值、getter、校验及角色注释）
- Create: `pkg/config/turn_timeout_test.go`
- Modify: `pkg/turn/types.go`（Executor 时长字段、默认值与 setter）
- Modify: `pkg/handler/message_stream.go`（链式配置入口）
- Modify: `services/agent/agent.go`（传入解析值）

**Interfaces:**
- Produces: `func (m MessagesConfig) MaxTurnDurationValue() time.Duration`
- Produces: `const DefaultMaxTurnDuration = 2 * time.Hour`（`pkg/turn`）
- Produces: `func (e *Executor) SetMaxTurnDuration(d time.Duration)`
- Produces: `func (h *MessageStreamHandler) WithMaxTurnDuration(d time.Duration) *MessageStreamHandler`

- [x] **Step 1: 写配置测试**

覆盖省略返回 `2*time.Hour`、显式 `45m` 原样返回、显式 `0s`/负值报字段错误、agent 接受合法字段、API 角色拒绝 `messages.max_turn_duration`。

- [x] **Step 2: 实现配置与装配**

在 `MessagesConfig` 增加 `MaxTurnDuration *time.Duration` 和上述 getter；校验显式值必须为正。Executor 默认使用 `DefaultMaxTurnDuration`，setter 仅传值；handler 链式方法委托 setter；agent 在现有链式装配中传入 `cfg.Messages.MaxTurnDurationValue()`。

### Task 2: Turn deadline、友好提示与终局

**Files:**
- Modify: `pkg/turn/executor.go`（detached context 创建、orchestrator 返回后的提示、日志、interrupted 与终态判定）
- Create: `pkg/turn/timeout_test.go`

**Interfaces:**
- Consumes: Task 1 的 `DefaultMaxTurnDuration` 和 `SetMaxTurnDuration`
- Produces: `const TurnTimeoutErrorCode = "turn_timeout"`（`pkg/turn`）
- Produces: 包内 `errTurnTimeout`，作为 `context.WithTimeoutCause` 的 cause

- [x] **Step 1: 写 turn 生命周期测试**

使用等待 `ctx.Done()` 的可控 fake orchestrator 和毫秒级配置，验证：

1. `TestExecutor_InteractiveTurnTimeout`：`Result.Err` 为 `context.DeadlineExceeded`，`OnTerminal.Status=cancelled`；部分输出按 interrupted 保存；run store 含且仅含一个 `error_code=turn_timeout`、文案完全符合 spec 的 `agent_error`；MySQL fake 中的 `event_type=agent_error` 行保存相同提示内容；session 后续可重新认领。
2. `TestExecutor_NormalCompletionHasNoTimeoutNotification`：deadline 前完成，无该事件。
3. `TestExecutor_ManualCancelHasNoTimeoutNotification`：通过 run registry 取消，无该事件，仍为 cancelled。
4. `TestExecutor_ScheduledTurnIgnoresInteractiveMaxDuration`：使用同一 fake 服务的 scheduled 测试装配，在超过交互测试时长后正常完成，无该事件，既有 `OnTerminal` 仍执行。

- [x] **Step 2: 实现根 context deadline**

普通交互 source 使用 `context.WithTimeoutCause(context.Background(), configuredDuration, errTurnTimeout)`；scheduled source 保持 `context.WithCancel`。保留现有 trace/session/token 等 context value 注入与正常终局 cancel。

- [x] **Step 2: 实现超时通知和终局**

orchestrator 返回后检查 `errors.Is(context.Cause(turnCtx), errTurnTimeout)`。超时时构造规定的 `stream.AgentErrorEvent`，用外层 `hub.Send` 写入 run 事件流并 append 到返回 events；然后执行现有 hub close/drain/persist/finalize。超时记录专用 WARN 和配置时长，部分输出按 interrupted 保存，状态映射为 `run.StatusCancelled`。非超时路径不追加事件。

### Task 3: 配置示例与 API/OpenSpec 文档

**Files:**
- Modify: `services/agent/config.example.yaml`
- Modify: `api/openapi.yaml`（`SSEAgentError` 的错误码说明）
- Complete: `openspec/changes/add-turn-max-duration/{proposal.md,design.md,tasks.md,specs/**}`

- [x] **Step 1: 更新示例和契约说明**

在 `messages:` 中记录 `max_turn_duration: 2h`、计时范围、非正值拒绝及 scheduled 不适用；在 `agent_error` 说明中加入 `turn_timeout`（自动总时长超时、实时且持久化的友好提示），不新增 schema 字段。

- [x] **Step 2: 同步实现结果**

将实现过程中实际采用的名称与行为同步到 change artifacts；若有行为偏差先回到设计，而不是静默修改契约。

### Task 4: 统一验证与提交

**Files:**
- Verify: 本任务所有变更

- [x] **Step 1: 格式化并统一运行 Go gates**

实现与测试全部完成后运行 `gofmt`（仅本次修改的 Go 文件）、`make test`、`make lint`。若只有已知时序敏感用例失败，按仓库既有说明单独重跑确认，不并发施加额外负载。

- [x] **Step 2: 验证文档和 diff**

运行 `openspec validate --all --strict --no-interactive`、`git diff --check`，核对 OpenAPI 本地引用与本次文档路径，检查 diff 仅包含本功能。

- [x] **Step 3: 创建一个 scoped commit**

全部 gates 通过后，以 `feat(turn): add interactive turn maximum duration` 提交；提交说明末尾按环境要求添加 Claude Code attribution。不提交本地配置、日志、运行数据或构建产物。

### Task 5: Review follow-up — 满缓冲区可靠通知

**Files:**
- Modify: `pkg/turn/executor.go`
- Modify: `pkg/turn/timeout_test.go`
- Modify: 本 change 的 design/spec/tasks

- [x] **Step 1: 写满缓冲区回归测试**

`TestExecutor_InteractiveTurnTimeoutWithFullHub` 使用容量 1 的 hub 和阻塞首次 `AppendEvent` 的 run store：首个事件占住 drainer，第二个事件填满 hub；orchestrator 因 deadline 返回后先保持阻塞，确认超时发送已处于等待/收尾点，再放行 drainer。断言结果事件与 run 事件流均各有一个 `turn_timeout`，覆盖旧 `Hub.Send` 静默丢弃在线通知的缺陷。

- [x] **Step 2: 可靠入队并验证**

超时通知改用 `hub.SendCtx(saveCtx, timeoutEvent)`；`saveCtx` 不携带 turn deadline。依次运行受影响包 race 测试、`make test`、`make lint`、本 change 严格 OpenSpec 校验和 diff 检查，再以 `fix(turn): preserve timeout notice when hub is full` 创建 scoped commit。
