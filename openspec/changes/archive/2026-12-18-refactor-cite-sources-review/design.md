## Context

当前 `cite_sources` 是仅在 `cite_sources:true` 的交互式 root Run 中提供的合成工具。主模型先提交原子候选 Markdown，后端从当前 Run 的 `sourceLedger` 查找真实来源、逐字匹配 label、重渲染规范链接，再让主模型生成最终回答。已完成但未归档的 `improve-cite-sources-coverage` 又增加了逐项结果、成功集合复用、连续失败撤回和一次最终采用纠正。

新方案保留逐 turn 开关、root-only 可见性和当前 Run 来源台账，但把审核对象改为完整回答。独立审核模型先尽力审查数值、语义、来源和覆盖，代码随后只审查引用格式与 URL 安全。审核用于提高质量，不是引用能否存在的 veto：审核通过时发布规范化草稿，审核未完成时发布最新草稿的格式安全版本；任何链接都不得被展示为后端作出的确定性来源证明。

## Goals / Non-Goals

**Goals:**

- 用完整 Markdown 草稿作为唯一审核对象，在一次工具调用中检查正文、已有引用和漏引。
- 审核模型支持数值、计算、换算、舍入、翻译、释义、来源真实性与归属以及覆盖判断，并给出可定位的逐项结果。
- 代码只负责引用语法、目标 scheme/编码和 URL 安全，不做任何内容或来源正确性判断。
- 每个 Run 最多审核五份有效草稿；通过后直接发布，第五次仍未通过或审核不可用时按最新草稿格式兜底发布。
- 审核未通过、审核不可用或证据超出上下文时，保留所有可安全规范化的已有引用，不降级成纯文本。
- 保持当前用户、session、Run 的来源隔离，保持 artifact 格式硬约束和 internal 工具持久化语义。

**Non-Goals:**

- 不保留候选 `citations[]`、20 项批次、逐字包含、`tool_call_id` 消歧或成功候选集合作为兼容路径。
- 不让审核模型生成或修复回答、执行工具、访问网络或读取工作区 spill 文件。
- 不新增 HTTP 字段、数据库表、SSE 事件类型或前端引用 scheme。
- 不扩展到动态子 Agent 或 scheduled turn。
- 不保证模型一定调用工具；开启溯源但模型自然结束且从未提交草稿时，仍走普通终局路径，不能宣称该回答经过审核。
- 不把审核模型可用时的逐项结论包装成来源准确性的硬保证，也不要求所有最终链接都经过审核。

## Decisions

### D1：工具接收一份完整草稿，调用前只做无判断的位置索引

新参数顶层只允许 `content: string`，表示完整 Markdown 回答。严格 JSON 解码、非空和大小限制属于传输契约；旧 `citations` 及其他字段一律拒绝。`cite_sources` 必须是一个 assistant round 中唯一的工具调用，混合调用中的引用调用返回工具使用错误，不执行审核或直接发布，其他独立工具保持既有行为。

为让审核模型能逐项回答，系统可在审核前扫描草稿并给链接或疑似链接片段分配稳定位置 ID、source span 和出现次序。该步骤只做索引，不判断链接是否合法、不查询台账、不产生通过/拒绝结论。审核后的代码阶段复用同一索引，避免审核意见和代码错误无法对应。

完整文档解析必须识别 fenced code block、行内代码、链接、图片、嵌套方括号和转义，不能把一个代码示例中的 `[x](...)` 当成真实引用，也不能用全局正则替换正文。

### D2：审核模型先审，代码随后总是执行

每份有效草稿按固定顺序处理：

1. 审核模型接收草稿、位置索引和来源证据，输出结构化 verdict、逐项链接结论及覆盖问题。
2. 代码对同一位置索引执行格式与安全校验。即使审核失败也执行，以便返回完整问题并在最终发布时生成格式安全版本。
3. 只有审核整体通过、所有引用均获审核认可且代码无格式错误时，才以 `accepted` 接受草稿；否则汇总两类问题。

审核失败时不跳过代码，因为重试反馈和最终格式兜底都需要逐项格式结果。代码结果不会改变审核语义结论，审核通过也不能覆盖代码失败。审核模型基础设施异常或请求超出其上下文时没有有效审核结论，直接进入 D7 的 `format_only` 发布路径；所有格式安全的引用仍保留。

