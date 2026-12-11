# result-provenance Specification

## Purpose

定义交互式 root Agent 对当前 Run 工具结果进行来源验证、生成规范引用，以及相关失败控制、持久化和历史重建语义。

## Requirements

### Requirement: 按消息请求启用结果溯源

`POST /api/v1/sessions/{session_id}/messages` SHALL 接受可选布尔字段 `cite_sources`，缺省、未提供和显式 `false` 均表示当前 turn 不启用溯源，只有显式 `true` 表示启用。该选择 SHALL 按 turn 独立解析，不得从上一 turn、会话镜像或部署配置继承。

只有启用该字段的交互式 root Run SHALL 获得 `cite_sources`、当前 Run 来源台账和代码管理的 Source Citations 提示词。关闭时 tools[] 和系统提示词 SHALL NOT 包含溯源能力，系统 SHALL NOT 创建来源台账。动态子 Agent 和 scheduled turn 无论请求或历史如何均 SHALL NOT 启用该能力。

#### Scenario: 缺省请求不启用溯源

- **WHEN** 交互式消息请求省略 `cite_sources`，或携带 `cite_sources:false`
- **THEN** 当前 root tools[] 不含 cite_sources，系统提示词不含 Source Citations，Run 不创建来源台账

#### Scenario: 显式开启只影响当前 turn

- **WHEN** 一个交互式消息请求携带 `cite_sources:true`，同一会话的下一请求省略该字段
- **THEN** 第一个 turn 按本规格启用完整溯源能力
- **AND** 第二个 turn 恢复为关闭，不继承第一个 turn 的工具、提示词、台账或失败状态

#### Scenario: 关闭的交互式 root 伪造调用

- **WHEN** 当前 turn 未启用溯源，模型仍调用 cite_sources
- **THEN** 系统返回说明本回合未启用溯源的错误 tool result，不校验候选链接、不访问来源台账，也不累计失败预算

#### Scenario: 子 Agent 与 scheduled turn 始终不启用

- **WHEN** 交互式 root 开启溯源后派生子 Agent，或执行一个 scheduled turn
- **THEN** 子 Agent 和 scheduled root 的 tools[] 均不含 cite_sources，系统提示词不含 Source Citations，也不创建引用台账

### Requirement: 引用工具的可见性与参数契约

当前 turn 启用 `cite_sources` 时，系统 SHALL 为交互式 root Confucius 合成 `cite_sources` function tool，并在 registry dispatch 前拦截。该工具 SHALL NOT 注册进 `tool.Registry`，SHALL NOT 要求 `agents.confucius.tools` 配置名称，也 SHALL NOT 出现在动态子 Agent 或 scheduled turn 的 tools[] 中。

工具 SHALL 接收顶层唯一字段 `citations`，其值为 1–20 项并保持输入顺序。每项 SHALL 仅包含必填 `markdown` 和可选非空 `tool_call_id`；`markdown` SHALL 恰好是一条候选行内 Markdown 链接，不得包含额外前后文、图片、自动链接、嵌套链接或换行。工具 schema 和服务端参数校验 SHALL 拒绝未知字段，SHALL NOT 接受旧版顶层 `type`、`values`、`mcp_server`、`mcp_tool`、`url`，也 SHALL NOT 接受逐项重复独立的来源字段。

候选链接的解码后 label SHALL 是待验证的单个原始值，trim 后非空且为单行；普通值至多 80 runes，label 本身为 http(s) URL 时至多 500 runes。候选目标 SHALL 仅为 `anchor_mcp:mcp__<server>__<tool>` 或绝对 http(s) URL。类型、来源身份和值不再作为彼此分离的模型参数提交。

交互式 root 的 tools[] 含有直接注册的 operator MCP 工具且溯源启用时，`cite_sources` 的工具描述 SHALL 逐一列出这些工具在 tools[] 中的注册名称及其所属 server 名，供模型生成正确的 `anchor_mcp` 目标；SHALL NOT 列出该 agent 未持有的 operator 工具，SHALL NOT 改写任何其他工具的描述。tools[] 中不含此类工具时，`cite_sources` 的描述 SHALL 保持不变。工具描述 SHALL 给出 MCP 和网页候选链接的准确格式。

#### Scenario: 开启的交互式 root 获得合成工具

