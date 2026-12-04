## Why

当前 root Agent 遇到实质歧义时只能自由文本追问，前端无法稳定渲染带选项的澄清交互；回复结束后也没有结构化的后续问题建议。需要两种由后端约束的用户交互工具，在不引入同 turn 阻塞等待的前提下提升任务澄清和连续对话体验。

## What Changes

- 新增 root-only synthetic tool `clarification`：接收一个问题和 2–4 个字符串选项，仅在需求存在实质歧义时使用；调用必须独占当前 assistant round 的工具调用。
- 澄清被接受后发出 `clarification` SSE 事件和完成态 tool result，随后当前 turn 以 `done.meta.awaiting_clarification=true` 正常结束；前端把选项文本或用户自定义回答作为下一条普通用户消息发送，不悬挂 LLM 调用或 session run。
- 新增 root-only synthetic tool `suggest_follow_ups`：接收并校验 1–3 条非空、去重的问题，在成功最终回复之后、`done` 之前发出一个 `follow_ups` SSE 事件。
- 两类工具均不进入 `tool.Registry`，不向动态子 Agent 或 scheduled turn 提供；clarification、错误、取消和非正常终止不携带后续建议。
- 工具调用和结果沿用现有 `tool_calls` 持久化及历史重建；新增交互事件进入 run 事件流供断线恢复，但不作为额外用户/assistant 正文注入后续 LLM 上下文。
- 不新增同 turn 人工回答接口、等待状态、数据库表或配置项。

## Capabilities

### New Capabilities

- `user-interaction-tools`: 定义澄清与后续建议工具的参数校验、root/交互场景可见性、SSE 契约、turn 边界、持久化和异常抑制规则。

### Modified Capabilities

- `agent-orchestration`: Confucius 的工具合成与循环增加两类 synthetic tool 拦截，以及 clarification 后的受控终止和 follow-ups 的终轮发射。
- `session-management`: SSE 事件契约增加 `clarification` 与 `follow_ups`，并定义 awaiting-clarification 的 done 元数据。

## Impact

- 影响 `pkg/agent` 的 root 工具 schema、Confucius dispatch/run loop 和 turn metadata，`pkg/stream` 的事件构造器，以及 turn 事件适配/持久化映射。
- 影响实时 SSE 与恢复事件流、历史消息中的工具对展示；不改变消息发送请求体和普通 turn 的持久化事务边界。
- 需要同步 API/SSE 契约及 `blowball-frontend` 的选项澄清、后续建议和历史还原支持。
- 无新增外部依赖、数据库 migration 或跨服务 RPC。
