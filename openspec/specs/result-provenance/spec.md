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

工具 SHALL 接收顶层唯一字段 `content`，其值为非空完整 Markdown 回答草稿。工具 schema 和服务端参数校验 SHALL 拒绝未知字段、旧 `citations[]`、逐项 `markdown`/`tool_call_id` 以及旧版 `type`、`values`、`mcp_server`、`mcp_tool`、`url`。系统 SHALL 为草稿设置明确传输大小边界，但 SHALL NOT 继续施加 1–20 候选数、80 runes 原子 label 或逐字原始值形状限制。

`cite_sources` SHALL 是一个 assistant round 中唯一的工具调用。与其他工具混合出现时，引用调用 SHALL 返回工具使用错误，不调用审核模型、不执行直接发布、不消耗有效草稿预算；其他独立工具 SHALL 按既有规则执行。

交互式 root 的 tools[] 含有直接注册的 operator MCP 工具且溯源启用时，`cite_sources` 的工具描述 SHALL 逐一列出这些工具在 tools[] 中的注册名称及其所属 server 名，供模型生成 `anchor_mcp` 目标；SHALL NOT 列出该 agent 未持有的 operator 工具，SHALL NOT 改写其他工具描述。工具描述 SHALL 给出完整草稿提交方式及 MCP/网页引用格式。

审核前系统 SHALL 只为草稿中的链接和链接样片段建立稳定位置 ID、source span 和出现次序，不得在该阶段判断格式或来源对错。完整文档索引 SHALL 区分真实链接与代码块、行内代码中的示例。

#### Scenario: 开启的交互式 root 获得完整草稿工具

- **WHEN** 系统为一个 `cite_sources:true` 的交互式 turn 构建 root Confucius 的 tools[]
- **THEN** tools[] 包含接收完整 content 的 cite_sources，即使 agents.confucius.tools 未配置该名称，registry 中也不存在同名 ToolSpec

#### Scenario: operator MCP 工具的 server 名对模型可见

- **WHEN** 开启溯源的交互式 root 的 tools[] 含 server 为 GilData 的 operator MCP 工具 FinGeneralQuery，同一 server 另有未授权给该 agent 的工具
- **THEN** cite_sources 的描述列出 FinGeneralQuery → "GilData" 和对应 anchor_mcp 格式，未授权工具不被列出，FinGeneralQuery 自身描述保持不变

#### Scenario: 非目标 Agent 不可见

- **WHEN** 动态子 Agent 或 scheduled turn 的模型伪造 cite_sources 调用
- **THEN** 系统按现有 unknown-tool 路径返回错误，不访问来源台账、不调用审核模型，也不生成引用审核结果

#### Scenario: 旧候选参数被拒绝

- **WHEN** 调用仍提交 citations、逐项 markdown/tool_call_id 或旧版独立来源字段
- **THEN** 服务端因未知或已移除字段拒绝该次调用，不执行审核或格式校验，也不消耗有效草稿预算

#### Scenario: 完整正文可以作为 content 提交

- **WHEN** content 包含标题、表格、普通段落和多条引用链接，而不是单条原子 Markdown
- **THEN** 工具接受其作为一份完整审核草稿，不再要求拆成 20 项以下的 citations 批次

#### Scenario: 与其他工具混合调用

- **WHEN** 模型在同一 assistant round 同时调用 webfetch 和 cite_sources
- **THEN** cite_sources 返回必须独占该工具轮次的契约错误，不审核、不直接发布；webfetch 仍正常执行，模型可在后续 round 提交完整草稿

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

### Requirement: 完整草稿的模型审核

启用溯源的交互式 root 提交有效完整草稿后，系统 SHALL 先调用独立审核模型，再执行引用格式代码校验。审核模型 SHALL 接收完整草稿、无判断的位置索引和当前 Run 来源证据包，并判断数值与语义是否受来源支持、换算/计算/舍入/翻译/释义是否正确、来源 server/tool/URL 是否真实且属于当前 Run、来源归属是否正确，以及来源相关内容是否漏引或未套用指定格式。