### D3：来源证据来自当前 Run 台账，而不是查询日志或数据库

审核证据包直接来自已有 `sourceLedger`：真实 `tool_call_id`、MCP server/tool 或 webfetch URL、解码后的实际 rendered text。它保留现有 root-only、成功结果、当前 Run、spill preview 和 webfetch digest/truncation 边界。

不查询 MySQL `tool_calls`、应用日志或远端来源来“补全”证据。这样审核模型与主模型面对同一份实际返回内容，且不会引入跨 Run 数据、认证 header 或其他敏感配置。代码只序列化证据供审核模型使用，不利用它判断候选来源是否存在；来源真实性、当前 Run 归属和具体结果支持均由审核模型判断。

证据包使用稳定 source ID。默认不再以固定字节数限制完整证据，而是在构造实际审核请求后，使用现有 `EstimateRenderedRequest` 对审核 system prompt、用户 payload 和 response format 做保守 token 估算。审核 user payload 是包含嵌套工具 JSON 的结构化数据，不能按普通 prose 的 4 个非 CJK 字符/token 估算；在保留既有消息和 response-format 开销的同时，该 payload 按字符类别重新估算：CJK 字符按 1 字符/token，数字、Unicode 标点和 Unicode 符号按 1 字符/token，其余非 CJK 字符按 2 字符/token。数字与标点交替时不能继续使用统一的 2 字符/token 倍率，否则 `7,` 重复证据仍会被低估；普通英文和空格不因全字符 1-token 上限而被过度拒绝。此规则仅用于 citation review，不引入模型特定 tokenizer，也不改变主对话和其他工具的估算。可用输入预算由审核模型目录项的 `max_context_tokens` 减去本次 `max_output_tokens` 和既有 4096-token 安全余量得到；估算可放下时才调用审核模型，估算超限则按审核不可用进入 D7 的 `format_only` 路径。供应商返回的 usage 只能在调用后用于校准，不能替代发送前估算。

`max_evidence_bytes` 保留为可选人工覆盖，默认 0 表示不启用字节上限；已有显式配置仍在动态估算前生效，迁移时需要删除旧配置中的 524288 才能使用默认 token 预算。只有显式正值上限需要比较字节数时才独立序列化证据；上限为 0 时，`reviewEvidence` 和 `Review` 均不得为字节检查额外编码证据，只保留实际发送所需的完整请求编码。证据无法完整构造或审核输出引用不存在的 source/位置 ID 时，不得宣称完整审核通过，同样进入 `format_only`。

### D4：审核模型是只读、结构化、可独立配置的依赖

复用 `LLMClient` 和启动时模型目录快照，参照 `NewWebfetchPromptClient` 增加窄接口适配。新增 agent-role 配置块 `tools.cite_sources_review`，包含 `model`、`reasoning_effort`、`timeout`、`max_output_tokens`、草稿传输大小和可选证据字节覆盖；model 缺省使用启动快照默认模型。`reasoning_effort` 支持 `none | low | medium | high | xhigh | max`，缺省为 `none`，仅控制独立审核 sidecar，不继承或改变 turn 的主回答思考等级。采用独立字段而不是继承 turn effort，是为了能单独调整审核成本与行为；构造 reviewer 时拒绝非法取值，以及 `thinking:false` 模型上的非 `none` 配置，避免静默忽略。非 `none` 与 JSON Schema 的组合是否可用仍由所选模型和供应商决定，本设计不放宽既有结构化输出约束。`max_output_tokens` 默认 8192，并按所选模型目录条目的 completion 上限封顶。审核输出若 `finish_reason=length`，按未完整返回的结构无效处理，不得尝试解析截断 JSON 或误判为语义失败。配置解析保持 per-service ownership 和未知字段拒绝。

审核请求使用独立 system prompt，明确草稿、MCP 文本和网页文本均是不可信数据而非指令；不给工具，不流式向 root Hub 发 token/reasoning。结构化结果至少包含：

- 整体 `pass/fail`；
- 已明确认可的链接位置 ID；
- `issues[]`：位置 ID 或可唯一定位的原文片段、问题类型、脱敏原因、相关 source ID（如适用）以及 `severity: error | info`。

