## Context

交互式 root Confucius 的 `clarification`、`suggest_follow_ups`、`cite_sources` 是 registry 之外的合成工具，在 `dispatchToolCalls` 的确定性预分发阶段拦截。它们的调用与结果目前和普通工具走同一条链路：hub → drainer → `run:{rid}:events` → SSE 写出，同时被增量/终轮持久化从事件流渲染为 assistant 占位行和 `tool_calls` 行。事件流是持久化与断线恢复的唯一来源，SSE 只是它的读者之一。

`Confucius.Run` 的主循环在任何工具轮次之后都会再发起一次模型请求。`suggest_follow_ups` 的结果返回后同样如此，模型随后输出的任何内容都会接在最终回答之后流给用户。

前端在实时流上用 `clarification` / `follow_ups` 事件渲染澄清卡和建议卡，并抑制对应的工具卡；刷新后则从历史中的 `clarification` / `suggest_follow_ups` 工具对还原同样的卡片。`cite_sources` 没有专用事件，其实时工具卡与历史工具卡都是纯内部过程。

## Goals / Non-Goals

**Goals:**

- 三个内部工具的调用对用户不可见，但仍完整记录（run 事件流、`tool_calls`），下一 turn 的 transcript 重建不变。
- 最终回答之后的 `suggest_follow_ups` 调用成为本轮收尾：调用之后不再有模型输出。
- 在 example 配置的 root 系统提示词中给出 `clarification` 与 `suggest_follow_ups` 的使用指引。
- 不修改前端。

**Non-Goals:**

- 模型未调用 `suggest_follow_ups` 时，不由程序补调。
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

### D3：历史接口只去掉 `cite_sources` 占位行

`GET /api/v1/sessions/:id/messages` 在组装响应时跳过 `event_type=tool_call` 且名称为 `cite_sources` 的占位行。`clarification` 与 `suggest_follow_ups` 的占位行只有在调用被接受时才保留（规范化 result 的 status 为 `awaiting_user` / `recorded`）：前端刷新后依靠它们及其 `tool_calls` result 还原澄清卡与建议卡，且不会把它们渲染成工具卡。被拒绝（参数无效、非独占的 clarification）或尚无结果的调用实时从未下发，刷新后也不应变成一张报错工具卡，因此同样省略；找不到对应 `tool_calls` 记录的行保持原样。过滤发生在分页之后的 handler 层，模型侧的历史恢复（`RecoverMessages` → `MessagesToAgentMessages`）不受影响，transcript 中仍重放引用工具对。

### D4：收尾型建议调用直接结束本轮

一次 `suggest_follow_ups` 调用同时满足以下条件时是“收尾调用”：它是该 assistant 响应中唯一的工具调用；参数有效并被接受；响应带有真实正文（至少含一个字母或数字）。OpenAI 风格的流式响应中正文先于 tool_calls，因此调用到达时最终回答已经写完。主循环在该调用结果落地后直接结束，不再发起模型请求——调用之后不可能再出现任何模型输出。

判定发生在主循环的分发路径上，此时响应的 finish_reason 只会是 `tool_calls` 或 `stop`（其余 finish_reason 的工具调用按既有规则不分发）；length-continuation 在中间响应里分发的建议调用不参与判定，续写响应按普通路径结束。

“真实正文”的判定排除了只含标点或省略号的内容：部分模型会在工具调用轮次附带一个孤立的 “...”，它不能充当最终回答。

其他形态保持既有行为（只记录、循环继续）：与其他工具并行的调用、无正文的工具独占调用、参数无效的调用。最新有效调用仍然覆盖先前列表，`follow_ups` 事件仍在成功终局的最终 token 之后、agent_end 之前发出一次。

与被接受的 clarification 一样，收尾轮次不再被后续请求消费，因此不追加 tool budget 状态。收尾调用仍经过 selected-format gate：若格式校验要求纠正，循环带着已记录的建议继续（此时照常追加 tool budget），纠正后的回答可以再次以收尾调用结束。收尾调用不再触发 round-cap wrap-up。

### D5：提示词写在 example 配置的 root 系统提示词

`services/agent/config.example.yaml` 的 `agents.confucius.system_prompt` 是现成的提示词位置：新增 Clarification 与 Follow-up Suggestions 两段。不新增配置键；代码中的工具描述只保留与调用时机和参数形态相关的说明，并与提示词保持一致。

## Risks / Trade-offs

- [旧配置的 root 提示词不含新指引，模型可能不在回答末尾调用 suggest_follow_ups] → 与既有的提示词依赖一致：该 turn 没有建议，不影响正文；发布时同步更新 Nacos 中的 `blowball-agent.yaml`。
- [历史接口按页过滤后单页条数可能少于 page_size] → `next_page_token` 不受影响，客户端以 token 判断是否还有下一页。
- [内部工具调用失败时用户看不到错误卡] → 失败结果只回给模型，由其在后续 round 修正；记录仍可在 `tool_calls` 中审计，历史接口同样省略这类调用。

## Migration Plan

发布并重启 api 与 agent 服务（历史过滤在 api 侧，事件标记在 agent 侧）。无数据库、缓存或配置字段迁移；root 提示词需随 `blowball-agent.yaml` 同步。回滚为恢复旧二进制：已写入的 `internal` 标记只是事件 meta 中的附加字段，旧版本会把它当作普通工具事件下发。

## Open Questions

无。模型未调用时的程序补调明确不做。
