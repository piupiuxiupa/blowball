# user-interaction-tools Specification

## Purpose

定义交互式 root Agent 的 clarification 与 follow-up suggestion 合成工具，包括可见性、参数校验、终态语义、事件顺序、恢复与持久化边界。

## Requirements

### Requirement: 用户交互工具的可见性与参数契约

系统 SHALL 为交互式 turn 的 root Confucius 合成 `clarification` 与 `suggest_follow_ups` 两个 function tools，并在 registry dispatch 前拦截。二者 SHALL NOT 注册进 `tool.Registry`，SHALL NOT 出现在动态子 Agent 或 scheduled turn 的 tools[] 中，也 SHALL NOT 要求 `agents.confucius.tools` 配置名称。

`clarification` SHALL 仅接受 `question` 和 `options`：question trim 后为 1–500 runes；options 为 2–4 个 trim 后非空且互不重复的字符串，每项最多 200 runes。`suggest_follow_ups` SHALL 仅接受 `questions` 数组，规范化为 trim、去重后的 1–3 个非空问题，每项最多 200 runes。两个 schema 均 SHALL 设置 `additionalProperties:false`。

#### Scenario: 交互式 root 获得工具

- **WHEN** 一个普通交互式 turn 构建 Confucius 的 tools[]
- **THEN** tools[] 包含 clarification 和 suggest_follow_ups，且不需要 registry 或 agents.tools 中存在同名条目

#### Scenario: 子 Agent 与 scheduled turn 不可见

- **WHEN** 系统构建动态子 Agent 或 scheduled turn 的工具列表
- **THEN** 两类工具均不出现在 tools[] 中，模型伪造同名调用时只得到 unknown-tool 错误而不产生用户交互事件

#### Scenario: 非法参数不中止 turn

- **WHEN** clarification 参数未知、问题为空白、选项数量越界或重复，或者 follow-ups 规范化后为空或超过 3 条
- **THEN** 系统返回错误 tool result，不产生 clarification/follow_ups 事件，不设置 awaiting 状态，并允许模型在后续 round 修正

### Requirement: clarification 必须独占工具轮次

一个可接受的 clarification tool call SHALL 是其 assistant 响应中唯一的 tool call。clarification 与任何其他工具调用并行，或同一响应存在多个 clarification 时，系统 SHALL 拒绝这些 clarification 调用，不得发出问题事件或执行等待语义；其他非 clarification 调用仍按既有并行规则处理。

#### Scenario: 单独澄清被接受

- **WHEN** assistant round 只包含一个参数有效的 clarification 调用
- **THEN** 系统接受该调用并进入澄清终态

#### Scenario: 澄清与写文件并行被拒绝

- **WHEN** 同一 assistant round 同时包含 clarification 和 xizhi_write_file
- **THEN** clarification 返回错误 tool result，不产生 clarification 事件，不设置 awaiting_clarification，写文件调用仍按既有规则完成

### Requirement: 澄清在当前 turn 结束后由新消息回答

接受的 clarification SHALL 按既有顺序发出 tool_call、事件类型为 `clarification` 且 content 为规范化 `{question,options}` JSON 的事件、以及包含 `{status:"awaiting_user",question,options}` 的 tool result。随后系统 SHALL 不再发起该 turn 的后续 LLM 请求，发出 agent_end 和正常 done，并在顶层 `done.meta.awaiting_clarification` 设置 true。其他 turn SHALL 省略该键。

该终态 SHALL 释放既有 session run 并保持 queue/terminal persistence 行为；系统 SHALL NOT 新增等待中 run status 或保留阻塞工具 goroutine。用户选择或自定义回答 SHALL 通过下一条普通用户消息提交，系统允许用户忽略问题或变更话题。

#### Scenario: 澄清事件的终态顺序

- **WHEN** Confucius 接受 clarification
- **THEN** SSE 依次出现 tool_call、clarification、tool_result、agent_end、done，clarification 与 tool_result 之间不发生新的 LLM 请求
- **AND** done.meta.awaiting_clarification 为 true，run 最终不再占用 session claim

#### Scenario: 选项回答开启普通新 turn

- **WHEN** 前端把用户选择的“最近 7 天”作为下一条消息的 content 发送
- **THEN** 后端按普通消息创建新 turn，历史依次重放 clarification 工具对与该用户回答，不要求 callback 接口或 clarification ID

#### Scenario: 普通完成不携带等待标志

- **WHEN** turn 未接受 clarification 并正常完成
- **THEN** done.meta 不包含 awaiting_clarification

### Requirement: 后续建议在成功最终回复后发射一次

每次有效的 suggest_follow_ups 调用 SHALL 将规范化列表保存到当前 root turn，后一次有效调用 SHALL 覆盖前一次；tool result SHALL 包含 `{status:"recorded",questions:[...]}`。系统 SHALL 在成功最终回复的全部 token 之后、agent_end 和 done 之前，为最新列表发出且仅发出一个 `follow_ups` 事件，content 为 `{questions:[...]}` JSON。

没有有效建议时 SHALL NOT 发空事件。clarification 终态、错误、取消或其他异常终止 SHALL 抑制尚未发射的建议。

#### Scenario: 最终回复后展示建议

- **WHEN** 模型先调用 suggest_follow_ups 并随后产生成功最终回复
- **THEN** SSE 中最终 token 之后、agent_end/done 之前出现一个 follow_ups 事件，内容为服务端接受的 1–3 条问题

#### Scenario: 多次调用只展示最新列表

- **WHEN** 同一 turn 两次有效调用 suggest_follow_ups
- **THEN** 每次 tool result 返回当次规范化列表，但终轮只发一个包含第二次列表的 follow_ups 事件

#### Scenario: 澄清优先于建议

- **WHEN** 一个 turn 已记录建议，随后接受 clarification
- **THEN** 该 turn 不发 follow_ups 事件，并按 clarification 终态结束

### Requirement: 交互事件恢复与持久化不污染对话正文

clarification 和 follow_ups 事件 SHALL 进入既有 run Redis Stream，以便 Last-Event-ID resume 按原顺序恢复；事件 SHALL 携带 root agent 名，clarification 事件 SHALL 携带对应 tool_call_id。

两类工具的调用和结果 SHALL 通过现有 round-final batch 写入 tool_calls。交互事件本身 SHALL NOT 生成额外 MySQL 用户/assistant 消息，也 SHALL NOT 在 MessagesToAgentMessages 中变成 token、tool result 或用户正文。长期历史 SHALL 能通过工具 name、arguments 和规范化 result 还原已接受的问题与建议。

#### Scenario: 断线恢复保持事件顺序

- **WHEN** 客户端在 clarification 事件前断开并通过 Last-Event-ID 恢复
- **THEN** 恢复流包含 clarification、tool_result、agent_end 和带 awaiting 标志的 done，顺序与实时流一致

#### Scenario: 后续模型上下文只重放工具对

- **WHEN** clarification turn 完成后的下一 turn 重建历史
- **THEN** 模型看到 assistant tool_call、对应 tool result 和用户回答，但看不到独立 synthetic clarification/follow_ups 用户或 assistant 消息