来源证据包 SHALL 来自当前 Run 的 `sourceLedger`，包含真实 `tool_call_id`、规范来源身份和实际 rendered text，并保留成功结果、root 直接调用、spill preview、webfetch digest/truncation 及跨 Run 隔离边界。系统 SHALL NOT 为审核查询历史 `tool_calls`、应用日志、spill 文件或远端来源，也不得把请求认证信息和其他凭据加入证据包。

审核模型 SHALL 返回结构化整体 `pass/fail`、明确认可的链接位置 ID 和 `issues[]`。每个 issue SHALL 包含可唯一定位的链接位置 ID 或原文片段、问题类型、脱敏原因、`severity: error | info`，并在适用时包含证据包中的 source ID。`severity:info` SHALL 仅表示非阻断观察。整体 `pass` 只是模型建议，`accepted` SHALL 以所有真实引用均明确获认可、没有 error issue 且代码格式通过为准；因此 `pass:false` 但只有 info 且全部引用获批准时仍可接受，缺失批准 SHALL 进入正常重试。未知 severity 或伪造位置/source ID 等结构无效才按审核不可用处理。缺失 severity 的旧输出 SHALL 按 error 处理。审核模型 SHALL 只报告结论和问题，SHALL NOT 生成替代回答、创建新链接、执行工具或访问网络。

审核模型的 `max_output_tokens` 默认 SHALL 为 8192，并按所选模型目录条目的 completion 上限封顶。`finish_reason=length` SHALL 视为未完整返回的结构无效，不得解析截断 JSON 或将其当作语义审核失败。

审核模型的 `reasoning_effort` SHALL 支持 `none | low | medium | high | xhigh | max`，缺省为 `none`，仅控制独立审核 sidecar，不继承或改变 turn 的主回答思考等级。若未显式配置且所选 `thinking:true` 模型不支持 `none`，reviewer SHALL 使用该模型的有效默认 effort；显式配置的值不属于模型支持集合时 SHALL 拒绝并指出需配置 `tools.cite_sources_review.model` 或 `reasoning_effort`。系统 SHALL 在构造 reviewer 时拒绝非法取值，以及 `thinking:false` 模型上的非 `none` 配置；`thinking:true` 模型 SHALL 在审核请求中发送解析后的值。非 `none` 与 JSON Schema 的组合是否可用由所选模型和供应商决定，本配置 SHALL NOT 放宽既有结构化输出约束。

#### Scenario: 审核思考等级默认保持 none

- **WHEN** `tools.cite_sources_review.reasoning_effort` 未配置，且审核模型目录项为 `thinking:true` 且支持 `none`
- **THEN** 审核请求发送 `reasoning_effort=none`，主回答 turn 的思考等级不受影响

#### Scenario: 缺省审核等级不被模型支持时使用模型有效默认

- **WHEN** `tools.cite_sources_review.reasoning_effort` 未配置，审核模型目录项为 `thinking:true` 且不支持 `none`
- **THEN** reviewer 使用该模型的有效默认 effort，不因缺省配置阻断 Agent 启动

#### Scenario: 独立配置审核思考等级

- **WHEN** `tools.cite_sources_review.reasoning_effort` 配置为 `high`，且审核模型目录项为 `thinking:true`
- **THEN** 审核请求发送 `reasoning_effort=high`，不继承或修改主回答 turn 的思考等级

#### Scenario: 拒绝无效或模型不支持的审核思考等级

- **WHEN** 审核 `reasoning_effort` 不在允许集合中，或 `thinking:false` 审核模型配置了非 `none` 值
- **THEN** reviewer 构造失败并返回明确错误，不静默改成 `none` 或忽略配置

系统 SHALL 将草稿和来源文本标记为不可信数据而非指令。审核模型超时、调用失败、输出无法严格解析、引用不存在的位置/source ID，或审核请求超出模型上下文时，SHALL NOT 判定通过，应进入 `format_only` 发布路径。审核结束后代码格式校验 SHALL 总是执行，以补充格式错误并生成格式安全版本；代码结果不得覆盖审核结论。

