## 1. 内部工具事件可见性

- [x] 1.1 在 `pkg/stream` 增加 `MetaInternal` 标记及 `MarkInternal` / `IsInternal`：标记随事件 JSON 往返存活，且不改动调用方共享的 Meta。
- [x] 1.2 在 `pkg/agent` 实现 `internalToolHub`：仅标记交互式 root 自身发出的三个内部工具的 tool_call/tool_result，`tool_result` 按 tool_call_id 关联；其他 agent 与普通工具事件原样通过；接入 `Confucius.Run`。
- [x] 1.3 在 SSE 订阅循环跳过内部事件且游标照常推进；测试实时流与 Last-Event-ID 恢复均不出现内部事件、可见帧保留自身条目 id、run 事件日志完整。
- [x] 1.4 历史消息接口省略 `cite_sources` 占位行，保留被接受的 `clarification` / `suggest_follow_ups` 工具对并省略被拒绝或未完成的调用；更新澄清集成测试的事件序列。
- [x] 1.5 `api/openapi.yaml` 升至 1.8.0 并说明内部工具事件不再下发；同步 `CLAUDE.md`、`AGENTS.md`。

## 2. 后续建议改为回合末的程序化步骤

- [x] 2.1 把 `suggest_follow_ups` 移出主循环 tools[]，改为只在回合末步骤的请求中提供（`buildFollowUpsToolsJSON`）；移除主循环拦截与上一版的收尾调用规则。
- [x] 2.2 实现 `collectFollowUps`：在完成的对话后追加固定 user 指令、以本轮模型配置发出一次请求、取走有效调用；步骤有 30s 上限，失败/超时/无调用/无效调用静默降级，turn 取消照常上抛；用量计入 turn 但不计 round。
- [x] 2.3 测试：步骤请求的形状（只含该工具、前缀与主循环一致、末尾两条消息）、不留任何事件、Content 为空时仍能看到回答、无结果时静默、超时不拖住 turn、取消、非正常终态不运行、格式纠正之后才运行。
- [x] 2.4 集成测试：事件序列、仅两条落库行、无 `tool_calls`、run 事件日志与重放不含工具事件、历史不含建议工具。
- [x] 2.5 单元与集成假客户端把步骤作为独立通道（独立队列、不计入主循环请求数），未编排时视为模型没有给建议；受影响的既有断言按“步骤也是一次真实模型请求”更新。

## 3. 提示词、重建与回归

- [x] 3.1 在 example 配置的 root 系统提示词新增 Clarification 一段；移除 Follow-up Suggestions 段。
- [x] 3.2 历史重建跳过已存的 `suggest_follow_ups` 工具对，`clarification` 工具对照常重放；补充重建测试。
- [x] 3.3 同步 spec 增量、`CLAUDE.md`、`AGENTS.md`、`api/openapi.yaml`，运行完整 `make test` 与 `make lint`。
- [x] 3.4 前端仓库：回合结束用历史替换实时分段时保留最后一条建议卡（`ui-store.liveFollowUps` 内存续命到下一次发送或刷新；`blowball-frontend` 工作区改动，含 2 个新测试）。
