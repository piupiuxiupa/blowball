## Context

现有 `result-provenance` 在 `combineRegularAndRootTools` 中按 `interactive=true` 无条件向 root 添加 `cite_sources`，root Run 只要启用用户交互就创建来源台账；Source Citations 固定写在 root 配置提示词中。会话的模型、思考等级和产物格式则采用另一条模式：`POST /messages` 携带逐 turn 参数，队列保存请求快照，`sessions.last_*` 只保存最近启动 turn 的展示镜像，详情读取镜像但请求解析绝不读取它。

现有工具把 `values` 同时当作来源证据和最终链接 label，并由后端生成 Markdown。新契约要求模型先提交形如 `[原始值](anchor_mcp:mcp__<server>__<tool>)` 或 `[原始值](<网页 URL>)` 的候选链接，工具只证明链接格式、来源身份和原始值的逐字包含关系；模型收到成功结果后再写完整回答。原始值不做换算、舍入或语义改写。

本地真实 `tool_calls` 样本中，失败既包括模型提交自拟内容，也包括同一工具多次调用未提供 `tool_call_id` 的歧义。提示词必须同时约束这两类问题。子 Agent 当前使用独立 tools[] 和执行循环，本变更明确不扩展子 Agent 溯源。

## Goals / Non-Goals

**Goals:**

- 用可选 `cite_sources: boolean` 控制当前交互式 turn 的溯源能力，缺省关闭。
- 让直接执行、排队接续、重启恢复和降级执行使用同一开关，并保存可供详情读取的会话镜像。
- 将工具可见性、台账生命周期和提示词注入统一收敛到同一个 root 级开关。
- 用严格、确定性的候选 Markdown 解析和来源校验替代模型自行拼接未验证链接。
- 保留现有来源台账、安全渲染、歧义消除、失败预算、internal 事件和历史重放机制。

**Non-Goals:**

- 不支持子 Agent、scheduled turn、跨 turn 或历史来源的引用。
- 不做单位换算、数值舍入、翻译、释义、标签语义正确性或事实真实性判断。
- 不接收完整回答草稿，不在最终 token 后检查或改写回答。
- 不新增 SSE 事件、引用副本表或新的前端引用链接 scheme。
- 此后端 change 不直接编辑 `blowball-frontend`；前端开关和恢复逻辑由其仓库配套实现。

## Decisions

### D1：请求参数是唯一执行依据，会话镜像只负责恢复展示

`sendMessageRequest` 新增 `CiteSources bool`。Go 的零值使缺省、旧客户端和显式 `false` 都关闭，无需引入三态字段。开关沿 `turnRequest`、`run.QueueEntry`、`turnexec.Request` 传递，并由 `Executor.Start` 写入 turn context；请求解析不得读取会话镜像。

普通 `sessions` 增加非空 `last_cite_sources`，与现有三个选择列使用同一 `BeforeRun` 写入点。详情返回非空 `cite_sources: boolean`。前端负责把恢复后的选择随下一条消息显式发送；后端即使看到镜像为 true，省略参数的新请求仍然关闭。这样保留 `session-turn-selection` 的请求隔离原则。

替代方案是让后端直接从会话行继承开关。该方案会改变现有“镜像不参与请求解析”的约束，也让排队请求和旧客户端行为不透明，因此不采用。

### D2：拆分“用户交互”与“结果溯源”两个 root 能力开关

保留 `userInteractionsEnabled` 专管 clarification、follow-ups 和 internal 工具事件，新增独立的 `citeSourcesEnabled`。`combineRegularAndRootTools` 只在交互式 root 且开关为 true 时追加 `cite_sources`；子 Agent tools[] 和 scheduled root 永远不追加。

root Run 仅在该开关为 true 时创建 `sourceLedger`、初始化失败预算和准备 `toolsJSONWithoutCite`。`nameOperatorMCPServers` 在没有 cite 工具时自然保持原列表。关闭的交互式 root 若仍伪造 `cite_sources`，在确定性预分发中返回固定的“本回合未启用”错误，不访问台账、不进入失败预算；子 Agent 和 scheduled turn 的伪造调用仍走 unknown-tool。

复用 `interactive` 会迫使 clarification/follow-ups 与溯源一起开关，因此不采用。关闭时仅依赖“工具不在 tools[]”也不够，因为已有部署的旧提示词或历史可能诱导模型继续调用。

### D3：Source Citations 由代码渲染，配置不再携带固定引用规则

`prompt.RenderInput` 增加纯数据布尔字段，例如 `SourceCitations`。root 的 prompt 组装只在 `interactive && citeSources` 时设置它；动态子 Agent 的组装始终为 false。`RenderSystemPrompt` 在 BasePrompt 之后渲染独立、固定版本的 Source Citations 段落；关闭时逐字节保持既有输出。