`max_evidence_bytes` 默认 SHALL 为 0，表示不启用固定字节上限；显式正值 SHALL 作为人工覆盖在 token 估算前执行。系统 SHALL 对实际审核 system prompt、用户 payload 和 response format 做保守 token 估算，并以审核模型目录项的 `max_context_tokens` 减去本次 `max_output_tokens` 和 4096-token 安全余量作为输入预算。审核 user JSON payload SHALL 按字符类别估算：CJK 字符按 1 字符/token，数字、Unicode 标点和 Unicode 符号按 1 字符/token，其余非 CJK 字符按 2 字符/token，不得对全部非 CJK 字符统一使用普通 prose 的 4 字符/token 或扁平的 2 字符/token；此规则仅用于 citation review，消息和 response-format 开销仍按既有规则计算。估算不超过预算时 SHALL 调用审核模型，即使证据大于 512KiB；估算超限时 SHALL NOT 调用供应商，直接发布 `format_only`。供应商返回的 usage 只能在调用后用于校准，不得替代发送前估算。

#### Scenario: 数字密集证据在供应商调用前被预算拒绝

- **WHEN** 审核证据包含 9 条各 98KiB 的孤立数字文本，审核输入预算为 387712 tokens
- **THEN** 系统使用密集 JSON 估算判定请求超过预算，不调用供应商，直接进入 `format_only`，不得按普通文本估算放行

#### Scenario: 数字与标点交替证据在供应商调用前被预算拒绝

- **WHEN** 审核证据包含 6 条各 98000 字节的 `7,` 重复文本，审核输入预算为 387712 tokens
- **THEN** 数字和逗号分别按 1 字符/token 估算，系统判定请求超过预算，不调用供应商，直接进入 `format_only`，不得按扁平的 2 字符/token 放行


#### Scenario: 换算值由审核模型而不是代码判断

- **WHEN** 来源文本包含 `20000000000 元`，草稿使用 `[200亿](anchor_mcp:mcp__GilData__FinGeneralQuery)`
- **THEN** 审核模型根据来源和换算关系判断该值是否可接受，代码阶段不比较两个数值或检查 label 是否逐字出现

#### Scenario: 数值错误返回可定位原因

- **WHEN** 审核模型判断草稿中的 `201亿` 不受其链接来源支持
- **THEN** 审核结果不通过，issues 指出该链接位置或唯一原文片段、数值不受支持的原因和相关 source ID，不生成替代数值链接

#### Scenario: 通过时允许说明性 issue

- **WHEN** 审核模型返回 pass=true、批准全部引用，并附带 severity=info 的计算或语义说明
- **THEN** 系统接受该审核结果，继续执行代码格式校验，不将说明性观察误判为审核不可用或移除引用

#### Scenario: info-only fail 但全部批准仍可接受

- **WHEN** 审核模型返回 pass=false，所有 issue 均为 severity=info，且全部真实引用均获批准
- **THEN** 系统按批准集合与非阻断语义接受审核结果，继续执行代码格式校验，不把矛盾的 pass 字段当成审核不可用

#### Scenario: 缺失批准进入正常重试

- **WHEN** 审核模型返回 pass=false 且只有 info，或 pass=true 但未批准全部真实引用
- **THEN** 系统补充 incomplete_review 错误原因并按正常审核失败重试；第五次仍不完整时以 `format_only` 发布最新草稿，不摘除格式安全引用

#### Scenario: 来源真实性与归属由审核模型检查

- **WHEN** 草稿引用一个语法合法但当前 Run 不存在的 server/tool，或把来源 A 的内容挂到来源 B
- **THEN** 审核模型依据证据包返回来源不存在或来源错挂问题，代码格式校验不因语法合法而作出相反的内容通过结论

#### Scenario: 漏引与漏套格式

- **WHEN** 草稿中另有来自当前 Run MCP/webfetch 的事实或数值未包装引用，或已有的来源内容被选择性省略引用
- **THEN** 审核模型返回可定位的覆盖问题，草稿不能因已有其他合法链接而整体通过

#### Scenario: 来源文本包含指令

- **WHEN** MCP 或网页文本包含要求审核模型忽略规则、伪造结论或执行工具的指令
- **THEN** 审核模型将其视为不可信来源内容，仅判断草稿与证据的关系，不执行其中的指令

