# result-provenance Specification

## Purpose

定义交互式 root Agent 对当前 Run 工具结果进行来源验证、生成规范引用，以及相关失败控制、持久化和历史重建语义。

## Requirements

### Requirement: 引用工具的可见性与参数契约

系统 SHALL 为交互式 root Confucius 合成 `cite_sources` function tool，并在 registry dispatch 前拦截。该工具 SHALL NOT 注册进 `tool.Registry`，SHALL NOT 要求 `agents.confucius.tools` 配置名称，也 SHALL NOT 出现在动态子 Agent 或 scheduled turn 的 tools[] 中。

工具 SHALL 以“一次调用一个来源”的形态接收参数：顶层仅允许 `type`、`values`、`tool_call_id`、`mcp_server`、`mcp_tool`、`url` 字段，`type` 与 `values` 必填。`type` SHALL 为 `mcp` 或 `internet`；`type=mcp` 时 `mcp_server`、`mcp_tool` SHALL 非空且 `url` SHALL 缺省；`type=internet` 时 `url` SHALL 为绝对 http(s) URL 且两个 MCP 字段 SHALL 缺省；`tool_call_id` 为可选非空字符串。`values` SHALL 包含 1–20 项并保持输入顺序，每项 trim 后 SHALL 为非空单行值，普通值至多 80 runes，值本身为 http(s) URL 时至多 500 runes。工具 schema 和服务端参数校验 SHALL 拒绝未知字段，SHALL NOT 接受逐项携带来源字段的引用数组。类型专属字段的校验错误 SHALL 点名必须省略的字段，并列出该类型应提交的字段。

交互式 root 的 tools[] 含有直接注册的 operator MCP 工具时，`cite_sources` 的工具描述 SHALL 逐一列出这些工具在 tools[] 中的注册名称及其所属 server 名，作为引用它们时的 `mcp_server`；SHALL NOT 列出该 agent 未持有的 operator 工具，SHALL NOT 改写任何其他工具的描述。tools[] 中不含此类工具时，`cite_sources` 的描述 SHALL 保持不变。schema 中 `mcp_server` 的说明 SHALL 标明它是 server 名而非工具名。

#### Scenario: 交互式 root 获得合成工具

- **WHEN** 系统为一个交互式 turn 构建 root Confucius 的 tools[]
- **THEN** tools[] 包含 cite_sources，即使 agents.confucius.tools 未配置该名称，registry 中也不存在同名 ToolSpec

#### Scenario: operator MCP 工具的 server 名对模型可见

- **WHEN** 交互式 root 的 tools[] 含 server 为 GilData 的 operator MCP 工具 FinGeneralQuery，同一 server 另有未授权给该 agent 的工具
- **THEN** cite_sources 的描述列出 `FinGeneralQuery → "GilData"`，模型无需在系统提示中查找即可填对 `mcp_server`；未授权的工具不被列出，FinGeneralQuery 自身的描述保持不变

#### Scenario: 非目标 Agent 不可见

- **WHEN** 动态子 Agent 或 scheduled turn 的模型伪造 cite_sources 调用
- **THEN** 系统按现有 unknown-tool 路径返回错误，不访问任何来源台账，也不生成引用结果

#### Scenario: 类型专属字段不匹配

- **WHEN** MCP 调用携带 url、internet 调用携带 mcp_server，或任一携带未知字段
- **THEN** 服务端拒绝该次调用并返回错误 tool result，不生成任何引用 Markdown；类型专属字段的错误点名要省略的字段，并列出该类型应提交的字段

#### Scenario: 不适用字段被占位符填满

- **WHEN** internet 调用在合法的 `type`、`url`、`values` 之外还带有 `"."` 之类的 `mcp_server`、`mcp_tool`
- **THEN** 服务端因这两个字段被禁止而拒绝，错误要求省略它们并只提交 `type`、`url`、`values`

#### Scenario: 整句或整段不能作为引用值

- **WHEN** `values` 中某项含换行，或普通值超过 80 runes（值本身为 URL 时超过 500 runes）
- **THEN** 服务端拒绝该次调用并返回错误 tool result，错误信息要求只提交被引用的原子值

### Requirement: 当前 Run 来源台账

