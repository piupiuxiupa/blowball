# user-interaction-tools Specification

## Purpose

定义交互式 root Agent 的 clarification 与 follow-up suggestion 合成工具，包括可见性、参数校验、终态语义、事件顺序、恢复与持久化边界。

## Requirements

### Requirement: 用户交互工具的可见性与参数契约

系统 SHALL 为交互式 turn 的 root Confucius 合成 `clarification` 与 `suggest_follow_ups` 两个 function tools，并在 registry dispatch 前拦截。二者 SHALL NOT 注册进 `tool.Registry`，SHALL NOT 出现在动态子 Agent 或 scheduled turn 的任何请求中，也 SHALL NOT 要求 `agents.confucius.tools` 配置名称。

`clarification` SHALL 出现在主循环的 tools[] 中。`suggest_follow_ups` SHALL NOT 出现在主循环的 tools[] 中，只 SHALL 出现在回合末后续建议步骤的那一次请求里，且是该请求唯一提供的工具；主循环中出现对该工具名的调用 SHALL 按不存在的工具处理。

`clarification` SHALL 仅接受 `question` 和 `options`：question trim 后为 1–500 runes；options 为 2–4 个 trim 后非空且互不重复的字符串，每项最多 200 runes。`suggest_follow_ups` SHALL 仅接受 `questions` 数组，规范化为 trim、去重后的 1–3 个非空问题，每项最多 200 runes。两个 schema 均 SHALL 设置 `additionalProperties:false`。

#### Scenario: 交互式 root 获得工具

- **WHEN** 一个普通交互式 turn 构建 Confucius 的 tools[]
- **THEN** tools[] 包含 clarification 而不包含 suggest_follow_ups，且不需要 registry 或 agents.tools 中存在同名条目

#### Scenario: 后续建议步骤只提供一个工具

- **WHEN** 回合末后续建议步骤发出模型请求
- **THEN** 该请求的 tools[] 恰好只有 suggest_follow_ups

#### Scenario: 子 Agent 与 scheduled turn 不可见

- **WHEN** 系统构建动态子 Agent 或 scheduled turn 的工具列表
- **THEN** 两类工具均不出现在 tools[] 中，模型伪造同名调用时只得到 unknown-tool 错误而不产生用户交互事件

#### Scenario: 非法参数不中止 turn

- **WHEN** clarification 参数未知、问题为空白、选项数量越界或重复
- **THEN** 系统返回错误 tool result，不产生 clarification 事件，不设置 awaiting 状态，并允许模型在后续 round 修正

- **WHEN** 后续建议步骤中 suggest_follow_ups 的调用规范化后为空或超过 3 条
- **THEN** 该 turn 没有建议，不产生 follow_ups 事件，turn 照常完成

### Requirement: clarification 必须独占工具轮次

一个可接受的 clarification tool call SHALL 是其 assistant 响应中唯一的 tool call。clarification 与任何其他工具调用并行，或同一响应存在多个 clarification 时，系统 SHALL 拒绝这些 clarification 调用，不得发出问题事件或执行等待语义；其他非 clarification 调用仍按既有并行规则处理。

#### Scenario: 单独澄清被接受

- **WHEN** assistant round 只包含一个参数有效的 clarification 调用
- **THEN** 系统接受该调用并进入澄清终态

#### Scenario: 澄清与写文件并行被拒绝

- **WHEN** 同一 assistant round 同时包含 clarification 和 xizhi_write_file
- **THEN** clarification 返回错误 tool result，不产生 clarification 事件，不设置 awaiting_clarification，写文件调用仍按既有规则完成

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

### Requirement: 后续建议由回合末的程序化步骤产生

每个成功的交互式 turn 在自然最终回答结束后 SHALL 运行且仅运行一次后续建议步骤：系统在已完成的对话（与主循环相同的 system 提示与上下文）末尾追加一条固定的 user 指令，并以 `suggest_follow_ups` 作为唯一提供的工具发出一次模型请求。该请求 SHALL 复用当轮已解析的模型、wire family、reasoning effort 和 `max_completion_tokens` 配额。