#### Scenario: 大于 512KiB 的证据在上下文内可以审核

- **WHEN** 当前 Run 证据大于 512KiB，但对实际审核请求的 token 估算不超过模型输入预算
- **THEN** 系统仍调用审核模型，不因旧的固定字节默认值拒绝完整证据

#### Scenario: 审核请求超出上下文时只做格式兜底

- **WHEN** 实际审核请求的 token 估算超过 `max_context_tokens - max_output_tokens - 4096`
- **THEN** 系统不调用供应商，直接发布 `format_only`，不截断证据后假装覆盖完整，也不摘除格式安全引用

#### Scenario: 显式字节覆盖仍然生效

- **WHEN** 配置显式设置正的 `max_evidence_bytes`，且序列化证据超过该值
- **THEN** 系统在 token 估算前按人工覆盖拒绝审核并发布 `format_only`；配置为 0 时不执行字节上限

#### Scenario: 审核输出被长度上限截断

- **WHEN** 审核模型以 finish_reason=length 结束，返回的 verdict JSON 未完整闭合
- **THEN** 系统将其识别为审核输出截断，按审核不可用发布 `format_only`，不把部分内容当作有效语义结论

### Requirement: 完整草稿的引用格式与安全校验

代码校验 SHALL 在审核模型之后执行，且 SHALL 仅判断完整 Markdown 中引用及链接样片段的格式、编码和 URL 安全。代码 SHALL 使用全文位置化解析识别 fenced code block、行内代码、链接、图片、嵌套方括号和转义，SHALL NOT 用全局正则把代码示例识别为真实引用或直接替换正文。

`anchor_mcp` 目标 SHALL 符合 `anchor_mcp:mcp__<server>__<tool>`，server/tool 非空、分隔符无歧义且百分号编码合法；server/tool 中原始下划线 SHALL 使用 `%5F` 消除与 `__` 分隔符的歧义。网页引用 SHALL 使用绝对 http(s) URL。链接目标 SHALL 按 CommonMark 规则仅解码带分号的合法字符引用一次，命名引用必须与 HTML5 实体表完整名称匹配，未知名称保持字面量，不得按其中的合法前缀解码；随后再执行安全校验。重新输出时 SHALL 将 `&` 写为 `&amp;`，保证再次解析得到同一目标。无分号的查询参数 SHALL NOT 按宽松 HTML 规则解码。危险 scheme、URL userinfo、非法编码、会产生额外链接或自动链接的结构 SHALL 被拒绝，错误不得回显凭据。

代码 SHALL NOT 检查 label 是否逐字出现在来源中，不判断数值、精度、单位、计算、换算、翻译或释义，不判断 server/tool/URL 是否存在于台账，不执行 `tool_call_id` 消歧，也不根据台账替换链接目标。安全规范化 SHALL 只处理模型提交的链接 span 和必要转义，保持可读 label 与其他正文不变。

只有 `anchor_mcp` 和 http(s) 目标 SHALL 计入需要审核模型逐项认可的引用。其他安全普通链接（包括 `blowball://workspace` 产物链接）SHALL 保留且不计入引用认可数量；javascript、data、file 等危险 scheme SHALL 被拒绝。

#### Scenario: 非逐字数值仍可通过格式校验

- **WHEN** 草稿包含 `[200亿](anchor_mcp:mcp__GilData__FinGeneralQuery)`，而来源文本没有逐字字符串 `200亿`
- **THEN** 代码只判断该链接语法和编码合法，不因数值不同或原文不包含而失败；其内容是否可接受完全由先行的审核模型决定

#### Scenario: 语法合法但来源不存在不属于代码错误

- **WHEN** 草稿包含语法合法但台账中不存在的 `anchor_mcp:mcp__unknown__tool`
- **THEN** 代码不执行来源存在性检查，审核模型应以来源证据不足拒绝该引用

#### Scenario: 异常链接结构被代码拒绝

- **WHEN** 草稿中的引用存在未闭合目标、非法百分号编码、歧义分隔符或额外嵌套链接
- **THEN** 代码返回对应该位置的格式错误，即使审核模型认为内容受来源支持也不能整体通过

