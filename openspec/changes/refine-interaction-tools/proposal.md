## Why

交互式 root 的三个合成工具（`clarification`、`suggest_follow_ups`、`cite_sources`）在真实使用中暴露出三类问题。第一，工具调用与结果以通用工具卡的形式推给用户，纯内部过程对用户可见。第二，`suggest_follow_ups` 返回结果后主循环仍会再请求一次模型，模型随后写出的文字接在正文之后，破坏了“正文结束后只有后续建议”的预期。第三，`clarification` 与 `suggest_follow_ups` 只有一句工具描述，缺少何时调用的指引。

## What Changes

- 三者（仅交互式 root 自身发出）的 `tool_call`/`tool_result` 事件带 `internal` 标记进入 run 事件流；持久化、transcript 重建与断线恢复游标不变，但面向客户端的事件流（首发响应与 resume 端点共用的订阅循环）不再写出这些事件。
- 历史消息接口省略 `cite_sources` 占位行；只有被接受的 `clarification` / `suggest_follow_ups` 工具对保留，供客户端还原交互卡片，被拒绝或未完成的调用同样省略。
- `suggest_follow_ups`：当某个 assistant 响应的唯一工具调用是被接受的建议调用、响应未被 `length` 截断且带有最终回答正文时，本轮在该调用后直接结束，不再发起后续模型请求；其他形态的调用照旧只记录。
- example 配置的 root 系统提示词新增 Clarification 与 Follow-up Suggestions 两段指引；不新增配置字段。Source Citations 段的改写见 `add-result-provenance` 变更。
- `api/openapi.yaml` 版本升至 1.8.0，说明内部工具事件不再下发。

## Capabilities

### Modified Capabilities

- `user-interaction-tools`：内部工具事件只记录不下发；澄清的客户端事件序列不再包含其工具对；收尾型建议调用结束本轮。
- `result-provenance`：`cite_sources` 的工具事件同样只记录不下发，历史接口省略其占位行（在 `add-result-provenance` 变更内修订）。

## Impact

- 主要影响 `pkg/agent`（root 事件标记、主循环收尾规则、工具描述）、`pkg/stream`（事件标记）、`pkg/handler`（SSE 写出过滤、历史接口过滤）。
- 需要同步 `api/openapi.yaml`、`services/agent/config.example.yaml` 的 root 提示词、`CLAUDE.md` 与 `AGENTS.md`。
- 不修改前端：澄清卡与建议卡来自 `clarification` / `follow_ups` 事件，刷新后由历史中的工具对还原。
- 不改变 MySQL/Redis schema，不新增 SSE 事件类型或配置字段。