系统 SHALL 只采纳该响应中第一个名为 `suggest_follow_ups` 的调用；其参数校验成功后的规范化问题列表 SHALL 成为该 turn 的建议，后续同名调用 SHALL NOT 合并或替换该列表。首个同名调用无效时 SHALL 不产生建议，不得继续寻找后续同名调用作为替代。模型在该响应中输出的文本和 reasoning 增量 SHALL 全部丢弃，不进入事件流，该调用也 SHALL NOT 生成 tool result。

该步骤是临时的：追加的 user 指令、assistant 工具调用与工具结果 SHALL NOT 写入 `messages` 或 `tool_calls`，SHALL NOT 产生 tool_call/tool_result 事件，也 SHALL NOT 进入该 turn 或后续 turn 的任何其他模型请求。步骤的 token 用量 SHALL 计入 turn 用量，但 SHALL NOT 计为一个 round。

步骤 SHALL 使用 30 秒超时边界：超时、请求失败、模型未调用工具或调用参数无效时，系统 SHALL 不发 follow_ups 事件并正常完成 turn，且 SHALL NOT 产生 agent_error。超时、请求失败和调用参数无效 SHALL 记录 WARN；turn 自身在步骤进行中被取消时 SHALL 按取消结束。clarification 终态、错误、取消、round-cap wrap-up，或最终回答没有真实正文（至少一个字母或数字）的回合 SHALL NOT 运行该步骤。selected-format 纠正循环完成之后才 SHALL 运行该步骤。

系统 SHALL 在最终回答的全部 token 之后、agent_end 和 done 之前，为最新列表发出且仅发出一个 `follow_ups` 事件，content 为 `{questions:[...]}` JSON。没有有效建议时 SHALL NOT 发空事件。

历史重建 SHALL NOT 把已存储的 `suggest_follow_ups` 工具对重放给模型。

#### Scenario: 回答后由程序触发建议

- **WHEN** 交互式 turn 以自然最终回答结束
- **THEN** 系统在回答之后追加一条 user 指令并发出一次只提供 suggest_follow_ups 的模型请求；主循环从未提供该工具
- **AND** 模型的有效调用产生一个 follow_ups 事件，位于最终 token 之后、agent_end/done 之前

#### Scenario: 步骤复用当轮模型配置

- **WHEN** 一个具有已解析模型、wire family、reasoning effort 和完成 token 配额的交互式 turn 进入后续建议步骤
- **THEN** 步骤请求使用与该 turn 相同的四项配置，不另行选择模型或配额

#### Scenario: 多个建议调用只采纳首个

- **WHEN** 步骤响应包含多个 suggest_follow_ups 调用，首个调用的参数有效
- **THEN** 该 turn 的建议只来自首个调用，后续调用不合并或替换已接受的问题列表

#### Scenario: 无效首个调用不由后续调用补救

- **WHEN** 步骤响应中的首个 suggest_follow_ups 调用无效，但后续同名调用有效
- **THEN** 系统记录 WARN，该 turn 没有建议且正常完成

#### Scenario: 步骤不留任何持久化痕迹

- **WHEN** 后续建议步骤完成
- **THEN** `messages` 没有该指令的用户行或占位行，`tool_calls` 没有该调用的记录，run 事件流没有对应的 tool_call/tool_result，断线重放与实时序列一致
- **AND** 下一 turn 的模型请求不包含这段对话
- **AND** 步骤产生的文本和 reasoning 增量均不出现在客户端事件流

#### Scenario: 步骤无结果时静默降级

- **WHEN** 模型没有调用 suggest_follow_ups、首个同名调用参数无效、请求失败或超时
- **THEN** turn 正常完成，不产生 follow_ups 事件，也不产生 agent_error

#### Scenario: 超时只降级建议

- **WHEN** 后续建议请求达到 30 秒超时边界，且 turn 本身没有被取消
- **THEN** 系统记录 WARN 并结束该步骤，不产生 follow_ups 或 agent_error，turn 正常完成

#### Scenario: 取消落在步骤内