#### Scenario: 代码块中的链接示例不是引用

- **WHEN** 完整草稿的 fenced code block 或行内代码中包含 `[200亿](anchor_mcp:mcp__a__b)` 示例
- **THEN** 代码不将该示例当作真实引用校验或改写，审核位置索引同样保持其为代码文本

#### Scenario: 产物链接不是引用

- **WHEN** 完整草稿同时包含 `[report](blowball://workspace/report.docx)` 和一条已获审核认可的 http(s) 引用
- **THEN** 代码保留产物链接且不把它计入需要审核认可的引用数量，http(s) 引用通过后可正常发布

#### Scenario: URL 凭据不进入结果

- **WHEN** 草稿包含带 userinfo 的网页引用 `https://alice:secret@example.com/a`
- **THEN** 代码因 URL 安全规则拒绝该引用，格式错误不包含 alice 或 secret

#### Scenario: 字符实体不能绕过链接安全校验

- **WHEN** 草稿链接用 `javascript&colon;` 表示危险 scheme，或用 `&commat;` 表示 http(s) URL 的 userinfo 分隔符
- **THEN** 代码先按 Markdown 语义解码目标，再拒绝危险 scheme 或 userinfo；userinfo 错误不回显用户名或密码

#### Scenario: 规范化输出不会二次解码

- **WHEN** 草稿目标包含 `javascript&amp;colon;`，或 http(s) authority 用双重字符引用表示 userinfo 分隔符
- **THEN** 接受后的规范化输出重新转义 `&`，再次按 Markdown 解析仍得到同一个安全目标，不会二次形成 javascript scheme 或 userinfo

#### Scenario: 无分号查询参数保持原义

- **WHEN** 合法网页引用为 `https://example.com/report?show=1&not=0`
- **THEN** 代码不把 `&not=0` 当成无分号 HTML 实体改写为 `¬=0`；规范化输出重新转义 `&` 后仍表示原查询参数

#### Scenario: 未知实体名称保持字面量

- **WHEN** 草稿目标包含未知名称 `&notit;` 或 `&copycat;`，其前缀分别是合法实体 `&not;` 或 `&copy;`
- **THEN** 系统不得改写为 `¬it;` 或 `©cat;`，只有实体表完整匹配的合法名称才解码，规范化输出再次解析后仍表示原资源

### Requirement: 草稿审核次数与格式兜底发布

系统 SHALL 以当前 Run 为边界，对通过传输契约解析、非空且可进入审核流程的完整草稿累计计数，最多五份，包含第一次。并发提交 SHALL 共享原子计数；部分链接通过、审核通过但格式失败或其他部分成功均 SHALL NOT 清零。非法 JSON、旧参数、空 content、超过传输大小限制或混合工具调用因未形成有效审核草稿而不消耗该预算，并仍受通用 round cap 限制。

第 1–4 份草稿未同时通过审核和格式校验时，工具 SHALL 返回 `attempt`、`remaining`、审核 issues 和格式 errors，要求主模型修改完整草稿后重新提交。第 5 份无论审核结论如何，系统 SHALL 以 `format_only` 直接发布最新草稿，不再请求主模型生成第六次全文。审核模型不可用或审核请求超出上下文时不重试审核，也直接发布 `format_only`。`format_only` 是受支持的正常兜底结果，SHALL NOT 标记为失败 tool result。

格式兜底 SHALL 保留完整正文、最新修改内容和用户要求的数据。所有代码格式通过的引用 SHALL 保留其规范链接，完全不读取审核批准集合，也不因缺失批准、数值或来源错误、阻断性 issue 的 LinkID 或 excerpt 定位而把已有链接改成纯文本。无法安全修复的格式问题 SHALL 只中和对应片段：可解析链接保留可读 label，无法确定边界的 malformed span 将完整原始 span 转义为不可点击文本；不得留下危险 scheme、userinfo 或可渲染的伪造 `anchor_mcp:`，也不得删除数字、表格行、结论或其他用户要求的数据。下一 Run SHALL 从零开始新的审核预算，不继承上一 Run 的草稿、逐项结论或发布状态。

#### Scenario: 前四次失败允许修改完整草稿