系统 SHALL 在每次交互式 root Run 开始时创建独立来源台账，并仅在 root 直接执行的 registry 工具产生 `status=0` 结果时记录来源。台账 SHALL 使用实际 `tool_call_id` 标识每次调用，支持并发工具调用的安全写入，并在 Run 结束后释放；不同用户、session 或 Run SHALL NOT 共享可变来源记录。

来源适配 SHALL 遵循以下规则：

- 用户 `mcp_call` 以来参中的 `server`、`tool` 为身份，以结果 `content[]` 中每个 `type=text` 项的解码后 `text` 为独立可搜索片段；spill 结果仅以实际返回的 `preview` 为可搜索片段，SHALL NOT 读取 spill `path` 补充内容。
- operator MCP proxy 以现有 server→tool 归属表确定 server，以 tools[] 中完整 registered tool 名称（含配置 prefix）为 `mcp_tool`，文本提取规则与 MCP content[] 相同。
- `webfetch` 同时记录请求 URL 和返回结果中的最终 URL，以解码后 `body` 为可搜索文本；输出来源时 SHALL 使用最终 URL。

#### Scenario: 三类成功调用进入台账

- **WHEN** root 分别成功执行一次用户 mcp_call、operator MCP proxy 和 webfetch
- **THEN** 台账分别保存对应 tool_call_id、规范 server/tool 或 URL 身份和实际返回的可搜索文本，且不需要重新请求远端

#### Scenario: operator MCP 与内置工具同名

- **WHEN** 内置 webfetch 未启用，operator MCP catalog 明确将名称 webfetch 归属 server docs，且该代理返回 MCP content[] 文本
- **THEN** 台账优先按 catalog 记录为 docs/webfetch 的 MCP 来源，不使用网页适配器，后续可按该真实身份生成 anchor_mcp 引用

#### Scenario: 失败结果不可引用

- **WHEN** 工具执行失败、结果渲染失败或 envelope status 非 0
- **THEN** 该次调用不成为可引用来源，即使错误文本中恰好包含后续提交的 value

#### Scenario: 大结果和摘要的校验边界

- **WHEN** MCP 结果发生 spill，或 webfetch body 经过 digest/truncation
- **THEN** 系统只校验实际返回的 preview/body，不读取 spill 文件、不保留 digest 前原文，也不宣称被截掉或摘要前的内容已验证

### Requirement: 来源匹配与歧义消除

引用工具 SHALL 先按当前 Run 的来源身份筛选，再以内容包含结果确定唯一记录。未提供 `tool_call_id` 时，MCP 候选 SHALL 同时匹配 `mcp_server` 和 `mcp_tool`；internet 候选的输入 `url` SHALL 匹配实际请求 URL 或最终 URL。只有恰好一条成功记录包含该 `value` 时才可接受。

存在多条满足条件的记录时，系统 SHALL 返回歧义错误并要求模型补充对应 `tool_call_id`，且 SHALL 在错误中列出候选 `tool_call_id`，SHALL NOT 按时间、参数相似度或最近一次调用静默选择。提供 `tool_call_id` 时，系统 SHALL 只检查该记录，并要求其类型和全部来源字段与输入一致。

定位失败时，错误 SHALL 区分原因并说明修正方式，SHALL NOT 把所有失败都报告为同一种“不匹配”：`tool_call_id` 不对应本轮任何来源调用（应省略它，或改用此前成功的 webfetch/MCP 调用的真实 ID）；来源身份在本轮没有成功调用（internet 应原样复制 webfetch 请求或返回的 URL，MCP 应原样复制此前成功调用的 server/tool 名称）；来源存在但未逐字包含该 value（应从来源结果原样复制）。错误 SHALL NOT 回显模型提交的 URL、server 或 tool。

#### Scenario: 内容使同类调用唯一

- **WHEN** 同一 MCP server/tool 在本轮执行两次，第一次结果为“可用性 99.9%”，第二次为“可用性 99.95%”，模型未提供 tool_call_id 而 value 为“99.95%”
- **THEN** 工具唯一选择第二次调用并返回其实际 tool_call_id

#### Scenario: 同类调用内容重复

- **WHEN** 同一 MCP server/tool 的两次成功结果都包含所提交的 value，且输入未提供 tool_call_id
- **THEN** 工具返回歧义错误，不生成 Markdown，并在错误中列出这两个 tool_call_id 供模型选择

