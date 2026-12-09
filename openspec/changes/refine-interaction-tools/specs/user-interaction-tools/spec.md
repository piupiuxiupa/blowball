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

### Requirement: 后续建议在成功最终回复后发射一次

每次有效的 suggest_follow_ups 调用 SHALL 将规范化列表保存到当前 root turn，后一次有效调用 SHALL 覆盖前一次；tool result SHALL 包含 `{status:"recorded",questions:[...]}`。

收尾调用：当某个 assistant 响应中唯一的工具调用是被接受的 suggest_follow_ups 调用，且该响应带有真实正文（至少含一个字母或数字）时，系统 SHALL 在该调用的结果落地后结束本轮，SHALL NOT 再发起模型请求，SHALL NOT 追加 tool budget 状态，也 SHALL NOT 触发 round-cap wrap-up。selected-format gate 仍 SHALL 在结束前执行；若其要求纠正，循环 SHALL 带着已记录的建议继续。

其他形态的有效调用（与其他工具并行，或不带真实正文的独占调用）SHALL 只记录并继续循环；参数无效的调用 SHALL 返回错误 tool result 且不记录。只含标点或省略号的内容 SHALL NOT 视为真实正文。

系统 SHALL 在成功最终回复的全部 token 之后、agent_end 和 done 之前，为最新列表发出且仅发出一个 `follow_ups` 事件，content 为 `{questions:[...]}` JSON。

没有有效建议时 SHALL NOT 发空事件。clarification 终态、错误、取消或其他异常终止 SHALL 抑制尚未发射的建议。

#### Scenario: 最终回复后展示建议

- **WHEN** 模型先调用 suggest_follow_ups 并随后产生成功最终回复
- **THEN** SSE 中最终 token 之后、agent_end/done 之前出现一个 follow_ups 事件，内容为服务端接受的 1–3 条问题

#### Scenario: 收尾调用结束本轮

- **WHEN** 模型在同一响应中写出最终回答，并且只发出一个有效的 suggest_follow_ups 调用
- **THEN** 系统不再请求模型，最终 token 之后、agent_end/done 之前出现一个 follow_ups 事件，回答之后没有任何其他模型输出
- **AND** 该调用不触发 round-cap wrap-up，即使它出现在最后一个允许的 round

#### Scenario: 非收尾形态照旧继续

- **WHEN** 建议调用与其他工具并行、响应没有真实正文（为空或只有 “...” 等填充），或调用参数无效
- **THEN** 循环继续，模型得到 tool result 后继续生成；无效调用不产生 follow_ups 事件

#### Scenario: 收尾调用仍经过格式校验

- **WHEN** concrete output_format 的 turn 以收尾调用结束，而 selected-format gate 判定需要纠正
- **THEN** 系统发出可恢复的 agent_error 并继续循环，纠正后的回答可以再次以收尾调用结束

#### Scenario: 多次调用只展示最新列表

- **WHEN** 同一 turn 两次有效调用 suggest_follow_ups
- **THEN** 每个 tool result 返回当次规范化列表，但终轮只发一个包含第二次列表的 follow_ups 事件

#### Scenario: 澄清优先于建议

- **WHEN** 一个 turn 已记录建议，随后接受 clarification
- **THEN** 该 turn 不发 follow_ups 事件，并按 clarification 终态结束

## ADDED Requirements

### Requirement: 内部工具事件只记录不下发

clarification、suggest_follow_ups 与 cite_sources 的 tool_call/tool_result 事件 SHALL 带 `internal` 标记进入 run 事件流：round-final batch 持久化、transcript 重建与 Last-Event-ID 游标照常依赖它们，而面向客户端的事件流（首发响应与 resume 端点共用的订阅循环）SHALL NOT 写出这些事件。标记 SHALL 随事件本身保存，使从一次调用的 tool_call 与 tool_result 之间恢复的客户端仍能识别并跳过该 tool_result。被跳过的条目 SHALL 仍推进读游标，可见帧 SHALL 携带各自的条目 id。

仅交互式 root Confucius 自身发出的这三类工具事件 SHALL 被标记；其他 Agent 伪造同名工具的调用按现有 unknown-tool 失败正常显示，update_plan、spawn_subagent 与 registry 工具的事件不受影响。

历史消息接口 SHALL 省略 cite_sources 的占位行；clarification 与 suggest_follow_ups 的工具对仅在被接受（规范化 result 的 status 为 `awaiting_user` / `recorded`）时 SHALL 保留，因为客户端依靠它们还原交互卡片；被拒绝或尚无结果的调用占位行 SHALL 省略。模型侧的历史恢复与 transcript 重建 SHALL 不受该过滤影响。

#### Scenario: 实时流不出现内部工具调用

- **WHEN** 交互式 root turn 调用 cite_sources
- **THEN** 客户端事件流不出现对应的 tool_call/tool_result，而 run 事件流与 tool_calls 表保留该调用对

#### Scenario: 断线恢复跳过内部事件

- **WHEN** 客户端以位于某内部 tool_call 条目之后的 Last-Event-ID 恢复
- **THEN** 恢复流不包含该调用的 tool_result，且后续可见事件及其条目 id 与实时流一致

#### Scenario: 子 Agent 伪造内部工具名不被隐藏

- **WHEN** 动态子 Agent 发出名为 clarification 的 tool_call
- **THEN** 该事件不带 internal 标记，其 unknown-tool 失败照常下发给客户端

#### Scenario: 历史只保留被接受的交互工具对

- **WHEN** 客户端读取的会话历史含 cite_sources 调用、被拒绝或尚无结果的 clarification / suggest_follow_ups 调用，以及被接受的两类交互调用
- **THEN** 响应省略前三者的占位行，保留被接受调用及其规范化 result，供客户端还原交互卡片