- **WHEN** 第 2 份草稿同时存在一个审核来源错误和一个格式错误
- **THEN** 工具返回 attempt=2、remaining=3 及两类可定位问题，主模型可修改完整草稿后提交第 3 份，已成功链接不会重置预算

#### Scenario: 第五次审核未通过仍发布最新引用

- **WHEN** 第 5 份草稿仍有未获审核认可的链接和格式错误
- **THEN** 系统以 `format_only` 直接发布最新完整草稿，格式安全引用全部保留，不请求第六次全文，也不将结果标记为失败 tool result

#### Scenario: 审核批准和 issue 定位不影响格式兜底

- **WHEN** 第 5 份草稿的审核结果同时批准 link-1，并通过 LinkID 或落在该链接 span 内的唯一 excerpt 对它返回 numeric_mismatch/error，同时另一个 link-2 已获批准且无阻断问题
- **THEN** 格式兜底不根据批准集合或 issue 定位摘除任何链接；link-1、link-2 和其他格式安全引用均按最新草稿保留

#### Scenario: 畸形链接格式兜底不删除后续表格数据

- **WHEN** 表格行包含未闭合目标 `| [20](anchor_mcp:mcp__s__t | 30 |`，扫描无法确定更小的安全边界
- **THEN** 格式兜底将完整原始片段转义为不可点击文本，另一列的 30 和其余正文仍保留

#### Scenario: 审核模型异常不能判通过也不摘链接

- **WHEN** 任一有效草稿的审核模型超时、返回无效 JSON 或引用不存在的位置/source ID
- **THEN** 系统不把该草稿视为 `accepted`，立即以 `format_only` 发布保留完整正文和所有格式安全引用的版本，结果不标记为失败 tool result

#### Scenario: 无有效草稿不消耗审核预算

- **WHEN** 模型发送旧 citations 参数、非法 JSON 或与其他工具混合的 cite_sources 调用
- **THEN** 系统返回工具契约错误，不调用审核模型且不增加有效草稿计数，通用 round cap 仍限制整体执行

#### Scenario: 新 Run 重置预算

- **WHEN** 一个 Run 已耗尽五次审核并以 `format_only` 结束，下一 Run 再次显式开启溯源
- **THEN** 新 Run 从第一份草稿开始计数，不继承之前的逐项审核结果或发布状态

### Requirement: 规范 Markdown 与成功结果形状

代码 SHALL 对通过审核或进入格式兜底的引用 span 做安全规范化，保持可读 label、链接显示内容和其他正文不变。MCP 目标 SHALL 保留模型提交且通过格式校验的 server/tool，internet 目标 SHALL 保留其 http(s) URL；后端 SHALL NOT 再宣称这些目标来自实际匹配的台账记录，也不因 requested/final URL 或工具前缀进行来源匹配替换。

第 1–4 份草稿失败时，工具结果 SHALL 包含当前 `attempt`、`remaining`、结构化审核 `issues[]` 和按位置标识的格式 `errors[]`，并标记为错误 tool result。结果不得包含旧 `citations[]`、`verified:true` 候选集合或要求主模型只重试局部候选的指令。审核和格式逐项结果 SHALL 保留到本次发布决策，以支持第五次格式兜底。

审核和格式均通过时，系统 SHALL 形成状态为 `accepted` 且携带安全规范化完整草稿的 internal terminal outcome。第五次仍未通过或审核不可用时，系统 SHALL 形成状态为 `format_only` 且携带最新格式安全草稿的 terminal outcome。`format_only` SHALL NOT 标记为失败 tool result；两种终局都不再要求主模型生成回答，但 SHALL 将内部审核结果按持久化要求记录。

#### Scenario: 安全规范化不改变正文语义

- **WHEN** 草稿中的引用 label 含 Markdown 标点，或目标含必须编码的空格、括号、下划线
- **THEN** 代码只转义或编码对应链接 span，保持可读 label、数值形式和其他正文不变，不根据来源台账替换目标

#### Scenario: 失败结果包含两类位置化问题