- **WHEN** 系统为一个 `cite_sources:true` 的交互式 turn 构建 root Confucius 的 tools[]
- **THEN** tools[] 包含 cite_sources，即使 agents.confucius.tools 未配置该名称，registry 中也不存在同名 ToolSpec

#### Scenario: operator MCP 工具的 server 名对模型可见

- **WHEN** 开启溯源的交互式 root 的 tools[] 含 server 为 GilData 的 operator MCP 工具 FinGeneralQuery，同一 server 另有未授权给该 agent 的工具
- **THEN** cite_sources 的描述列出 `FinGeneralQuery → "GilData"` 和对应 anchor_mcp 格式，模型无需在系统提示中查找即可生成正确目标；未授权的工具不被列出，FinGeneralQuery 自身的描述保持不变

#### Scenario: 非目标 Agent 不可见

- **WHEN** 动态子 Agent 或 scheduled turn 的模型伪造 cite_sources 调用
- **THEN** 系统按现有 unknown-tool 路径返回错误，不访问任何来源台账，也不生成引用结果

#### Scenario: 旧版参数被拒绝

- **WHEN** 调用仍提交旧版 `type`、`values`、独立 `mcp_server`/`mcp_tool`/`url`，或逐项携带这些字段
- **THEN** 服务端因未知或已移除字段拒绝该次调用并返回错误 tool result，不生成任何 verified Markdown

#### Scenario: 候选链接携带额外字段

- **WHEN** 某 citation 除 `markdown` 和可选 `tool_call_id` 外还带有 `label`、`type` 或其他未知字段
- **THEN** 服务端拒绝该次调用，错误指出允许提交的字段

#### Scenario: 整句或整段不能作为引用 label

- **WHEN** 候选链接的解码后 label 含换行，或普通 label 超过 80 runes（label 本身为 URL 时超过 500 runes）
- **THEN** 服务端拒绝该次调用并返回错误 tool result，错误信息要求只提交被引用的原始原子值

### Requirement: 当前 Run 来源台账

系统 SHALL 仅在 `cite_sources:true` 的交互式 root Run 开始时创建独立来源台账，并仅在 root 直接执行的 registry 工具产生 `status=0` 结果时记录来源。关闭溯源的 Run SHALL NOT 创建或写入台账。台账 SHALL 使用实际 `tool_call_id` 标识每次调用，支持并发工具调用的安全写入，并在 Run 结束后释放；不同用户、session 或 Run SHALL NOT 共享可变来源记录。

来源适配 SHALL 遵循以下规则：

- 用户 `mcp_call` 以来参中的 `server`、`tool` 为身份，以结果 `content[]` 中每个 `type=text` 项的解码后 `text` 为独立可搜索片段；spill 结果仅以实际返回的 `preview` 为可搜索片段，SHALL NOT 读取 spill `path` 补充内容。
- operator MCP proxy 以现有 server→tool 归属表确定 server，以 tools[] 中完整 registered tool 名称（含配置 prefix）为 `mcp_tool`，文本提取规则与 MCP content[] 相同。
- `webfetch` 同时记录请求 URL 和返回结果中的最终 URL，以解码后 `body` 为可搜索文本；输出来源时 SHALL 使用最终 URL。

#### Scenario: 三类成功调用进入台账

- **WHEN** 开启溯源的 root 分别成功执行一次用户 mcp_call、operator MCP proxy 和 webfetch
- **THEN** 台账分别保存对应 tool_call_id、规范 server/tool 或 URL 身份和实际返回的可搜索文本，且不需要重新请求远端

#### Scenario: operator MCP 与内置工具同名

- **WHEN** 内置 webfetch 未启用，operator MCP catalog 明确将名称 webfetch 归属 server docs，且该代理返回 MCP content[] 文本
- **THEN** 台账优先按 catalog 记录为 docs/webfetch 的 MCP 来源，不使用网页适配器，后续可按该真实身份验证 anchor_mcp 候选链接

#### Scenario: 失败结果不可引用

- **WHEN** 工具执行失败、结果渲染失败或 envelope status 非 0
- **THEN** 该次调用不成为可引用来源，即使错误文本中恰好包含后续提交的 label

#### Scenario: 大结果和摘要的校验边界