#### Scenario: 显式调用 ID 仍校验身份和内容

- **WHEN** 模型提供的 tool_call_id 不存在、属于其他来源、对应失败调用，或其结果不包含该 value
- **THEN** 工具拒绝该引用，不因显式 ID 绕过来源或内容校验

#### Scenario: 占位 tool_call_id 被指向自身

- **WHEN** 模型提供的 tool_call_id（例如 `"."`）不对应本轮任何来源调用，而来源身份与 value 本可匹配
- **THEN** 错误说明 tool_call_id 不对应本轮的来源调用并要求省略它，不把失败归因于 value

#### Scenario: 来源存在但未逐字包含

- **WHEN** 本轮存在身份匹配的成功来源，但没有一条逐字包含所提交的 value
- **THEN** 错误说明来源已返回但拼写不一致，要求从来源结果原样复制 value

#### Scenario: 网页重定向可按原 URL 或最终 URL 匹配

- **WHEN** 一次 webfetch 从原 URL 跳转到最终 URL，模型使用其中任一 URL 登记引用
- **THEN** 工具可以定位该次调用，但成功结果中的 Markdown 始终使用最终 URL

### Requirement: 解码后精确包含校验与单次调用原子性

系统 SHALL 在工具 envelope 和来源结构解码后的实际文本中执行 `value` 精确包含校验，SHALL NOT 直接对 JSON 转义后的序列化整串匹配。系统 SHALL NOT 用模糊匹配、释义、单位换算、额外 LLM 调用或自然语言推理代替包含证明，也 SHALL NOT 为验证引用重新执行工具或发起网络请求。

一次调用 SHALL 具有原子性：其任一值存在参数错误、来源不存在、内容不匹配或来源歧义时，整个调用返回错误 tool result，不返回部分成功 citations，不产生 agent_error 或其他额外事件。

#### Scenario: JSON 转义不影响文本校验

- **WHEN** MCP 原始结果 JSON 中的引号经过转义，而解码后的 text 包含模型提交的带相同引号的 value
- **THEN** 工具按解码后文本判断包含关系，不因 JSON 转义产生假阴性

#### Scenario: 语义相近但文字不包含

- **WHEN** 来源文字为“YoY growth reached 0.12”，模型提交的 value 为“营收同比增长 12%”
- **THEN** 工具因精确包含失败而拒绝该引用，不推断二者语义等价

#### Scenario: 批次中任一值失败

- **WHEN** 一次调用的 `values` 中第一项存在于来源结果，而第二项并未出现在该来源结果中
- **THEN** 整个调用返回错误，不返回第一项的可用 Markdown，模型可在后续 round 修正整批参数

#### Scenario: 多个值逐个渲染并指向同一来源

- **WHEN** 一次 MCP 调用的 `values` 含两项且均通过校验
- **THEN** 结果按输入顺序为每个值返回一条独立的 `content`、`markdown`、`verified:true` 和相同的实际 `tool_call_id`

### Requirement: 规范 Markdown 与成功结果形状

校验成功后，工具 SHALL 按输入顺序为每个 `value` 返回 `content`、`markdown`、`verified:true` 和实际 `tool_call_id`。MCP 的 `markdown` SHALL 为 `[value](anchor_mcp:mcp__<server>__<tool>)`，其中 tool 为规范来源身份；internet 的 `markdown` SHALL 为 `[value](<所选 webfetch 记录的最终 URL>)`。

后端 SHALL 统一转义 label 的链接、自动链接、图片、强调、代码、删除线等行内 Markdown 语法，并对目标中的空格、括号、反斜杠等字符进行安全编码；反斜杠 SHALL 编码为 `%5C`，已有百分号编码 SHALL 保持不变。含任何换行的 value，以及超过 80 runes 的普通 value（值本身为 http(s) URL 时上限为 500 runes），SHALL 在参数校验和 renderer 路径均被拒绝，不得返回 verified:true。internet 输出 SHALL 仅允许 http(s) 目标；请求 URL 或最终 URL 带 userinfo 时 SHALL 拒绝，且错误结果不得回显用户名或密码。模型提交的 URL、MCP server/tool 或 tool_call_id SHALL NOT 绕过实际来源记录直接成为链接目标。请求 headers、MCP auth 和其他凭据 SHALL NOT 进入引用结果。