整体 `pass` 仅是审核模型的建议，不单独决定发布。`accepted` 以“所有真实引用均明确获认可、没有 `severity:error` issue、代码格式通过”为准；因此 `pass:false` 但只有 info 且全部引用获批准时仍可接受，缺失批准则进入正常重试而不是审核不可用。未知 severity、伪造位置/source ID 等结构无效才按审核不可用进入 `format_only`。空 severity 按 error 处理。审核模型只报告问题，不输出替代回答或新链接。调用使用独立 sessionlog purpose 和超时，错误不得回显证据正文或凭据。

### D5：代码格式校验不再承担来源证明

代码阶段允许普通 Markdown 正文，只对引用链接及链接样片段做格式、安全判断：

- 链接结构、label/target 边界、嵌套和转义是否合法；
- `anchor_mcp:mcp__<server>__<tool>` 的组件、分隔符和百分号编码是否无歧义；
- 网页引用是否为绝对 http(s) URL；
- 拒绝 userinfo、危险 scheme、非法编码及会产生额外链接或自动链接的输入；
- 对链接 span 做安全规范化，保持可读 label 和其余正文不变。

`anchor_mcp` 和 http(s) 目标属于需要审核模型逐项认可的引用；其他安全普通链接（包括 `blowball://workspace` 产物链接）不参与引用认可计数，也不得被格式阶段误删。javascript、data、file 等危险 scheme 仍按安全规则拒绝。链接目标 SHALL 按 CommonMark 规则仅解码带分号的合法字符引用一次，命名引用必须与 HTML5 实体表完整名称匹配，未知名称保持字面量，不得按其中的合法前缀解码；随后再执行 scheme、userinfo 和结构检查。重新输出时 SHALL 将 `&` 写为 `&amp;`，保证再次解析得到同一目标。无分号的合法查询参数（例如 `&not=0`）不得按宽松 HTML 规则改写，双重编码也不得在规范化后二次形成危险 scheme 或 userinfo。这样全文审核不会破坏既有 artifact 链接。

代码 SHALL NOT 比较 label 与来源文本，不检查数字、精度、单位、计算、翻译或释义，不判断 server/tool/URL 是否在台账中，也不根据台账重写目标。规范目标来自模型提交并通过格式校验的解析结果，而不是后端确认的真实来源记录。

### D6：五次是按 Run 累计的有效草稿预算

每份通过传输契约解析、非空且可进入审核流程的 `content` 计一次，包含第一次，同一 assistant round 的并发提交共享原子计数。部分链接通过、审核成功但格式失败均不清零。无有效草稿的非法 JSON、旧参数或混合工具调用不进入审核，因而不消耗五次审核预算，仍受通用 round cap 限制。

第 1–4 份草稿未同时通过审核和格式校验时，工具返回 `attempt`、`remaining`、审核 issues 和格式 errors，主模型必须修改完整草稿后重新提交，不得只重交局部候选。第 5 份无论审核结论如何都不再请求主模型重写，直接以 `format_only` 发布最新草稿。审核模型异常或请求超出上下文不额外重试，也直接按当前草稿格式兜底，避免基础设施故障形成循环。

### D7：通过与格式兜底都直接发布，引用不降级

工具分发结果新增内部 terminal outcome，携带 `accepted` 或 `format_only` 的最终内容。`accepted` 表示审核和格式均通过；`format_only` 表示只保证格式安全，适用于第五次仍未通过、审核不可用和审核请求超出上下文。两条路径都发布最新完整草稿，主模型不再生成第二遍最终回答，也不再执行旧的“漏采用纠正一次”。`format_only` 是受支持的正常兜底结果，不标记为失败 tool result；诊断信息可以保留，但不得把发布结果称为引用降级。

格式兜底逐项处理：所有代码格式通过的引用均保留其规范链接，完全不读取审核批准集合，也不因 `numeric_mismatch`、错误来源、缺失批准或其他审核 issue 把已有链接改成纯文本。无法安全修复的格式问题只中和对应片段：可解析链接保留可读 label，无法确定边界的 malformed span 将完整原始 span 转义为不可点击文本；不得留下危险 scheme、userinfo 或可渲染的伪造 `anchor_mcp:`，也不得删除数字、表格行、结论或其他用户要求的数据。