- **WHEN** MCP 结果发生 spill，或 webfetch body 经过 digest/truncation
- **THEN** 系统只校验实际返回的 preview/body，不读取 spill 文件、不保留 digest 前原文，也不宣称被截掉或摘要前的内容已验证

### Requirement: 来源匹配与歧义消除

引用工具 SHALL 从每条候选 Markdown 中解析并解码 label 和来源目标，再按当前 Run 的来源身份筛选并以内容包含结果确定唯一记录。`anchor_mcp:mcp__<server>__<tool>`  SHALL 解码为 MCP server 与完整注册工具名；http(s) 候选目标 SHALL 匹配 webfetch 的实际请求 URL 或最终 URL。其他 scheme、空 server/tool、非法百分号编码或无法解析的目标 SHALL 被拒绝。

未提供 `tool_call_id` 时，MCP 候选 SHALL 同时匹配解码后的 server 和 tool，internet 候选 SHALL 匹配 URL；只有恰好一条成功记录包含解码后的 label 时才可接受。存在多条满足条件的记录时，系统 SHALL 返回歧义错误并要求模型补充对应 `tool_call_id`，且 SHALL 在错误中列出候选 `tool_call_id`，SHALL NOT 按时间、参数相似度或最近一次调用静默选择。提供 `tool_call_id` 时，系统 SHALL 只检查该记录，并要求其来源身份与候选目标一致、结果包含 label。

定位失败时，错误 SHALL 区分原因并说明修正方式，SHALL NOT 把所有失败都报告为同一种“不匹配”：`tool_call_id` 不对应本轮任何来源调用（应省略它，或改用此前成功的 webfetch/MCP 调用的真实 ID）；候选目标在本轮没有成功调用（应从此前成功调用的真实 server/tool 或 webfetch URL 重新生成链接）；来源存在但未逐字包含该 label（应从来源结果原样复制，不得换算或改写）。错误 SHALL NOT 回显模型提交的 URL、server 或 tool。

#### Scenario: 内容使同类调用唯一

- **WHEN** 同一 MCP server/tool 在本轮执行两次，第一次结果为“可用性 99.9%”，第二次为“可用性 99.95%”，模型未提供 tool_call_id 而候选链接 label 为“99.95%”，目标指向该 server/tool
- **THEN** 工具唯一选择第二次调用并返回其实际 tool_call_id

#### Scenario: 同类调用内容重复

- **WHEN** 同一 MCP server/tool 的两次成功结果都包含候选链接的 label，且输入未提供 tool_call_id
- **THEN** 工具返回歧义错误，不生成 verified Markdown，并在错误中列出这两个 tool_call_id 供模型选择

#### Scenario: 显式调用 ID 仍校验身份和内容

- **WHEN** 模型提供的 tool_call_id 不存在、属于其他来源、对应失败调用，或其结果不包含候选 label
- **THEN** 工具拒绝该引用，不因显式 ID 绕过来源或内容校验

#### Scenario: 占位 tool_call_id 被指向自身

- **WHEN** 模型提供的 tool_call_id（例如 `"."` 或工具名）不对应本轮任何来源调用，而来源身份与 label 本可匹配
- **THEN** 错误说明 tool_call_id 不对应本轮的来源调用并要求省略它，不把失败归因于 label

#### Scenario: 来源存在但未逐字包含

- **WHEN** 本轮存在目标匹配的成功来源，但没有一条逐字包含候选链接解码后的 label
- **THEN** 错误说明来源已返回但拼写不一致，要求从来源结果原样复制 label

#### Scenario: 网页重定向可按原 URL 或最终 URL 匹配

- **WHEN** 一次 webfetch 从原 URL 跳转到最终 URL，模型使用其中任一 URL 生成候选链接
- **THEN** 工具可以定位该次调用，但成功结果中的 Markdown 始终使用最终 URL

候选与台账的 internet URL SHALL 在比较前使用同一个 Markdown 目标安全规范化，使台账原始 URL 中的括号与候选的 `%28`/`%29` 表达可以匹配，且已有百分号编码不得被二次编码。MCP 的规范目标 SHALL 将 server/tool 中每个 `_` 编码为 `%5F`，使原始 `__` 只作为分隔符；含多个或重叠原始双下划线的歧义候选 SHALL 被拒绝并提示编码方式，解码后的 server/tool 再与台账匹配。

#### Scenario: 含括号的网页 URL 编码后可验证