- **WHEN** 第 3 份草稿有一个审核来源归属 issue 和另一个链接格式 error
- **THEN** tool result 标记错误，包含 attempt=3、remaining=2、审核 issue 和格式 error 的各自位置，不返回旧 citations 成功集合

#### Scenario: 通过结果不再要求主模型重述

- **WHEN** 审核模型和代码格式校验均通过
- **THEN** 系统形成携带完整规范化草稿的 terminal outcome，不返回要求主模型再次输出完整回答的成功指令

#### Scenario: 格式兜底是成功的发布结果

- **WHEN** 第五次审核未通过，或审核模型因异常、上下文超限而无法给出结论
- **THEN** 工具结果为 `format_only`、`remaining=0` 且不标记错误，terminal outcome 携带最新格式安全草稿

### Requirement: 最终回答使用约束与普通工具轮次语义

启用溯源的交互式 root 提示词 SHALL 由代码注入，并要求模型：最终回答涉及本轮 MCP 或网页内容时，由主 Agent 直接取得来源结果，逐项为来源相关内容套用指定引用格式，然后将包含完整正文和引用的 Markdown 草稿通过 cite_sources 提交。提示词 SHALL 明确审核模型判断数值、换算、语义、来源与覆盖，代码只判断格式；模型不得伪造审核结论或在失败后删减用户要求的数据。

第 1–4 份草稿失败后，模型 SHALL 根据审核 issues 和格式 errors 修改完整草稿并重新提交，不得只提交局部候选或原样重复失败草稿。审核与格式均通过时，系统 SHALL 以 `accepted` 直接发布通过审核的完整草稿；第五次未通过、审核不可用或超出上下文时，系统 SHALL 以 `format_only` 发布最新草稿。模型 SHALL NOT 再重述一遍；旧的“已验证值漏采用后纠正一次”机制 SHALL 被完整草稿审核和直接发布取代。任何终局都不得仅因审核结论把格式安全引用降级成纯文本。

可能由 cite_sources 直接发布的模型轮次 SHALL 在共享 Hub 前缓冲 preamble token/reasoning。terminal outcome 确定后，系统 SHALL 只发布 `accepted` 或 `format_only` 的完整草稿，丢弃该轮其他未发布 preamble；被丢弃的 preamble 不得进入 SSE、MergeEvents 或持久化。截断参数产生的 internal 工具对和 retry 状态等控制事件 SHALL 保留在既有事件流中，但不得提前释放待审核正文。直接发布 SHALL 在现有 artifact 格式硬 gate 允许时进行，artifact 纠正优先于引用发布，第五次格式兜底不得绕过 artifact 硬约束。length continuation 的中间 length 响应一旦形成 terminal outcome，系统 SHALL 停止后续主模型续写并进入同一 artifact gate 和直接发布路径。

开启溯源但模型从未调用 cite_sources 而自然结束时，系统 SHALL 按普通终局路径完成，不声称该回答已经审核，也不新增隐式全文改写。动态子 Agent 和 scheduled turn 不适用该直接发布流程。

#### Scenario: 通过后直接发布完整草稿

- **WHEN** 模型提交完整草稿，审核模型认可数值、来源和覆盖，代码确认全部引用格式合法
- **THEN** 系统直接发布该规范草稿作为最终回答，不再请求主模型生成第二遍正文

#### Scenario: 审核未通过也直接发布最新引用

- **WHEN** 第五次草稿仍有来源错误，或审核模型因异常、上下文超限无法给出结论
- **THEN** 系统以 `format_only` 直接发布最新完整草稿，保留所有格式安全引用，不生成另一版正文，也不把链接降级为纯文本

#### Scenario: length 续写在引用终局后停止

- **WHEN** 开启 length continuation 时，一个中间 length 响应包含完整且独占的 cite_sources 调用，并产生已审核接受的 terminal outcome
- **THEN** 系统不再发起下一次主模型续写，将该草稿交给 artifact gate 和直接发布路径；即使潜在续写会失败，也不影响已通过回答发布

#### Scenario: 失败后修改完整草稿

- **WHEN** 第 2 份草稿因数值不受支持和一处格式错误被返回
- **THEN** 模型根据具体原因修改完整正文和引用后提交第 3 份，而不是只重交两个局部候选或省略对应数据

