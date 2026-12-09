## Why

交互式 root 的三个合成工具（`clarification`、`suggest_follow_ups`、`cite_sources`）在真实使用中暴露出三类问题。第一，工具调用与结果以通用工具卡的形式推给用户，纯内部过程对用户可见。第二，`suggest_follow_ups` 靠系统提示词让模型主动调用：模型并不总是照做，调用之后主循环还会再请求一次模型，随后写出的文字接在正文之后。第三，`clarification` 只有一句工具描述，缺少何时调用的指引。

## What Changes

- `clarification` 与 `cite_sources`（仅交互式 root 自身发出）的 `tool_call`/`tool_result` 事件带 `internal` 标记进入 run 事件流；持久化、transcript 重建与断线恢复游标不变，但面向客户端的事件流（首发响应与 resume 端点共用的订阅循环）不再写出这些事件。
- 历史消息接口省略 `cite_sources` 占位行；`clarification` / `suggest_follow_ups` 的工具对只在被接受时保留，供客户端还原交互卡片。
- `suggest_follow_ups` 不再由系统提示词驱动，也不再出现在主循环的 tools[] 中。每个成功的交互回答结束后，程序在对话末尾追加一条固定的 user 指令，以 `suggest_follow_ups` 为唯一工具发出一次请求并取走问题。这次调用是临时的：不落库、不产生工具事件、不进入之后的模型请求。
- 历史重建不再把已存的 `suggest_follow_ups` 工具对重放给模型。
- example 配置的 root 系统提示词新增 Clarification 一段指引；不新增配置字段。Source Citations 段的改写见 `add-result-provenance` 变更。
- `api/openapi.yaml` 版本升至 1.8.0。

## Capabilities

### Modified Capabilities

- `user-interaction-tools`：内部工具事件只记录不下发；澄清的客户端事件序列不再包含其工具对；`suggest_follow_ups` 只在回合末的程序化步骤中提供，该步骤不持久化。
- `result-provenance`：`cite_sources` 的工具事件同样只记录不下发，历史接口省略其占位行（在 `add-result-provenance` 变更内修订）。

## Impact

- 主要影响 `pkg/agent`（root 事件标记、回合末后续建议步骤、工具描述）、`pkg/stream`（事件标记）、`pkg/handler`（SSE 写出过滤、历史接口过滤）、`pkg/turn`（transcript 重建跳过建议工具对）。
- 需要同步 `api/openapi.yaml`、`services/agent/config.example.yaml` 的 root 提示词、`CLAUDE.md` 与 `AGENTS.md`。
- 前端需要一处改动：后续建议不再落库，前端在回合结束用历史替换实时分段时必须把最后一条建议卡留在内存里，否则卡片在回复结束的瞬间消失；刷新后不再显示。
- 不改变 MySQL/Redis schema，不新增 SSE 事件类型或配置字段。