- **WHEN** 本轮 webfetch 的请求和最终 URL 均为 `https://example.com/report(2026)`，模型提交 `[原始值](https://example.com/report%282026%29)` 并可附带真实 tool_call_id
- **THEN** 工具能匹配该来源，成功结果保留最终 URL 的 `%28`/`%29` 安全编码，不因原始/编码形式不同而拒绝

#### Scenario: MCP 下划线与分隔符无损往返

- **WHEN** 真实来源身份分别为 `data__prod/lookup`、`data_/lookup` 或 `data/remote__add`
- **THEN** 规范目标分别使用 `data%5F%5Fprod__lookup`、`data%5F__lookup`、`data__remote%5F%5Fadd`，解析后恢复原始 server/tool 并能匹配台账

### Requirement: 解码后精确包含校验与单次调用原子性

系统 SHALL 在候选 Markdown 解码后的 label 与工具 envelope、来源结构解码后的实际文本之间执行精确包含校验，SHALL NOT 直接对 JSON 或 Markdown 转义后的序列化整串匹配。系统 SHALL NOT 用模糊匹配、释义、翻译、单位换算、数值舍入、额外 LLM 调用或自然语言推理代替包含证明，也 SHALL NOT 为验证引用重新执行工具或发起网络请求。

label SHALL 保持来源中原始数字、精度、单位、日期、名称、术语或 URL 的表现形式。模型生成的换算值、同比、四舍五入值、翻译文本或自行拼接的表格行，即使语义可能正确，只要不是来源实际文本的逐字片段，SHALL 被拒绝。

一次调用 SHALL 具有原子性：其任一候选链接存在参数错误、Markdown 格式错误、来源不存在、内容不匹配或来源歧义时，整个调用返回错误 tool result，不返回部分成功 citations，不产生 agent_error 或其他额外事件。

#### Scenario: JSON 与 Markdown 转义不影响文本校验

- **WHEN** MCP 原始结果 JSON 中的引号经过转义，候选 Markdown label 使用合法反斜杠转义，而二者解码后的文本一致
- **THEN** 工具按解码后文本判断包含关系，不因序列化转义产生假阴性

#### Scenario: 语义相近但文字不包含

- **WHEN** 来源文字为“YoY growth reached 0.12”，模型提交的候选 label 为“营收同比增长 12%”
- **THEN** 工具因精确包含失败而拒绝该引用，不推断二者语义等价

#### Scenario: 单位换算或舍入不能冒充原始值

- **WHEN** 来源文字包含 `12345678901.23 元`，模型提交的候选 label 为 `123.46 亿元`
- **THEN** 工具拒绝该候选链接，不把单位换算或舍入结果当作来源中的原始值

#### Scenario: 批次中任一候选失败

- **WHEN** 一次调用的第一条候选链接存在于来源结果，而第二条并未出现在其目标来源结果中
- **THEN** 整个调用返回错误，不返回第一条的可用 Markdown，模型可在后续 round 修正整批参数

#### Scenario: 多个候选逐项验证并指向同一来源

- **WHEN** 一次调用的两条候选链接使用同一 MCP 目标且 label 均通过校验
- **THEN** 结果按输入顺序为每条返回一条独立的 `content`、`markdown`、`verified:true` 和相同的实际 `tool_call_id`

### Requirement: 规范 Markdown 与成功结果形状

校验成功后，工具 SHALL 按输入顺序为每个候选链接返回 `content`、`markdown`、`verified:true` 和实际 `tool_call_id`。`content` SHALL 为候选链接解码后的原始 label。后端 SHALL 使用匹配到的真实来源记录和统一 renderer 重新生成规范 `markdown`，SHALL NOT 直接信任或原样放行模型提交的候选字节。

MCP 的 `markdown` SHALL 为 `[原始值](anchor_mcp:mcp__<server>__<tool>)`，其中 server/tool 来自实际匹配记录，tool 保留规范注册名；internet 的 `markdown` SHALL 为 `[原始值](<所选 webfetch 记录的最终 URL>)`。后端 SHALL 统一转义 label 的链接、自动链接、图片、强调、代码、删除线等行内 Markdown 语法，并对目标中的空格、括号、反斜杠等字符进行安全编码；反斜杠 SHALL 编码为 `%5C`，已有百分号编码 SHALL 保持不变。安全规范化 SHALL NOT 改变原始值的显示内容或数值形式。

