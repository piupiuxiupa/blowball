## Context

Confucius 已经在 `pkg/agent/tools.go` 合成 `spawn_subagent`/`update_plan`，并在 registry dispatch 前拦截；这类工具适合承载需要操作 turn 生命周期和事件流的能力。现有 turn 在 HTTP 断开后仍继续执行，session claim、FIFO queue、heartbeat 和 terminal persistence 都围绕“后台连续执行”设计，没有同 turn 人工输入通道。

消息层已把一次工具调用及其结果持久化到 `tool_calls`，而 run Redis Stream 可以精确恢复 SSE。因而交互问题可以持久化为工具对，实时语义由事件承担，无需新建等待表或消息类型。

## Goals / Non-Goals

**Goals:**

- 给 root Agent 提供确定性的带选项澄清与 1–3 条后续建议工具。
- 澄清后释放执行资源，用户通过下一条普通消息回答。
- 保证实时流、断线恢复和长期历史都有一致的数据来源。
- 防止子 Agent、scheduled turn 或并行副作用绕过用户澄清。

**Non-Goals:**

- 不实现同 turn 阻塞工具调用、人工回答 RPC 或持久化 pending-run 状态。
- 不强迫用户只能回答澄清问题，也不把选项回答变成新的消息请求类型。
- 不为交互事件增加 MySQL 消息行，不改变真实用户消息内容。
- 不提供子 Agent 直接询问用户的能力。

## Decisions

### D1: 使用 root-only synthetic tools，而非 registry tools

在 root tools JSON 中追加 `clarification` 和 `suggest_follow_ups`，由 Confucius 在 `dispatchOne`/工具轮次编排层拦截。它们需要访问 turn 状态与 hub，且不应受 `agents.confucius.tools` 配置或子 Agent 工具收窄影响。普通 registry 方案会错误地把用户交互能力暴露给所有工具消费者。

工具可见性按 turn source 在构建 root 时确定：interactive 才追加；scheduled 不追加。子 Agent tools JSON 永远不追加。如果模型在不可用场景仍伪造同名调用，沿用 unknown-tool 错误结果，不产生交互事件。

### D2: clarification 是 turn 边界，不是阻塞调用

接受的 clarification 依次产生普通 `tool_call`、 canonical JSON `clarification` 事件、带规范化问题/选项的 `tool_result`，然后停止后续 LLM 请求并正常 `agent_end`/`done`。`done.meta.awaiting_clarification` 仅是一个终态提示，不是 run status；run 仍按成功终态释放 claim 和驱动既有 queue tail。

前端将所选 option 文本或自定义回答作为下一条 `content`。后续 turn 从历史中看到“assistant clarification 工具对 → user 回答”，无需 callback ID。相比同 turn 等待，该方案天然兼容断线、进程重启、队列和 scheduled 隔离。

### D3: 澄清调用必须独占工具轮次

一个有效 clarification 必须是该 assistant 响应中的唯一 tool call。与任何其他工具并行、或一次出现多个 clarification 时，相关 clarification 返回错误 tool result，不发事件、不设置 awaiting 标志，让模型在后续 round 修正。这样不会在等待用户选择方案时仍执行写文件、调度任务等副作用。

参数严格拒绝未知字段；问题 trim 后为 1–500 runes，选项为 2–4 个互不重复的字符串，每个 trim 后为 1–200 runes。非法参数只产生错误 tool result，不中止整个 turn。

### D4: follow-ups 使用 turn-local ledger，终轮只发一次

每次有效 `suggest_follow_ups` 调用把规范化后的问题列表写入 Confucius 本 turn 的 ledger，后一次有效调用覆盖前一次，以便模型 refinement；tool result 回传实际接受的列表。空列表、超过 3 条、未知字段或空白项返回错误。

在成功最终回复的全部 token 之后、`agent_end`/`done` 之前读取最新 ledger 并发射一个 `follow_ups` 事件。clarification、错误、取消或其他异常终止清空/忽略 ledger。普通无调用 turn 不发空事件。

### D5: 实时事件与 durable 历史分层但可互相还原

`clarification`/`follow_ups` 事件带 root agent 名，content 分别为 `{question, options}` 和 `{questions}` 的 canonical JSON；clarification 事件另带 `tool_call_id`。事件进入 run Redis Stream，Last-Event-ID resume 保持原顺序。

turn 事件适配器不得把这些交互事件转换成额外 token、tool 或用户消息。长期历史从现有 `tool_calls` 的 name/arguments/result 还原；tool result 携带服务端实际接受的规范化 payload，避免前端依赖未规范化参数。

### D6: done 元数据保持 additive

仅在 clarification 被接受并结束的 turn 上设置顶层 `done.meta.awaiting_clarification=true`；普通 turn 省略该键。既有 `done.meta.usage`、`artifacts` 和 error 形状保持不变。`follow_ups` 不塞入 usage，因为它不是计费或上下文元数据。

## Risks / Trade-offs

- [模型过度澄清或每轮都生成建议] → 在工具 description 中明确“实质歧义才提问”和“仅在自然完成时给 1–3 条相关问题”，并测试独占调用及终轮发射。
- [旧前端把新事件当未知类型忽略] → 保留标准 tool_call/tool_result 作为可读降级；新前端再启用选项按钮和建议卡片。
- [用户忽略澄清、直接换话题] → 明确允许；不设置全局 pending 锁，下一条消息始终按普通请求处理。
- [新事件误入 LLM 历史导致重复提问] → 在 reconstruction 和 round persistence 测试中断言仅工具对重放，交互事件不产生对话正文。
- [后续建议过早生成后过时] → 采用最后一次有效调用覆盖，并只在成功终轮发射；clarification 与错误路径抑制。

## Migration Plan

后端变更均为 additive。先发布支持新事件的前端，再发布 agent；回滚 agent 后不再出现新工具/事件，历史中的工具对仍可由通用历史结构读取。无需数据库迁移或数据回填。

## Open Questions

无。选项数量、文本上限、终态语义和历史来源均在本设计中固定。