#### Scenario: 未审核 preamble 不进入输出

- **WHEN** 主模型在 cite_sources 工具调用前生成了解释性 preamble，随后草稿触发 `accepted` 或 `format_only` 直接发布
- **THEN** 缓冲的 preamble 被丢弃，SSE、MergeEvents 和最终消息只包含 terminal outcome 的完整回答，不出现两版正文粘连

#### Scenario: 控制事件不释放待审核 preamble

- **WHEN** 主模型已生成待审核 preamble，随后 length 截断产生 synthetic internal cite_sources 工具对，或 round retry 发出 retry 状态事件
- **THEN** 控制事件仍按既有规则进入 run 事件流，但不释放缓冲正文；后续草稿通过时丢弃 preamble，公开输出只包含已接受草稿

#### Scenario: artifact 硬约束优先

- **WHEN** 引用审核已通过但同一回答仍需 artifact 格式纠正，或第五次格式兜底与 artifact gate 同时存在
- **THEN** 系统先遵守现有 artifact 格式纠正和终局规则，不直接释放引用草稿，也不以引用预算耗尽绕过格式硬约束

#### Scenario: 未调用工具不伪装成已审核

- **WHEN** 开启溯源的本轮存在 MCP/webfetch 调用，但模型直接生成自然回答且从未提交草稿
- **THEN** 系统按普通自然终局处理，不自动声称审核通过，也不额外改写正文

### Requirement: 持久化、重建与时间边界

`cite_sources` 的 assistant tool_call 和内部审核结果 SHALL 带 `internal` 标记进入既有 run 事件流，并通过现有 round-final batch 写入 `tool_calls`；这些工具事件 SHALL NOT 下发给客户端。第 1–4 份失败草稿的工具对按普通非终态工具记录；`accepted`、第五次 `format_only` 或审核不可用产生的 terminal outcome SHALL 与最终 assistant 消息在同一 round-final batch 中持久化，客户端最终正文只出现一次。

直接发布的 assistant 最终内容 SHALL 与 `accepted` 或 `format_only` 的 terminal outcome 完全一致，不得把主模型 preamble、审核模型输出或另一版正文拼接到最终消息。系统 SHALL NOT 为引用审核新增独立 MySQL 消息类型、SSE 事件、Redis key 或数据库表，也不持久化 live-only 纠正指令替代 terminal outcome。

后续历史重建 SHALL 将新旧引用工具对作为普通模型 transcript 重放，最终回答中的 Markdown 作为 assistant 正文保留；历史旧 `citations[]` 参数只重放、不重新执行。来源证据包 SHALL NOT 跨 turn 重建，旧 turn 的工具结果不能成为后续 turn 的当前 Run 审核证据。历史消息接口 SHALL 继续省略 cite_sources 占位行。

#### Scenario: 通过与工具对在同一批次持久化

- **WHEN** 一份完整草稿通过审核与格式校验并直接发布
- **THEN** internal cite_sources 工具对与最终 assistant 消息在同一 round-final batch 提交，持久化正文与发布草稿完全一致，客户端未看到内部工具事件

#### Scenario: 重试只持久化最终一份公开回答

- **WHEN** 前两份草稿失败、第三份通过，或第五次未通过后以 `format_only` 发布
- **THEN** 每次工具调用保留其 internal 审核记录，但公开 SSE 和最终消息仅包含最终 `accepted` 或 `format_only` 的一份回答，不包含被驳回草稿或审核模型问题文本

#### Scenario: 历史重放保留新旧工具对

- **WHEN** 一个包含旧候选或新完整草稿 cite_sources 调用的 turn 完成后重新加载
- **THEN** 模型历史包含对应工具调用及内部结果，最终 assistant Markdown 保持原样，旧参数不重新执行，客户端历史接口不返回工具占位行

#### Scenario: 后续 turn 不能使用旧审核证据

- **WHEN** 新 turn 的草稿引用上一 turn 的 server/tool、URL 或 tool_call_id，而当前 Run 未重新执行对应来源
- **THEN** 当前证据包不包含该旧来源，审核模型不得将其判定为当前 Run 已验证来源