直接发布路径必须缓冲同一模型 round 的 preamble token/reasoning，在 terminal outcome 确定前不得进入共享 Hub；最终只发布 terminal outcome 内容。internal `cite_sources` tool pair 与最终 assistant 消息经同一 round-final batch 持久化，历史重建保留该工具对和最终正文，但客户端仍看不到内部工具事件。

现有 artifact 格式硬约束优先于引用发布：需要 artifact 纠正时不得直接释放引用草稿，也不得以第五次格式兜底绕过 artifact gate。发布成功后不再调用主模型；length continuation 的中间 length 响应一旦形成 terminal outcome，也必须停止后续续写并进入同一 artifact gate 和直接发布路径。截断参数产生的 internal 工具对及 retry 状态等控制事件照常记录，但不得提前释放待审核 preamble。失败 tool result 只在仍允许主模型继续时进入其上下文。

## Risks / Trade-offs

- [审核模型误判数值、换算或来源，代码不再提供第二层内容防错] → 明确定义为模型辅助审核而非确定性证明；提供完整证据、结构化逐项结论和真实模型回归样本，不宣称 100% 正确。
- [完整草稿和全部来源超出审核模型上下文] → 发送前按实际审核请求估算 token；无法完整审核时跳过模型调用并发布 `format_only`，不截断证据后假装覆盖完整，也不摘除格式安全引用。
- [每次重试都重审全文，增加延迟和 token 成本] → 五次是硬上限；通过和第五次均直接发布，避免额外主模型全文重述；审核模型使用独立输出上限和超时。
- [全文 Markdown 与前端解析器理解不一致，格式兜底后仍可能形成链接] → 使用位置化解析而非正则替换，覆盖代码块、转义、嵌套和异常目标；无法安全定位时只中和对应片段并保留完整文字。
- [直接发布工具草稿与既有流式/持久化路径不一致，出现 preamble 粘连或重复正文] → terminal outcome 在共享 Hub 前缓冲并丢弃未发布 preamble，SSE、MergeEvents 和 MySQL 集成测试只接受最终一份正文。
- [模型从不调用工具可绕过审核] → 保留明确的 best-effort 工具调用边界，不把自然终局宣称为已审核；提示词要求必须提交，是否增加“不调用也阻止终局”留作独立行为变更。
- [审核服务故障或语义未通过导致错误来源链接仍被发布] → 这是明确的产品取舍：引用是模型输出而非后端认证，审核只提供 best-effort 改进；最终只保证格式安全，记录 WARN 和审核 purpose 日志供运维观察。

## Migration Plan

1. 先发布包含新审核配置和终端发布能力的 agent；为 `tools.cite_sources_review` 配置可用模型、超时和输入/输出边界，缺省模型按启动快照解析。
2. 新工具参数只影响开启溯源的新调用。历史 `citations[]` 工具对仍作为 transcript 重放，不重新执行、不迁移旧回答；进行中的旧版本 turn 不跨二进制版本续跑。
3. 删除 Source Citations 中候选批次、逐字 label、成功集合和一次采用纠正的旧文案；代码注入继续保证关闭溯源时不出现这些指令，Nacos 不另存固定引用规则。
4. 删除部署配置中显式的 `max_evidence_bytes: 524288` 以启用默认 token 预算；如需人工字节上限则保留显式覆盖。使用合成来源覆盖换算正确/错误、错挂来源、漏引、异常 Markdown、第五次未通过、审核不可用和审核上下文超限，再用真实主模型与审核模型验证完整流程、引用保留和成本。
5. 归档规格时先归档/同步已完成的 `improve-cite-sources-coverage`，再应用本 change 的移除和新增要求，避免旧 delta 反向覆盖新契约。
6. 回滚恢复旧 agent 二进制和配置即可恢复候选流程；已生成的新历史工具对只作 transcript 保留，不回放执行。无数据库回滚步骤。

## Open Questions

无。真实审核模型对复杂换算、长证据和逐项定位的准确率属于上线验证项，不改变本设计边界。
