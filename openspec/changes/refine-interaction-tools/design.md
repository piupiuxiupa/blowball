## Context

交互式 root Confucius 的 `clarification`、`suggest_follow_ups`、`cite_sources` 是 registry 之外的合成工具，在 `dispatchToolCalls` 的确定性预分发阶段拦截。它们的调用与结果原本和普通工具走同一条链路：hub → drainer → `run:{rid}:events` → SSE 写出，同时被增量/终轮持久化从事件流渲染为 assistant 占位行和 `tool_calls` 行。事件流是持久化与断线恢复的唯一来源，SSE 只是它的读者之一。

`Confucius.Run` 的主循环在任何工具轮次之后都会再发起一次模型请求。模型主动调用 `suggest_follow_ups` 时，结果返回后同样如此，模型随后输出的内容会接在最终回答之后流给用户；而“在回答末尾调用工具”本身只靠系统提示词约束，模型并不总是照做。

前端在实时流上用 `clarification` / `follow_ups` 事件渲染澄清卡和建议卡；刷新后从历史中的工具对还原同样的卡片。回合结束时前端用落库历史替换实时分段（`reconcileTurnHistory` → `clearStreamingSegments`）。

## Goals / Non-Goals

**Goals:**

- 三个内部工具的调用对用户不可见，但仍按需记录（`clarification`、`cite_sources` 的工具对照常落库），下一 turn 的 transcript 重建符合各自语义。
- 后续建议不再依赖系统提示词或模型主动性：每个成功的交互回答之后，由程序固定追加一条临时 user 消息触发一次 `suggest_follow_ups` 调用。
- 这次调用是临时的：不落库、不产生工具事件、不进入之后的任何模型请求。
- 在 example 配置的 root 系统提示词中给出 `clarification` 的使用指引。

**Non-Goals:**

- 不持久化后续建议：刷新页面后不再显示往期建议（已由用户确认）。
- 不在 LLM 客户端新增 `tool_choice`：触发依靠追加的指令和“只提供这一个工具”。
- 不改变 `clarification` 的终态语义与独占规则。
- 不新增 SSE 事件类型、MySQL 表、Redis key 或配置字段。
- 不隐藏 `update_plan`、`spawn_subagent` 或任何 registry 工具的事件。

## Decisions

### D1：在 hub 上统一打标记，而不是逐个发射点传参

`Confucius.Run` 在交互式模式下用 `internalToolHub` 包住传入的 hub：root agent 自己发出的、工具名属于内部工具的 `tool_call` 事件被加上 `stream.MetaInternal`，其 `tool_result` 事件按 `tool_call_id` 关联后同样标记。其他 agent 的事件原样通过——子 Agent 伪造同名工具得到的是普通、可见的 unknown-tool 失败。非交互式 root 不安装该 hub：这些工具对它并不存在，伪造调用按普通失败显示。

标记必须随事件保存，而不能由 SSE 写出端按工具名过滤：`tool_result` 事件不携带工具名，而 Last-Event-ID 恢复可能恰好从一次调用的 `tool_call` 与 `tool_result` 之间开始，写出端此时无从知道该结果属于哪个工具。

放在 hub 上覆盖了所有发射路径（正常分发、length-continuation 的截断参数脚手架、wrap-up 合成结果），无需把“哪些工具是内部工具”沿调用链层层传参。

### D2：SSE 写出端跳过内部事件，游标照常推进

`writeRunEventStream`（首发响应与 resume 端点共用的唯一订阅循环）对带 `internal` 标记的条目不写帧，但 `cursor` 仍推进到该条目 id。可见帧携带的仍是各自的条目 id，Last-Event-ID 恢复保持精确；run 事件日志完整保留每一个条目，持久化与恢复簿记不受影响。

### D3：历史接口隐藏内部工具的未接受调用

`GET /api/v1/sessions/:id/messages` 在组装响应时跳过 `event_type=tool_call` 且名称为 `cite_sources` 的占位行。`clarification` 与 `suggest_follow_ups` 的占位行只有在调用被接受时才保留（规范化 result 的 status 为 `awaiting_user` / `recorded`）：前端刷新后依靠它们及其 `tool_calls` result 还原澄清卡与建议卡，且不会把它们渲染成工具卡。被拒绝（参数无效、非独占的 clarification）或尚无结果的调用实时从未下发，刷新后也不应变成一张报错工具卡，因此同样省略；找不到对应 `tool_calls` 记录的行保持原样。过滤发生在分页之后的 handler 层；模型侧的历史恢复不受这个过滤器影响。

### D4：后续建议改为回合末的程序化步骤

`suggest_follow_ups` 不再出现在主循环的 tools[] 中，系统提示词也不再要求模型调用它。`Confucius.Run` 在一个交互式 turn 以自然的最终回答结束之后，运行一次 `collectFollowUps`：

