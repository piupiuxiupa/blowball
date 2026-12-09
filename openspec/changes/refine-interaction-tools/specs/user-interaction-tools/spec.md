## MODIFIED Requirements

### Requirement: 澄清在当前 turn 结束后由新消息回答

接受的 clarification SHALL 发出事件类型为 `clarification` 且 content 为规范化 `{question,options}` JSON 的事件。其 tool_call 与包含 `{status:"awaiting_user",question,options}` 的 tool result 照常进入 run 事件流并带 `internal` 标记，SHALL NOT 下发给客户端。随后系统 SHALL 不再发起该 turn 的后续 LLM 请求，发出 agent_end 和正常 done，并在顶层 `done.meta.awaiting_clarification` 设置 true。其他 turn SHALL 省略该键。

该终态 SHALL 释放既有 session run 并保持 queue/terminal persistence 行为；系统 SHALL NOT 新增等待中 run status 或保留阻塞工具 goroutine。用户选择或自定义回答 SHALL 通过下一条普通用户消息提交，系统允许用户忽略问题或变更话题。

#### Scenario: 澄清事件的终态顺序

- **WHEN** Confucius 接受 clarification
- **THEN** 客户端事件流依次出现 clarification、agent_end、done，clarification 与 agent_end 之间不发生新的 LLM 请求
- **AND** run 事件流仍按原顺序保留该调用的 tool_call 与 tool_result（internal），round-final batch 照常写入工具对
- **AND** done.meta.awaiting_clarification 为 true，run 最终不再占用 session claim

#### Scenario: 选项回答开启普通新 turn

- **WHEN** 前端把用户选择的“最近 7 天”作为下一条消息的 content 发送
- **THEN** 后端按普通消息创建新 turn，历史依次重放 clarification 工具对与该用户回答，不要求 callback 接口或 clarification ID

#### Scenario: 普通完成不携带等待标志

- **WHEN** turn 未接受 clarification 并正常完成
- **THEN** done.meta 不包含 awaiting_clarification

## ADDED Requirements

### Requirement: 内部工具事件只记录不下发

clarification、suggest_follow_ups 与 cite_sources 的 tool_call/tool_result 事件 SHALL 带 `internal` 标记进入 run 事件流：round-final batch 持久化、transcript 重建与 Last-Event-ID 游标照常依赖它们，而面向客户端的事件流（首发响应与 resume 端点共用的订阅循环）SHALL NOT 写出这些事件。标记 SHALL 随事件本身保存，使从一次调用的 tool_call 与 tool_result 之间恢复的客户端仍能识别并跳过该 tool_result。被跳过的条目 SHALL 仍推进读游标，可见帧 SHALL 携带各自的条目 id。

仅交互式 root Confucius 自身发出的这三类工具事件 SHALL 被标记；其他 Agent 伪造同名工具的调用按现有 unknown-tool 失败正常显示，update_plan、spawn_subagent 与 registry 工具的事件不受影响。

历史消息接口 SHALL 省略 cite_sources 的占位行；clarification 与 suggest_follow_ups 的工具对 SHALL 保留，因为客户端依靠它们还原交互卡片。模型侧的历史恢复与 transcript 重建 SHALL 不受该过滤影响。

#### Scenario: 实时流不出现内部工具调用

- **WHEN** 交互式 root turn 调用 cite_sources
- **THEN** 客户端事件流不出现对应的 tool_call/tool_result，而 run 事件流与 tool_calls 表保留该调用对

#### Scenario: 断线恢复跳过内部事件

- **WHEN** 客户端以位于某内部 tool_call 条目之后的 Last-Event-ID 恢复
- **THEN** 恢复流不包含该调用的 tool_result，且后续可见事件及其条目 id 与实时流一致

#### Scenario: 子 Agent 伪造内部工具名不被隐藏

- **WHEN** 动态子 Agent 发出名为 clarification 的 tool_call
- **THEN** 该事件不带 internal 标记，其 unknown-tool 失败照常下发给客户端

#### Scenario: 历史隐藏引用工具行

- **WHEN** 客户端读取含 cite_sources 与 suggest_follow_ups 调用的会话历史
- **THEN** 响应不含 cite_sources 占位行，仍含携带规范化 result 的 suggest_follow_ups 占位行