提示词规定以下顺序：主 Agent 先直接取得 MCP/webfetch 结果；在完整回答前生成候选 Markdown 链接；label 逐字复制一个原子原始值，不改变数字、精度、单位、日期、名称或拼写；同一来源多次调用时提供真实 `tool_call_id`；提交 `cite_sources`；收到成功结果后再自行组织回答并原样使用返回的 Markdown。子 Agent 内部结果不可引用，需要引用的数据必须由 root 自己取得。保留“修正后最多重试一次，再失败放弃”的退出规则。

`services/agent/config.example.yaml` 删除原 Source Citations 段落。Nacos 和其他自有配置也必须删除旧段落，否则关闭时旧提示词仍会要求调用不存在的工具。新增规则只随代码发布，不再要求每次措辞调整都同步配置。

### D4：工具接收候选 Markdown，而不是重复的来源字段和值

新参数形状为：

```json
{
  "citations": [
    {
      "markdown": "[1234.56](anchor_mcp:mcp__ExampleData__ExampleQuery)",
      "tool_call_id": "call_optional_when_ambiguous"
    },
    {
      "markdown": "[example](https://example.com/page)"
    }
  ]
}
```

顶层只允许 `citations`，每项只允许 `markdown` 和可选非空 `tool_call_id`；`citations` 为 1–20 项并保持顺序，schema 和服务端均拒绝未知字段。因为目标身份已经包含在每条链接里，不再要求“一次调用一个来源”，也不重复提交 `type`、`mcp_server`、`mcp_tool`、`url` 或独立 `values`。一次调用仍保持原子性：任一项失败则整批失败，不返回部分 verified 结果。

候选 `markdown` 必须恰好包含一条行内链接，不允许额外前后文、图片、自动链接、嵌套链接或换行。解析器拆分 label、目标并处理 Markdown 反斜杠转义；用于来源包含校验的是解码后的 label。普通 label 仍最多 80 runes，label 本身为 http(s) URL 时最多 500 runes。

保留独立 `tool_call_id` 是因为 `anchor_mcp` 只编码 server/tool，无法区分同一工具在当前 Run 的多次成功调用。歧义错误继续列出候选真实 ID；模型不得把占位符、工具名或 cite_sources 自身调用 ID 当作来源 ID。

候选目标必须是无歧义的规范身份。MCP server/tool 在 `url.PathEscape` 之后还把每个 `_` 编码为 `%5F`，因此原始 `__` 只可能是 server/tool 分隔符；解析器拒绝仍含多个或重叠双下划线的候选，再对两个组件做 `PathUnescape`。单下划线的非规范候选仍可理解，但模型必须使用成功结果中的规范链接。前端现有 `decodeURIComponent` 能直接还原 `%5F`。

### D5：来源匹配仍由真实台账决定，工具只做确定性证明

解析候选目标得到引用身份：

- `anchor_mcp:mcp__<server>__<tool>` 解码为 MCP server 和 tools[] 中的完整注册工具名，包括 operator prefix。
- http(s) 目标作为 internet 来源，允许匹配 webfetch 的请求 URL 或最终 URL；成功输出仍使用最终 URL。
- 其他 scheme、空 server/tool、非法百分号编码、URL userinfo 和不存在的目标均拒绝。

internet 身份比较前，候选 URL 与台账的请求/最终 URL 都经过同一个 `escapeMarkdownLinkTarget`，使原始括号与候选的 `%28`/`%29` 表达等价，同时保留已有百分号编码，不把 `%2F` 等有语义保留字解码成其他 URL。输出目标仍取匹配记录的最终 URL。

随后复用当前 Run 台账：先按可选 `tool_call_id` 和来源身份筛选，再要求恰好一条成功记录的解码文本逐字包含解码后的 label。`web_search` 结果仍不进入台账；需要网页引用时必须先 `webfetch`。spill preview、webfetch digest/truncation 和失败结果的既有边界不变。

不做模糊匹配、额外 LLM 判断或远端重取。来源为 `12345678901.23` 时，`123.46 亿元` 不是合法 label；模型若需要写换算值，只能把它作为未挂引用的自行陈述，不能把换算后的值伪装成已验证原始值。

### D6：成功后返回规范 Markdown，模型确认后再作答

验证通过后，后端用现有安全 renderer 重新生成规范 Markdown，而不是信任模型提交的原始字节。MCP 目标来自匹配记录的规范身份，internet 目标来自最终 URL；label 使用解码后的原始值并做既有行内转义，目标做既有安全编码。返回项保持输入顺序，包含 `content`（原始值）、`markdown`、`verified:true` 和实际 `tool_call_id`。