1. 以主循环相同的 system 提示和上下文（`round`，已含最终回答）为基础，末尾追加一条固定的 user 指令 `FollowUpsInstruction`；
2. 用本轮的模型、思考族与输出配额发出一次请求，tools[] 只有 `suggest_follow_ups`；
3. 取响应中对该工具的调用，参数校验通过后把规范化问题作为该 turn 的建议。

复用同一份对话前缀让这次请求命中 provider 的前缀缓存。主循环把“Content 为空”的响应当作空回复而不追加 assistant 消息，所以步骤在 transcript 不以 assistant 消息结尾时自行补上最终回答，保证模型看得到它要建议的那段回答。

步骤是临时的：它的 token 不流式输出（回调是空操作），它不向 hub 发任何 tool_call/tool_result 事件，因此不会被事件驱动的持久化路径写成行，也不会留在 `round` 里进入后续请求。它的用量计入 turn 用量，但不计为一个 round（不更新 `context_tokens`）。

步骤是有界的旁路：超时（30s）、请求失败、模型以文本回答、调用其他工具或参数无效时，只打 WARN 并让 turn 正常完成且没有建议；turn 自身被取消时按取消结束。clarification 终态、错误、取消、round-cap wrap-up 以及没有真实正文的回合不运行该步骤（`hasAnswerText` 同时排除了只含标点或省略号的填充内容）。步骤在 selected-format 纠正循环结束之后运行，之后才发 `follow_ups` 事件，所以该事件仍在最终 token 之后、agent_end 之前。

### D5：已存的 suggest_follow_ups 工具对不再重放给模型

`MessagesToAgentMessagesIndexed` 在占位行分支跳过 `suggest_follow_ups`：早期版本落库的工具对仍留在 MySQL 和历史接口里（D3 保留被接受的那一对），但不再进入模型上下文。主循环已经不提供这个工具，继续重放只会让模型模仿一种已被移除的行为并触发 unknown-tool 失败。同一历史中的 `clarification` 工具对照常重放。部署后的第一个 turn 因此有一次性的前缀变化。

### D6：提示词只保留 clarification 段

`services/agent/config.example.yaml` 的 `agents.confucius.system_prompt` 是现成的提示词位置：新增 Clarification 一段，说明何时调用。Follow-up Suggestions 段随 D4 一并移除；代码里的 `SuggestFollowUpsDescription` 只在步骤请求的 tools[] 中出现，描述该工具的用途。不新增配置键。

## Risks / Trade-offs

- [每个成功回答多一次模型请求，`follow_ups`/`done` 与会话释放都要等它返回] → 复用对话前缀命中缓存；步骤有 30s 上限且任何失败都只表现为“这一轮没有建议”，不影响正文。这是用户在“收尾调用”与“程序化步骤”之间明确选择的后者。
- [建议不再落库，刷新页面后消失] → 已确认接受。前端需在回合结束用历史替换实时分段时把最后一条建议卡留在内存里，否则卡片会在回复结束的瞬间消失；这属于前端仓库的改动。
- [模型在步骤中以文本回答而不调用工具] → 该 turn 没有建议。未使用 `tool_choice` 强制：客户端尚不支持，且网关兼容性未知。
- [旧配置的 root 提示词不含 Clarification 段] → 与既有提示词依赖一致；发布时同步更新 Nacos 中的 `blowball-agent.yaml`。
- [历史接口按页过滤后单页条数可能少于 page_size] → `next_page_token` 不受影响，客户端以 token 判断是否还有下一页。
- [内部工具调用失败时用户看不到错误卡] → 失败结果只回给模型，由其在后续 round 修正；记录仍可在 `tool_calls` 中审计，历史接口同样省略这类调用。

## Testing Strategy

每个以自然最终回答结束的成功交互式 turn 都会多发一次真实模型请求。测试替身必须把这一步与主循环的响应编排分开：

- `pkg/agent` 的 `fakeLLMClient` 和 `test/integration` 的 `scriptedLLMClient` 通过 `withFollowUpResponses` 使用独立的后续建议响应队列；未编排时返回没有建议的响应，不消耗主循环脚本。
- 该步骤不记入替身的 `calls`，既有调用数断言继续描述主循环；使用 `followUpRequests()` 检查后续建议请求的模型配置、唯一工具和对话前缀。实际步骤用量仍须计入 turn 总用量。
- 自定义、带独立队列的 LLM 替身同样必须识别 `tools[]` 仅含 `suggest_follow_ups` 的请求，并为它提供独立响应，避免无意消耗主循环或格式纠正的脚本。

## Migration Plan

发布并重启 api 与 agent 服务（历史过滤在 api 侧，事件标记与后续建议步骤在 agent 侧）。无数据库、缓存或配置字段迁移；root 提示词需随 `blowball-agent.yaml` 同步。回滚为恢复旧二进制：已写入的 `internal` 标记只是事件 meta 中的附加字段，旧版本会把它当作普通工具事件下发。

## Open Questions

无。
