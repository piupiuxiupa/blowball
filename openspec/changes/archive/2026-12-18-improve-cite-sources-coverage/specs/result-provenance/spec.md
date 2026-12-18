## MODIFIED Requirements

### Requirement: 解码后精确包含校验与单次调用原子性

系统 SHALL 在候选 Markdown 解码后的 label 与工具 envelope、来源结构解码后的实际文本之间执行精确包含校验，SHALL NOT 直接对 JSON 或 Markdown 转义后的序列化整串匹配。系统 SHALL NOT 用模糊匹配、释义、翻译、单位换算、数值舍入、额外 LLM 调用或自然语言推理代替包含证明，也 SHALL NOT 为验证引用重新执行工具或发起网络请求。

label SHALL 保持来源中原始数字、精度、单位、日期、名称、术语或 URL 的表现形式。模型生成的换算值、同比、四舍五入值、翻译文本或自行拼接的表格行，即使语义可能正确，只要不是来源实际文本的逐字片段，SHALL 被拒绝。

原子性 SHALL 仅适用于顶层参数契约：非法 JSON、未知字段、缺失或空 `citations`、超过 20 项等错误 SHALL 拒绝整次调用且不返回 verified citations。候选链接的 Markdown 格式、显式空 `tool_call_id`、来源匹配、内容包含和规范渲染错误 SHALL 逐项独立处理，不得因一项失败丢弃同批其他成功项。

结果 SHALL 按输入相对顺序返回成功 `citations`，并以 `errors[]` 返回失败项的 1-based 输入 `index` 和脱敏 `error`。`errors` 在无失败时可省略；`citations` 即使为空也 SHALL 是数组。存在任一候选错误时 tool result SHALL 标记为错误以保留既有失败 round 语义，但其中的成功 citations 仍可供模型使用并进入当前 Run 的成功集合。候选项失败 SHALL NOT 产生 agent_error 或其他额外事件。

#### Scenario: JSON 与 Markdown 转义不影响文本校验

- **WHEN** MCP 原始结果 JSON 中的引号经过转义，候选 Markdown label 使用合法反斜杠转义，而二者解码后的文本一致
- **THEN** 工具按解码后文本判断包含关系，不因序列化转义产生假阴性

#### Scenario: 语义相近但文字不包含

- **WHEN** 来源文字为“YoY growth reached 0.12”，模型提交的候选 label 为“营收同比增长 12%”
- **THEN** 工具在 `errors[]` 中返回该候选的输入位置和精确包含失败原因，不推断二者语义等价

#### Scenario: 单位换算或舍入不能冒充原始值

- **WHEN** 来源文字包含 `12345678901.23 元`，模型提交的候选 label 为 `123.46 亿元`
- **THEN** 工具拒绝该候选链接，不把单位换算或舍入结果当作来源中的原始值

#### Scenario: 批次中部分候选失败

- **WHEN** 一次调用的第一条候选链接存在于来源结果，第二条来源歧义，第三条未出现在其目标来源结果中
- **THEN** 结果包含第一条的规范 Markdown，并在 `errors[]` 中依次返回位置 2、3 和对应脱敏原因，tool result 标记为错误，第一条成功结果仍被保留

#### Scenario: 全部候选失败

- **WHEN** 一次调用的所有候选均因来源或内容不匹配而失败
- **THEN** 结果包含空 `citations:[]` 和覆盖每个输入位置的 `errors[]`，不返回任何 verified:true

#### Scenario: 顶层参数仍原子拒绝

- **WHEN** 调用包含未知字段、`citations` 为空、超过 20 项或 JSON 无法严格解码
- **THEN** 整次调用返回错误，不执行逐项来源验证，也不返回部分成功 citations

#### Scenario: 多个候选逐项验证并指向同一来源

- **WHEN** 一次调用的两条候选链接使用同一 MCP 目标且 label 均通过校验
- **THEN** 结果按输入顺序为每条返回一条独立的 `content`、`markdown`、`verified:true` 和相同的实际 `tool_call_id`

### Requirement: 最终回答使用约束与普通工具轮次语义

启用溯源的交互式 root 提示词 SHALL 由代码注入，并要求模型：最终回答涉及本轮 MCP 或网页内容时，先由主 Agent 直接取得来源结果，再尽可能为回答用到的每个来源原始数字生成候选 Markdown 链接并调用 `cite_sources`。模型 SHALL 在调用前静默起草回答并尽量逐行逐列枚举数值，不得只选择重要或代表性数字。候选 label SHALL 逐字复制来源中的数字、日期、名称、术语或网址，不得改变数值、精度、单位或拼写，不提交句子、段落、换算值、翻译文本或模型自行生成的内容。每个来源可按需生成多条候选链接；同一来源多次成功调用时 SHALL 提供真实 `tool_call_id`。