这意味着后端只规范化 Markdown 的安全表达，不改变原始值的显示语义。模型必须使用返回的 `markdown`，不能继续使用未验证候选、修改目标或自行生成 `anchor_mcp:` 链接。后端仍不检查最终正文是否照做，这是提示词契约而非终局硬保证。

### D7：队列、审计和数据库沿用现有扩展点

`run.QueueEntry` 新增 `cite_sources,omitempty`，pump 和 reconciler 恢复到 turn 请求；旧条目缺字段即为 false。无锁降级路径直接使用已解析请求，不另建开关来源。turn 审计的 config JSON 增加 `cite_sources`，便于解释某轮为何提供或撤回工具。

新增 `040_session_cite_sources.sql`，给 `sessions` 和 `sessions_deleted` 增加 `last_cite_sources TINYINT(1) NOT NULL DEFAULT 0`。`scheduled_sessions` 不增加该列。模型读取、turn 启动镜像、删除归档和所有手写测试 schema 同步更新。存量行、新建行和 scheduled 转换副本均为 false；镜像写入失败仍只 WARN，且不改 `update_time`。

### D8：失败预算、internal 持久化和历史重放不变

开启的 root Run 继续按 assistant round 统计失败，连续三个失败 round 后从 tools[] 撤回 cite_sources 并追加 live-overlay 隐藏指令。撤回只在开关为 true 时发生；新 Run 若再次开启则重新提供工具并清零，新 Run 若关闭则完全没有工具和台账。

cite_sources 的 tool_call/tool_result 仍带 internal 标记，经 round-final batch 写入 `tool_calls` 并在历史重建时作为普通 transcript 重放。旧 turn 已生成的 Markdown 不迁移；旧 schema 的历史工具调用可以重放，但新调用必须使用新参数。台账不跨 turn 重建。

## Risks / Trade-offs

- [旧客户端未发送开关，发布后既有会话突然不再溯源] → 这是默认关闭的明确行为；迁移说明和发布说明要求前端同步上线，旧客户端不需要修改即可继续普通对话。
- [配置中残留旧 Source Citations，关闭时模型仍尝试调用] → 示例和部署文档删除旧段落；关闭的交互式 root 返回固定未启用错误，不消耗失败预算或访问台账。
- [模型生成的 Markdown 含转义、括号或恶意目标，解析与显示不一致] → 使用单一严格解析入口，解码后再匹配，成功后统一安全重渲染；table-driven 测试覆盖括号、反斜杠、百分号、userinfo、嵌套结构和额外文本。
- [模型提交换算值或自拟文本，引用失败增多] → 工具错误明确“label 必须逐字复制原始值”，提示词禁止换算和改写；失败预算限制最坏开销。
- [主 Agent 把研究委派给子 Agent，导致无可引用来源] → 开启时提示词明确要求需要引用的数据由 root 直接取得；不把子 Agent 文本包装成已验证来源。
- [新布尔镜像与现有可空原始选择列语义不同] → 详情始终返回 true/false；省略即 false 是请求契约，镜像不用于请求解析，避免引入无意义的 null 状态。
- [数据库未迁移即部署新二进制，会话读取热路径失败] → 迁移必须先于 API/Agent 发布；回滚先恢复二进制，再按迁移注释决定是否删除新列。

## Migration Plan

1. 在现有数据库手动应用 `040_session_cite_sources.sql`，确认 `sessions` 与 `sessions_deleted` 均存在 `last_cite_sources` 且默认 0。
2. 发布包含新契约的 API 与 Agent；旧请求自动关闭溯源，新请求可逐 turn 开启。队列中旧条目按关闭执行。
3. 配套发布前端开关：默认 false，同 Session 内保持，从详情恢复并随消息发送。
4. 从 `services/agent/config.example.yaml` 对应的实际部署配置（包括 Nacos）删除旧 Source Citations 段落，重启 agent 使代码提示词生效。
5. 回放本地真实来源结果 fixture，覆盖候选链接格式、逐字值、重复来源歧义和主/子 Agent 可见性；再用真实模型验证“先候选链接、后回答”的提示词流程。

回滚时先恢复旧前端/后端二进制。旧后端无法理解新工具 schema，因此已开启新契约的进行中间 turn 不应跨版本续跑；持久化的旧/新工具对都可作为普通历史 transcript 保留。数据库新增列可保留，旧代码不读取；只有在确认不再回滚后才按迁移注释手动删除。

## Open Questions

无。候选 Markdown 的输入形状、默认关闭、会话镜像、代码管理提示词和仅主 Agent 溯源均已确定。真实模型对修订提示词的遵守程度属于上线验证项，不改变本设计契约。