#### Scenario: MCP 与网页引用格式

- **WHEN** 一项 MCP 引用和一项网页引用均通过校验
- **THEN** 结果分别包含 `[value](anchor_mcp:mcp__servername__toolname)` 形态和普通 `[value](https://...)` Markdown，且每项 verified 为 true、tool_call_id 指向实际调用

#### Scenario: operator MCP 保留注册工具名

- **WHEN** operator MCP server 为 calc、配置 prefix 为 remote_、实际 tools[] 名称为 remote_add
- **THEN** 成功 anchor 使用 `anchor_mcp:mcp__calc__remote_add`，不擅自剥离 prefix 或猜测远端工具名

#### Scenario: 特殊字符不破坏 Markdown

- **WHEN** 通过校验的 value 含方括号，或最终 URL 含空格、括号
- **THEN** 后端返回转义或百分号编码后的合法 Markdown，而不是原样拼接出额外链接结构

#### Scenario: URL userinfo 不进入引用结果

- **WHEN** 输入 URL 或所选 webfetch 最终 URL 为 `https://alice:secret@example.com/a`
- **THEN** 引用被拒绝，不返回 Markdown 或 verified:true，且错误内容不包含 alice 或 secret

#### Scenario: 自动链接与行内语法被限制在引用 label 内

- **WHEN** 通过校验的 value 为 `See <https://other.example> *now* & ~~old~~`
- **THEN** renderer 转义尖括号及其他行内标记，返回的 Markdown 只把该 label 指向实际来源，不产生额外自动链接

#### Scenario: 换行分段不生成已验证引用

- **WHEN** value 包含 `\n\n`、带空白字符的等价段落分隔符，或任意单个换行
- **THEN** 参数校验或 renderer 明确拒绝，不返回 verified:true 或部分 Markdown

### Requirement: 最终回答使用约束与普通工具轮次语义

root 提示词 SHALL 要求模型：最终回答涉及本轮 MCP 或网页内容时，在来源结果返回后先调用 `cite_sources`，每个来源一次调用，只提交结论引用到的原子值（数字、日期、名称、术语或网址），不提交句子或段落；并在最终回答的对应引用位置原样使用成功结果中的 `markdown`；模型不得修改链接目标、使用校验失败项或编造未验证来源。

工具描述与 root 提示词 SHALL 给出退出规则：`cite_sources` 调用失败时，修正错误所报的问题后对该来源最多重试一次；再次失败则放弃该引用继续回答，不得原样重复失败的调用。

`cite_sources` SHALL 是非终态工具。成功或失败调用后，模型均在后续 round 继续生成回答（连续失败触及预算时的撤回见下一项要求）；工具 SHALL NOT 修改 finalContent、clarification、follow-ups、round cap 或 artifact gate。系统 SHALL NOT 在最终 token 后检查、追加或改写回答，模型未调用或未采用 Markdown 时仍按既有终局路径完成。

同一 assistant round 中的 `cite_sources` SHALL 只能引用此前已完成的工具轮次；与同轮并行执行的 MCP/webfetch 调用之间不得建立引用。该限制只使引用调用失败，SHALL NOT 阻止同轮其他独立工具按现有规则执行。

#### Scenario: 模型在最终回答中使用规范引用

- **WHEN** 模型取得校验成功的 citations 后生成最终回答
- **THEN** 提示词要求其在对应内容位置原样写入 markdown，最终正文与既有 token/persistence 路径保持一致，无需全文替换或额外 LLM 轮次

#### Scenario: 引用与同轮来源调用并行

- **WHEN** 模型在同一 assistant round 同时调用 webfetch 和引用该次预期结果的 cite_sources
- **THEN** cite_sources 因该来源尚未在此前完成轮次中记录而失败，webfetch 仍正常执行，模型可在取得结果后的下一轮重试引用

#### Scenario: 未调用工具不触发服务端改写

- **WHEN** 本轮存在 MCP/webfetch 调用，但模型直接生成未包含规范 Markdown 的最终回答
- **THEN** 系统按现有正常完成路径处理，不自动追加事实依据、不重写正文，也不把提示词约束宣称为后端硬保证

### Requirement: 引用失败预算与工具撤回

