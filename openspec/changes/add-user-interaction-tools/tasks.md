## 1. 工具契约与事件基础

- [x] 1.1 在 `pkg/agent` 定义 `clarification`/`suggest_follow_ups` 常量、严格 JSON Schema、参数结构与规范化/校验函数，并用表驱动测试覆盖未知字段、rune 上限、选项重复、空白及 1–3 条建议边界。
- [x] 1.2 在 `pkg/stream` 增加 `clarification` 与 `follow_ups` 事件构造器及 canonical JSON content；测试 agent、tool_call_id、事件类型和 payload 形状。
- [x] 1.3 扩展 root turn metadata 以传递 `done.meta.awaiting_clarification=true`，测试仅澄清终态出现该顶层键，普通成功/失败 turn 不改变既有 done 形状。

## 2. Root 工具合成与执行

- [x] 2.1 在 Confucius 工具合成中按 interactive source 追加两个 synthetic tools，确保 registry、`agents.confucius.tools`、动态子 Agent 和 scheduled turn 均不获得它们；添加 root/subagent/scheduled tools[] 测试及伪造调用测试。
- [x] 2.2 在 Confucius dispatch 前实现 clarification 拦截、独占轮次检查和规范化的 clarification/tool_result 发射；测试单独调用成功、与写文件并行被拒绝、多 clarification 被拒绝且无副作用事件。
- [x] 2.3 在 root Run 中实现 clarification 的受控成功终止，验证接受后不再调用 LLM，事件顺序为 tool_call → clarification → tool_result → agent_end → done，并保留正常 usage。
- [x] 2.4 实现 turn-local follow-ups ledger（最后一次有效调用覆盖）、规范化 tool result 和成功终轮单次 `follow_ups` 发射；测试多次调用、无空调用、最终 token 后/agent_end 前顺序，以及 clarification/error/cancel 抑制。

## 3. 持久化、恢复与运行语义

- [x] 3.1 调整 turn 事件适配/round persistence/reconstruction，使两个交互事件不生成额外 MySQL 正文或 LLM 消息，同时两个工具对仍通过现有 tool_calls 事务持久化并能从规范化 result 还原。
- [x] 3.2 添加 clarification 终态的 run/queue 集成测试，验证 terminal batch 完成后释放 session claim、done 进入 run Redis Stream、Last-Event-ID 精确恢复，下一条选项文本按普通新 turn 执行。
- [x] 3.3 添加历史重建测试，证明下一 turn 的模型输入依次包含 assistant clarification tool_call、tool result 和用户回答，不包含独立 synthetic 交互消息或 follow_ups 正文。

## 4. 契约、前端与验证

- [x] 4.1 更新 `api/openapi.yaml`、相关 SSE 文档及 `CLAUDE.md`/`AGENTS.md` 中受影响的事件与工具约定，保持本 change 的 delta specs 与实现一致。
- [x] 4.2 将更新后的契约复制到 `blowball-frontend` 并运行 `npm run generate-api`，实现 clarification 选项/自定义回答、follow-ups 卡片及基于历史工具对的还原；旧客户端未知事件不得破坏通用 tool_call/tool_result 展示。
- [x] 4.3 运行相关 agent/handler/turn 单元与集成测试，再运行 `make test` 和 `make lint`；重点核对并行工具、取消、queue pump、scheduled 隔离和事件 resume 无回归。
