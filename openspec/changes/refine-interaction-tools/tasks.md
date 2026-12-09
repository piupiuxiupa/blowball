## 1. 内部工具事件可见性

- [x] 1.1 在 `pkg/stream` 增加 `MetaInternal` 标记及 `MarkInternal` / `IsInternal`：标记随事件 JSON 往返存活，且不改动调用方共享的 Meta。
- [x] 1.2 在 `pkg/agent` 实现 `internalToolHub`：仅标记交互式 root 自身发出的三个内部工具的 tool_call/tool_result，`tool_result` 按 tool_call_id 关联；其他 agent 与普通工具事件原样通过；接入 `Confucius.Run`。
- [x] 1.3 在 SSE 订阅循环跳过内部事件且游标照常推进；测试实时流与 Last-Event-ID 恢复均不出现内部事件、可见帧保留自身条目 id、run 事件日志完整。
- [x] 1.4 历史消息接口省略 `cite_sources` 占位行，保留被接受的 `clarification` / `suggest_follow_ups` 工具对并省略被拒绝或未完成的调用；更新澄清集成测试的事件序列。
- [x] 1.5 `api/openapi.yaml` 升至 1.8.0 并说明内部工具事件不再下发；同步 `CLAUDE.md`、`AGENTS.md`。

## 2. 后续建议收尾

- [x] 2.1 实现 `suggest_follow_ups` 收尾规则（独占、被接受、带真实正文），接入主循环并保留 selected-format gate；改写工具描述。
- [x] 2.2 测试：收尾后不再请求模型、其他形态照旧继续、收尾调用不触发 wrap-up、格式纠正循环仍然生效、集成路径的事件序列与持久化行。

## 3. 提示词与回归

- [x] 3.1 在 example 配置的 root 系统提示词新增 Clarification 与 Follow-up Suggestions 两段。
- [x] 3.2 同步 spec 增量、`CLAUDE.md`、`AGENTS.md`，运行完整 `make test` 与 `make lint`。