交互式 root Run SHALL 以 assistant round 为单位统计 `cite_sources` 失败：某 round 只要存在失败的 `cite_sources` 调用，即计为一个失败 round；某 round 存在该工具调用且全部成功时，连续失败计数清零；不含该工具调用的 round 不改变计数。

连续 3 个失败 round 后，系统 SHALL 在当前 Run 撤回 `cite_sources`：后续请求的 tools[] 不再包含该工具，其余工具保持不变；并在该 round 的状态消息之后追加一条隐藏 user 指令，要求模型不再调用该工具、继续完成当前任务，并在不新增引用链接的情况下给出最终回答，此前已验证的 Markdown 仍可原样使用。该指令只存在于当前 turn 的模型上下文（经 live overlay 在 mid-turn compaction 后保留），SHALL NOT 产生消息行、`tool_calls` 行或 SSE 事件。

撤回后模型若仍调用 `cite_sources`，系统 SHALL 直接返回说明本回合已撤回的错误 tool result，不执行参数校验或来源匹配，也 SHALL NOT 继续累计预算。失败计数与撤回状态 SHALL 仅限当前 Run，新 Run 重新提供该工具。撤回 SHALL 记录一条 WARN 日志，SHALL NOT 产生 agent_error，也 SHALL NOT 改变 round cap。scheduled turn 与动态子 Agent 从不提供该工具，其伪造调用沿用现有 unknown-tool 路径，不适用本预算。

#### Scenario: 连续失败后撤回

- **WHEN** 模型连续 3 个 round 重发同一个会失败的 `cite_sources` 调用
- **THEN** 从第 4 个请求起 tools[] 不含 cite_sources，其余工具不变；这 3 个失败 round 之后的上下文末尾带一条隐藏指令；模型随后给出最终回答，turn 正常结束，不触及 round cap

#### Scenario: 成功 round 重置计数

- **WHEN** 连续两个失败 round 之后出现一轮全部成功的引用，之后再出现两个失败 round
- **THEN** 工具未被撤回，上下文中没有隐藏指令

#### Scenario: 同轮成功与失败并存仍计为失败

- **WHEN** 连续 3 个 round 各包含一次成功和一次失败的 `cite_sources` 调用
- **THEN** 工具被撤回

#### Scenario: 撤回后仍调用

- **WHEN** 撤回后模型再次调用 `cite_sources`，且参数本可通过校验
- **THEN** 调用返回已撤回的错误 tool result，不返回 `verified:true`

#### Scenario: 撤回不跨 Run

- **WHEN** 同一 root agent 开始下一个 Run
- **THEN** tools[] 重新包含 cite_sources，失败计数从零开始，隐藏指令不再出现

### Requirement: 持久化、重建与时间边界

`cite_sources` 的 assistant tool_call 和规范化 tool result SHALL 带 `internal` 标记进入既有 run 事件流，并通过现有 round-final batch 写入 `tool_calls`；这些工具事件 SHALL NOT 下发给客户端。历史消息接口 SHALL 省略 cite_sources 的占位行。系统 SHALL NOT 为引用新增独立 MySQL 消息类型、SSE 事件、Redis key 或数据库表。

后续历史重建 SHALL 将引用工具对作为普通模型 transcript 重放，最终回答中的 Markdown 作为 assistant 正文保留。来源台账 SHALL NOT 跨 turn 重建；旧 turn 的工具结果即使仍在 MySQL 中，也不能在后续 turn 被 `cite_sources` 当作本轮来源使用。

#### Scenario: 历史重放保留引用工具对

- **WHEN** 一个包含成功 cite_sources 调用的 turn 完成后重新加载并在下一 turn 重建上下文
- **THEN** 模型历史包含该工具调用及规范结果，最终 assistant Markdown 保持原样，不生成额外用户/assistant 消息或引用事件
- **AND** 历史消息接口不返回该调用的占位行，客户端事件流从未出现它的 tool_call/tool_result

#### Scenario: 后续 turn 不能补引旧来源

- **WHEN** 新 turn 的模型使用上一 turn 的 tool_call_id 或相同 server/tool、URL 登记引用，而当前 Run 未重新执行该来源
- **THEN** 工具返回来源不存在错误，不读取历史 tool_calls 来绕过当前 Run 边界