含任何换行的 label，以及超过 80 runes 的普通 label（label 本身为 http(s) URL 时上限为 500 runes），SHALL 在参数校验和 renderer 路径均被拒绝，不得返回 verified:true。internet 输出 SHALL 仅允许 http(s) 目标；请求 URL 或最终 URL 带 userinfo 时 SHALL 拒绝，且错误结果不得回显用户名或密码。模型提交的 URL、MCP server/tool 或 tool_call_id SHALL NOT 绕过实际来源记录直接成为链接目标。请求 headers、MCP auth 和其他凭据 SHALL NOT 进入引用结果。

#### Scenario: MCP 与网页引用格式

- **WHEN** 一条 anchor_mcp 候选链接和一条网页候选链接均通过校验
- **THEN** 结果分别包含 `[原始值](anchor_mcp:mcp__servername__toolname)` 形态和普通 `[原始值](https://...)` Markdown，且每项 verified 为 true、tool_call_id 指向实际调用

#### Scenario: operator MCP 保留注册工具名

- **WHEN** operator MCP server 为 calc、配置 prefix 为 remote_、实际 tools[] 名称为 remote_add
- **THEN** 成功 anchor 使用 `anchor_mcp:mcp__calc__remote%5Fadd`，不擅自剥离 prefix 或猜测远端工具名

#### Scenario: 特殊字符不破坏 Markdown

- **WHEN** 通过校验的原始值含方括号、竖线或反斜杠，或最终 URL 含空格、括号
- **THEN** 后端返回转义或百分号编码后的合法 Markdown，而不是原样拼接出额外链接结构，显示值仍与来源原始值一致

#### Scenario: URL userinfo 不进入引用结果

- **WHEN** 候选 URL 或所选 webfetch 最终 URL 为 `https://alice:secret@example.com/a`
- **THEN** 引用被拒绝，不返回 Markdown 或 verified:true，且错误内容不包含 alice 或 secret

#### Scenario: 自动链接与行内语法被限制在引用 label 内

- **WHEN** 通过校验的原始值为 `See <https://other.example> *now* & ~~old~~`
- **THEN** renderer 转义尖括号及其他行内标记，返回的 Markdown 只把该 label 指向实际来源，不产生额外自动链接

#### Scenario: 换行分段不生成已验证引用

- **WHEN** 候选 label 包含 `\n\n`、带空白字符的等价段落分隔符，或任意单个换行
- **THEN** 参数校验或 renderer 明确拒绝，不返回 verified:true 或部分 Markdown

### Requirement: 最终回答使用约束与普通工具轮次语义

启用溯源的交互式 root 提示词 SHALL 由代码注入，并要求模型：最终回答涉及本轮 MCP 或网页内容时，先由主 Agent 直接取得来源结果，再为结论引用到的原始原子值生成候选 Markdown 链接并调用 `cite_sources`。候选 label SHALL 逐字复制来源中的数字、日期、名称、术语或网址，不得改变数值、精度、单位或拼写，不提交句子、段落、换算值、翻译文本或模型自行生成的内容。每个来源可按需生成多条候选链接；同一来源多次成功调用时 SHALL 提供真实 `tool_call_id`。

提示词 SHALL 明确工具只确认候选链接的格式、来源身份和原始值包含关系，不替模型生成完整回答。模型 SHALL 在收到成功结果后自行组织最终回答，并在对应引用位置原样使用成功结果中的 `markdown`；不得修改链接目标、使用校验失败项、把子 Agent 内部结果当作已验证来源，或编造未验证的 `anchor_mcp:` 链接。需要引用的数据 SHALL 由 root 直接调用 MCP/webfetch 取得，不能只依赖子 Agent 返回的二手内容。

工具描述与 root 提示词 SHALL 给出退出规则：`cite_sources` 调用失败时，修正错误所报的问题后最多重试一次；再次失败则放弃该引用继续回答，不得原样重复失败的调用。配置中的 BasePrompt 不再承担这段固定引用规则；关闭溯源时不得注入这些指令。

