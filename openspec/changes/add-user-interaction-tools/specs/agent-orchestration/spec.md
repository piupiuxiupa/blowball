## ADDED Requirements

### Requirement: Root user-interaction synthetic tool orchestration

Confucius SHALL 在现有 spawn_subagent、update_plan 之外识别 `user-interaction-tools` 能力定义的 clarification 与 suggest_follow_ups，并在普通 registry dispatch 前处理。接受 clarification 后 SHALL 绕过“工具结果后继续请求模型”的通常路径，直接以 awaiting-clarification 成功终态结束；记录 suggest_follow_ups 后 SHALL 继续正常工具循环，直到成功最终回复才发射事件。两个分支 SHALL 保持既有 token usage、工具持久化、取消与 round-cap 语义。

#### Scenario: Clarification 不再触发额外模型轮次

- **WHEN** 当前 assistant round 的唯一调用是被接受的 clarification
- **THEN** 系统写入工具结果后直接结束 root Run，不把 awaiting_user 结果再发送给模型生成第二份回答

#### Scenario: Follow-ups 不改变工具循环

- **WHEN** Confucius 接受 suggest_follow_ups
- **THEN** 工具结果作为 role=tool 消息追加，模型继续生成最终回复，建议仅在成功终轮发射

#### Scenario: 非交互场景不进入用户交互分支

- **WHEN** 子 Agent 或 scheduled turn 的模型伪造同名工具调用
- **THEN** 系统按未知工具返回错误，不暂停调度、不设置 awaiting 标志、不产生用户交互事件