每批 SHALL 至多 20 项；一批不足时模型 SHALL 拆成多批并尽可能并行调用，不得因一次调用、一批已满或每个来源已调用一次而提前停止。该上限只限制单批大小，不限制总调用数或总引用数。

工具结果 SHALL 告知模型成功项位于 `citations`、失败项位于带 1-based 输入位置的 `errors`。存在失败项时，模型 SHALL 只修正并重试这些项目一次，SHALL NOT 重交已成功项或原样重复失败调用；再次失败的项目保持未链接并继续完成回答。

模型 SHALL 在收到成功或部分成功结果后输出完整回答，并在对应位置原样使用所有适用的成功 `markdown`；同一来源和值的重复出现可复用同一已验证 Markdown。模型 SHALL NOT 因校验失败或工具撤回而省略用户要求的数据。未验证值可保留纯文本，但不得修改成功链接目标、使用失败候选或编造未验证的 `anchor_mcp:` 链接。需要引用的数据 SHALL 由 root 直接调用 MCP/webfetch 取得，不能只依赖子 Agent 返回的二手内容。

`cite_sources` SHALL 是非终态工具。成功或失败调用后，模型均在后续 round 继续生成回答；工具 SHALL NOT 修改 clarification、follow-ups、round cap 或 artifact gate。系统 SHALL NOT 直接改写最终正文。

自然结束时，若正文非空且某个已验证 `content` 出现在正文中、该 `content` 对应的任一已验证 `markdown` 均未出现，系统 SHALL 最多追加一次隐藏 user 纠正指令及漏采用的规范结果，要求模型重新输出完整回答并采用适用链接。相同 `content` 有多个来源时，只要正文已使用其中一个已验证链接即不触发纠正。纠正每个 Run 至多一次，第二次仍漏采用时按原样完成；指令经 live overlay 保留，不直接改写 `finalContent`，不产生 agent_error 或独立 SSE 事件。

可能触发引用纠正的模型轮次 SHALL 在事件进入共享 Hub 前缓冲 token/reasoning，只有 artifact 与引用 gate 均通过后才释放。被拒绝草稿 SHALL NOT 进入 SSE、MergeEvents 或持久化。缓冲期间 artifact 校验 SHALL 使用此前已接受文本与本轮完整结果，不得漏检尚未发布的当前回答。若中间工具等事件已迫使本轮输出提前释放，该轮 SHALL NOT 再触发引用纠正。

自然结束的两个分支 SHALL 先执行 artifact 格式 gate，再执行引用采用纠正。引用纠正 SHALL NOT 抢占最后一个格式纠正轮次；格式纠正后若没有剩余轮次，可放弃额外引用纠正并正常完成。

同一 assistant round 中的 `cite_sources` SHALL 只能引用此前已完成的工具轮次；与同轮并行执行的 MCP/webfetch 调用之间不得建立引用。该限制只使引用调用失败，SHALL NOT 阻止同轮其他独立工具按现有规则执行。

#### Scenario: 模型在确认后生成完整回答并使用规范引用

- **WHEN** 模型先提交候选链接、取得校验成功的 citations，随后生成最终回答
- **THEN** 模型自行组织完整正文并在对应内容位置原样写入返回的 markdown，无需后端全文替换

#### Scenario: 部分成功只重试失败项

- **WHEN** 一次调用返回两条成功 citations 和一条带输入位置的 error，模型随后修正该失败项
- **THEN** 下一次调用只提交失败项，不重交两条已成功候选，已验证 Markdown 仍保留在当前 Run 的成功集合中

#### Scenario: 校验失败不减少回答数据

- **WHEN** 某个来源数字再次校验失败或 cite_sources 已撤回
- **THEN** 模型仍输出完整请求数据，复用所有适用的已验证 Markdown；未验证数字可保留纯文本，但不得编造链接

#### Scenario: 明显漏采用时纠正一次

- **WHEN** 当前 Run 已有值 42 的规范 Markdown，自然回答包含纯文本 42 但未使用该值的任何已验证链接
- **THEN** 系统追加一次包含该规范结果的隐藏纠正指令，模型重新输出完整回答并采用适用链接；若再次仍漏采用，系统不再追加纠正并正常结束

#### Scenario: 重复值已有合法来源时不误纠正

- **WHEN** 同一值 42 分别验证出来源 A 和 B，最终回答已使用来源 A 的规范链接
- **THEN** 系统不因缺少来源 B 的链接而触发纠正，不把相同数字强制归属到另一来源

#### Scenario: 被拒绝草稿不进入输出或持久化

- **WHEN** 一个自然回答的 token/reasoning 尚在缓冲，随后 artifact 或引用 gate 要求纠正
- **THEN** 被拒绝草稿被丢弃，SSE、MergeEvents 和最终消息只包含通过 gate 的回答，不出现两版正文粘连

#### Scenario: 最后一轮优先保证格式硬约束

- **WHEN** 首版同时存在未采用引用和错误文件格式，且只剩一个 tool-enabled round
- **THEN** 系统先执行格式纠正，不因先执行引用纠正而在下一轮返回 artifact_format_mismatch；格式完成后可不再追加引用纠正