`cite_sources` SHALL 是非终态工具。成功或失败调用后，模型均在后续 round 继续生成回答（连续失败触及预算时的撤回见下一项要求）；工具 SHALL NOT 修改 finalContent、clarification、follow-ups、round cap 或 artifact gate。系统 SHALL NOT 在最终 token 后检查、追加或改写回答，模型未调用或未采用 Markdown 时仍按既有终局路径完成。

同一 assistant round 中的 `cite_sources` SHALL 只能引用此前已完成的工具轮次；与同轮并行执行的 MCP/webfetch 调用之间不得建立引用。该限制只使引用调用失败，SHALL NOT 阻止同轮其他独立工具按现有规则执行。

#### Scenario: 模型在确认后生成最终回答并使用规范引用

- **WHEN** 模型先提交候选链接、取得校验成功的 citations，随后生成最终回答
- **THEN** 提示词要求其自行组织正文并在对应内容位置原样写入返回的 markdown，最终正文与既有 token/persistence 路径保持一致，无需全文替换或额外 LLM 轮次

#### Scenario: 引用与同轮来源调用并行

- **WHEN** 模型在同一 assistant round 同时调用 webfetch 和引用该次预期结果的 cite_sources
- **THEN** cite_sources 因该来源尚未在此前完成轮次中记录而失败，webfetch 仍正常执行，模型可在取得结果后的下一轮重试引用

#### Scenario: 未调用工具不触发服务端改写

- **WHEN** 开启溯源的本轮存在 MCP/webfetch 调用，但模型直接生成未包含规范 Markdown 的最终回答
- **THEN** 系统按现有正常完成路径处理，不自动追加事实依据、不重写正文，也不把提示词约束宣称为后端硬保证

#### Scenario: 子 Agent 结果不被当成已验证来源

- **WHEN** 开启溯源的 root 收到包含 MCP 数值的子 Agent 结果，但 root 自己没有执行对应该数值的来源调用
- **THEN** 提示词要求 root 不得为该数值生成已验证 anchor_mcp 链接；若必须引用，应由 root 直接取得来源后再提交候选链接

### Requirement: 引用失败预算与工具撤回

仅在启用溯源的交互式 root Run 中，系统 SHALL 以 assistant round 为单位统计 `cite_sources` 失败：某 round 只要存在失败的 `cite_sources` 调用，即计为一个失败 round；某 round 存在该工具调用且全部成功时，连续失败计数清零；不含该工具调用的 round 不改变计数。关闭溯源的 Run 中，伪造的未启用调用 SHALL NOT 累计预算或触发撤回。

连续 3 个失败 round 后，系统 SHALL 在当前 Run 撤回 `cite_sources`：后续请求的 tools[] 不再包含该工具，其余工具保持不变；并在该 round 的状态消息之后追加一条隐藏 user 指令，要求模型不再调用该工具、继续完成当前任务，并在不新增引用链接的情况下给出最终回答，此前已验证的 Markdown 仍可原样使用。该指令只存在于当前 turn 的模型上下文（经 live overlay 在 mid-turn compaction 后保留），SHALL NOT 产生消息行、`tool_calls` 行或 SSE 事件。

撤回后模型若仍调用 `cite_sources`，系统 SHALL 直接返回说明本回合已撤回的错误 tool result，不执行参数校验或来源匹配，也 SHALL NOT 继续累计预算。失败计数与撤回状态 SHALL 仅限当前 Run；下一 Run 仅在再次开启溯源时重新提供该工具并清零计数，未开启时保持无工具和无台账。撤回 SHALL 记录一条 WARN 日志，SHALL NOT 产生 agent_error，也 SHALL NOT 改变 round cap。scheduled turn 与动态子 Agent 从不提供该工具，其伪造调用沿用现有 unknown-tool 路径，不适用本预算。

#### Scenario: 连续失败后撤回

- **WHEN** 开启溯源的模型连续 3 个 round 重发同一个会失败的 `cite_sources` 调用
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

- **WHEN** 同一 root agent 开始下一个同样开启溯源的 Run
- **THEN** tools[] 重新包含 cite_sources，失败计数从零开始，隐藏指令不再出现

#### Scenario: 关闭的 Run 不继承撤回状态

- **WHEN** 上一 Run 已撤回 cite_sources，下一 Run 未开启溯源
- **THEN** 新 Run 的 tools[] 和提示词均不含溯源能力，伪造调用只得到未启用错误，不出现撤回隐藏指令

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