- **WHEN** turn 在后续建议步骤进行中被取消
- **THEN** turn 按取消结束，不产生 follow_ups 事件

#### Scenario: 非正常终态不运行步骤

- **WHEN** turn 以 clarification、错误、取消或 round-cap wrap-up 结束，或最终回答没有真实正文
- **THEN** 系统不发出后续建议请求

#### Scenario: 格式纠正之后才运行步骤

- **WHEN** concrete output_format 的 turn 先给出不符格式的回答，经隐藏纠正后给出合规回答
- **THEN** 后续建议步骤在纠正循环结束后运行一次，其请求携带纠正后的回答

#### Scenario: 最终回复后展示建议

- **WHEN** 后续建议步骤的模型调用有效
- **THEN** SSE 中最终 token 之后、agent_end/done 之前出现一个 follow_ups 事件，内容为服务端接受的 1–3 条问题

#### Scenario: 旧 turn 的已存工具对只供展示

- **WHEN** 历史中存在早期版本落库的 suggest_follow_ups 工具对
- **THEN** 历史消息接口照常返回被接受的那一对，而重建的模型上下文跳过它，同一历史中的 clarification 工具对照常重放

#### Scenario: 澄清优先于建议

- **WHEN** 一个 turn 以 clarification 终态结束
- **THEN** 该 turn 不发 follow_ups 事件

### Requirement: 内部工具事件只记录不下发

clarification 与 cite_sources 的 tool_call/tool_result 事件 SHALL 带 `internal` 标记进入 run 事件流：round-final batch 持久化、transcript 重建与 Last-Event-ID 游标照常依赖它们，而面向客户端的事件流（首发响应与 resume 端点共用的订阅循环）SHALL NOT 写出这些事件。标记 SHALL 随事件本身保存，使从一次调用的 tool_call 与 tool_result 之间恢复的客户端仍能识别并跳过该 tool_result。被跳过的条目 SHALL 仍推进读游标，可见帧 SHALL 携带各自的条目 id。

仅交互式 root Confucius 自身发出的内部工具事件 SHALL 被标记（suggest_follow_ups 现在只在被伪造调用时出现，其 unknown-tool 失败同样被标记）；其他 Agent 伪造同名工具的调用按现有 unknown-tool 失败正常显示，update_plan、spawn_subagent 与 registry 工具的事件不受影响。

历史消息接口 SHALL 省略 cite_sources 的占位行；clarification 与 suggest_follow_ups 的工具对仅在被接受（规范化 result 的 status 为 `awaiting_user` / `recorded`）时 SHALL 保留，因为客户端依靠它们还原交互卡片；被拒绝或尚无结果的调用占位行 SHALL 省略。模型侧的历史恢复 SHALL NOT 因该过滤丢行；transcript 重建对 suggest_follow_ups 工具对的处理见“后续建议由回合末的程序化步骤产生”。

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

### Requirement: 交互事件恢复与持久化不污染对话正文

clarification 和 follow_ups 事件 SHALL 进入既有 run Redis Stream，以便 Last-Event-ID resume 按原顺序恢复；事件 SHALL 携带 root agent 名，clarification 事件 SHALL 携带对应 tool_call_id。

两类工具的调用和结果 SHALL 通过现有 round-final batch 写入 tool_calls。交互事件本身 SHALL NOT 生成额外 MySQL 用户/assistant 消息，也 SHALL NOT 在 MessagesToAgentMessages 中变成 token、tool result 或用户正文。长期历史 SHALL 能通过工具 name、arguments 和规范化 result 还原已接受的问题与建议。

#### Scenario: 断线恢复保持事件顺序

- **WHEN** 客户端在 clarification 事件前断开并通过 Last-Event-ID 恢复
- **THEN** 恢复流包含 clarification、tool_result、agent_end 和带 awaiting 标志的 done，顺序与实时流一致

#### Scenario: 后续模型上下文只重放工具对

- **WHEN** clarification turn 完成后的下一 turn 重建历史
- **THEN** 模型看到 assistant tool_call、对应 tool result 和用户回答，但看不到独立 synthetic clarification/follow_ups 用户或 assistant 消息