#### Scenario: 引用与同轮来源调用并行

- **WHEN** 模型在同一 assistant round 同时调用 webfetch 和引用该次预期结果的 cite_sources
- **THEN** cite_sources 因该来源尚未在此前完成轮次中记录而失败，webfetch 仍正常执行，模型可在取得结果后的下一轮重试引用

#### Scenario: 子 Agent 结果不被当成已验证来源

- **WHEN** 开启溯源的 root 收到包含 MCP 数值的子 Agent 结果，但 root 自己没有执行对应该数值的来源调用
- **THEN** 提示词要求 root 不得为该数值生成已验证 anchor_mcp 链接；若必须引用，应由 root 直接取得来源后再提交候选链接

### Requirement: 引用失败预算与工具撤回

仅在启用溯源的交互式 root Run 中，系统 SHALL 以 assistant round 为单位统计 `cite_sources` 失败：某 round 只要存在标记为失败的 `cite_sources` 调用（包括返回部分成功但同时存在 `errors[]` 的调用），即计为一个失败 round；某 round 存在该工具调用且全部成功时，连续失败计数清零；不含该工具调用的 round 不改变计数。关闭溯源的 Run 中，伪造的未启用调用 SHALL NOT 累计预算或触发撤回。

连续 3 个失败 round 后，系统 SHALL 在当前 Run 撤回 `cite_sources`：后续请求的 tools[] 不再包含该工具，其余工具保持不变；并在该 round 的状态消息之后追加一条隐藏 user 指令，要求模型不再调用该工具、继续输出完整回答且不得省略用户要求的数据。此前已验证的 Markdown SHALL 保持有效，模型 SHALL 在所有适用位置原样复用；未验证值可保留纯文本，但不得编造新链接。

撤回隐藏指令 SHALL 附带当前 Run 已成功规范引用的 JSON 快照，使长回合或 compaction 后仍可复用。该指令只存在于当前 turn 的模型上下文，经 live overlay 在 mid-turn compaction 后保留，SHALL NOT 产生消息行、`tool_calls` 行或 SSE 事件。

撤回后模型若仍调用 `cite_sources`，系统 SHALL 直接返回说明本回合已撤回、完整输出和成功引用复用规则的错误 tool result，不执行参数校验或来源匹配，也 SHALL NOT 继续累计预算。失败计数、成功集合与撤回状态 SHALL 仅限当前 Run；下一 Run 仅在再次开启溯源时重新提供该工具并清零计数，未开启时保持无工具和无台账。撤回 SHALL 记录一条 WARN 日志，SHALL NOT 产生 agent_error，也 SHALL NOT 改变 round cap。scheduled turn 与动态子 Agent 从不提供该工具，其伪造调用沿用现有 unknown-tool 路径，不适用本预算。

#### Scenario: 连续失败后撤回

- **WHEN** 开启溯源的模型连续 3 个 round 重发同一个会失败的 `cite_sources` 调用
- **THEN** 从第 4 个请求起 tools[] 不含 cite_sources，其余工具不变；上下文末尾带一条隐藏指令，模型随后给出完整回答，turn 正常结束，不触及 round cap

#### Scenario: 撤回保留已有成功引用

- **WHEN** 当前 Run 已有一条成功规范 Markdown，随后连续 3 个失败 round 触发撤回
- **THEN** 最新隐藏指令包含该成功结果，明确要求完整回答、不得省略数据，并在适用位置复用已验证 Markdown，而不是要求回答不带引用

#### Scenario: 成功 round 重置计数

- **WHEN** 连续两个失败 round 之后出现一轮全部成功的引用，之后再出现两个失败 round
- **THEN** 工具未被撤回，上下文中没有隐藏指令

#### Scenario: 同轮成功与失败并存仍计为失败

- **WHEN** 连续 3 个 round 各包含一次成功和一次失败的 `cite_sources` 调用
- **THEN** 工具被撤回，但每次调用的成功 citations 均已进入成功集合，可在最终回答中复用

#### Scenario: 撤回后仍调用

- **WHEN** 撤回后模型再次调用 `cite_sources`，且参数本可通过校验
- **THEN** 调用返回已撤回的错误 tool result，不返回新的 verified:true，并提醒模型完整输出及复用既有成功引用

#### Scenario: 撤回不跨 Run

- **WHEN** 同一 root agent 开始下一个同样开启溯源的 Run
- **THEN** tools[] 重新包含 cite_sources，失败计数和成功集合从零开始，隐藏指令不再出现

#### Scenario: 关闭的 Run 不继承撤回状态

- **WHEN** 上一 Run 已撤回 cite_sources，下一 Run 未开启溯源
- **THEN** 新 Run 的 tools[] 和提示词均不含溯源能力，伪造调用只得到未启用错误，不出现撤回隐藏指令
