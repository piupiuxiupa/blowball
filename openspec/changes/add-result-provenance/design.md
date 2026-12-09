## Context

Confucius 的 registry 工具分发集中经过 `dispatchRegistryTool`，每次调用已有 `tool_call_id`，结果通过统一 envelope 进入模型上下文、SSE 和 `tool_calls`。用户 MCP 的真实 server/tool 位于 `mcp_call` 参数中；operator MCP 由独立 proxy ToolSpec 执行，orchestrator 已持有 server→registered-tool 映射；webfetch 返回请求对应的最终 URL 和 body。这些现有信息足以在不重新请求远端、不修改工具返回形状的情况下建立引用台账。

本设计只提供“来源存在且返回内容包含被引用文字”的确定性证明，不把字符串包含包装成事实真实性或自然语言蕴含判断。最终回答仍由模型生成，提示词负责引导其使用工具结果。

## Goals / Non-Goals

**Goals:**

- 在交互式 root Confucius 中提供不新增配置字段的 `cite_sources` 合成工具。
- 只引用当前 Run 内 root 直接执行成功的 MCP/webfetch 调用，并精确保留 `tool_call_id`。
- 对解码后的实际工具返回文本做精确包含校验，对多次同类调用进行唯一性检查。
- 由后端生成统一、安全、可直接写入最终回答的 Markdown。
- 用按 round 计的失败预算约束模型反复重发失败引用调用的开销，并让每类定位失败都说明修正方式。
- 复用现有工具事件、持久化和历史重建，不增加新的对外协议。

**Non-Goals:**

- 不接收完整回答草稿，不做全文替换，不让工具调用直接成为终态回答。
- 不在最终 token 之后检查、追加或改写回答；模型是否调用工具和采用结果是提示词契约，不是后端硬保证。
- 不支持动态子 Agent 内部调用、scheduled turn、跨 turn 或历史会话来源。
- 不修改前端，不解释或渲染 `anchor_mcp:`。
- 不判断释义、单位换算、计算结论或自然语言事实真实性。
- 不读取 MCP spill 文件补足 preview 之外的内容，不保留或校验 webfetch digest 前的网页原文。

## Decisions

### D1：使用交互式 root 合成工具，而不是 registry 工具

`cite_sources` 在 `combineRegularAndRootTools` 中仅当 `interactive=true` 时加入 tools[]，并在 root `dispatchToolCalls` 的确定性预分发阶段拦截。它不注册进进程级 `tool.Registry`，不要求出现在 `agents.confucius.tools`，也不会进入动态子 Agent 或 scheduled turn。

这与交互工具的可见性模式一致，同时让实现直接访问当前 Run 的可变台账。伪造同名调用的非目标 Agent 按现有 unknown-tool 路径处理。

### D2：台账是 Run 局部对象，静态 MCP 归属通过 turn context 注入

在 `Confucius.Run` 开始时创建 `sourceLedger`，Run 结束后自然释放。ledger 使用 mutex 保护并发工具结果写入；不同 session、用户和 Run 不共享可变状态。

orchestrator 将现有 `serverTools` 反向整理为不可变的 registered-tool→server catalog，并通过 context 注入当前 turn。Confucius 构造签名保持不变；生产路径和测试均可显式提供 catalog。catalog 只描述身份，不保存结果或凭据。

同一份 catalog 还决定 `cite_sources` 描述里的 server 名。operator MCP 工具在 tools[] 中只以注册名称出现，server 名此前只存在于系统提示的 `### <server>` 标题里；2026-12-09 的会话 `01a2596c` 中，模型因此把工具名当作 `mcp_server`（填 `FinGeneralQuery` 而不是 `GilData`），5 次引用全部失败，而它提交的值其实都存在于取数结果中。`mcp_list_servers` / `mcp_list_tools` 只覆盖 per-user server，补不上这个信息。因此 orchestrator 在构造 root 之后，用 context 里的同一份 catalog 完成工具列表：agent 持有 operator MCP 工具时，`cite_sources` 描述末尾按 tools[] 顺序逐一列出“注册名称 → server 名”，只列该 agent 实际持有的工具；不持有时列表逐字节不变。撤回用的列表不含 `cite_sources`，其余条目也不变，无需同步。schema 中 `mcp_server` 的说明同时标明它是 server 名而非工具名。

root `dispatchRegistryTool` 在调用结束后先沿用 `renderToolResult`，仅当 envelope `status=0` 时按工具类型捕获一条来源记录。失败、未知工具和渲染失败均不可引用。中间 length-continuation 的工具分发复用同一入口，因此同样被记录。

### D3：三类来源分别适配，内容以实际返回值为准

来源分类 SHALL 先查询 operator MCP catalog，再识别内置 `mcp_call`/`webfetch`，从而允许内置 webfetch 未启用时由 operator MCP 合法注册同名工具。内置名称不再优先于已登记的 MCP 归属。

每条来源记录至少包含 `tool_call_id`、类型、规范来源身份和若干可搜索文本片段：

- 用户 `mcp_call`：从调用参数读取 `server`、`tool`；从返回结果的 `content[]` 中分别收集 `type=text` 的 `text`，不跨 content item 拼接证据。发生 spill 时只收集实际返回 envelope 的 `preview`，不读取 `path`。
- operator MCP proxy：通过静态 catalog 取得 server；`mcp_tool` 使用模型在 tools[] 中看到的完整 registered tool 名称，包含 operator 配置的 prefix，不猜测远端原名。文本提取与 MCP `content[]` 相同。
- `webfetch`：记录调用参数 URL 和返回结果的最终 `url`，可搜索文本为返回的 `body`。重定向后输出最终 URL；digest、truncated 等状态不改变精确包含规则。

验证发生在 JSON envelope 解码之后，避免换行、引号等 JSON 转义造成假阴性。非文本 MCP content、preview 之外内容以及 digest 前原文均不在可验证集合内。引用验证不发起网络请求，也不重新执行工具。

### D4：一次调用一个来源，`values` 只接收原子值

工具接收：

```json
{
  "type": "mcp",
  "mcp_server": "gildata",
  "mcp_tool": "query_service",
  "tool_call_id": "call_optional",
  "values": ["99.95%", "2024-06-30"]
}
```

一次调用只描述一个来源。`type` 只接受 `mcp` 或 `internet`，`tool_call_id` 为可选的本轮精确定位键；MCP 要求非空 `mcp_server`、`mcp_tool` 并禁止 `url`；internet 要求绝对 http(s) `url` 并禁止 MCP 字段。`values` 必须包含 1–20 项并保持输入顺序，每项 trim 后为非空单行值：普通值至多 80 runes，值本身是 http(s) URL 时至多 500 runes。schema 和服务端解码均拒绝未知字段。

原子值约束针对模型把整句或整段当作引用内容提交的问题：数字、日期、名称、术语和网址能在 80 runes 内表达，句子和段落不能。长度与单行规则在参数校验和 renderer 两层执行。按来源分组取代逐项重复来源字段：模型不在一次调用里混排多个来源，而是每个来源一次调用、按需多次调用。

每个 value 展开为一个携带同一来源身份的 `citationRequest`，来源定位与内容校验仍按值进行。一次调用保持原子语义：任一值的参数、来源或内容校验失败，整个调用返回错误 tool result，不返回部分可用 citations，也不产生额外事件；模型可在后续 round 修正。

### D5：先定位来源，再验证内容；任何歧义都失败

无 `tool_call_id` 时，先按类型和来源字段筛选当前 Run 的记录，再保留任一文本片段精确包含 `value` 的记录：

- MCP 必须匹配 server 和 registered/remote tool 身份。
- internet 的输入 URL 可匹配请求 URL 或最终 URL，避免重定向导致无法引用。

只有恰好一条记录满足时才成功。零条表示来源不存在或内容未验证；多条表示引用有歧义，错误信息要求模型补充对应 `tool_call_id`。不得按时间、参数相似度或“最近一次”静默选择。

提供 `tool_call_id` 时，只检查该条记录，同时要求类型和来源字段一致、调用成功且内容包含；ID 不存在或不一致均失败。该 ID 用于内部定位和成功结果回显，不写入 MCP anchor。

定位失败不再统一报告为“不匹配”，而是按阶段区分原因并给出修正方式：`tool_call_id` 不对应本轮任何来源调用（省略它，或改用此前成功的 webfetch/MCP 调用的真实 ID）；来源身份在本轮没有成功调用（internet 原样复制请求或返回的 URL，MCP 原样复制此前成功调用的 server/tool）；来源存在但未逐字包含 value（从来源结果原样复制）；歧义（列出候选 `tool_call_id`）。区分 ID 与内容尤其重要：占位符 `"."` 之类的 ID 能通过参数校验，却让每次定位都落空，若只报“内容不匹配”，模型会一直修改 value。错误不回显模型提交的 URL、server 或 tool；三类落空错误保留 `no matching current-turn source` 前缀以便检索。类型专属字段的参数错误同样点名要省略的字段，并列出该类型应提交的字段。

### D6：后端统一生成 Markdown，模型不得改写目标

成功结果为每个输入 `value` 返回相同位置的 `content`、`markdown`、`verified:true` 和实际 `tool_call_id`：

```json
{
  "citations": [
    {
      "content": "99.95%",
      "markdown": "[99.95%](anchor_mcp:mcp__gildata__query_service)",
      "verified": true,
      "tool_call_id": "call_123"
    }
  ]
}
```

MCP 目标固定为 `anchor_mcp:mcp__<server>__<tool>`；internet 目标固定为所选 webfetch 记录的最终 URL。label 中的链接、自动链接、图片、强调、代码、删除线等行内 Markdown 语法由统一 renderer 转义；含任何换行或超出长度上限的 value 在校验和 renderer 两层均拒绝，不产生 verified 结果。目标中的空格、括号等分隔字符由统一 renderer 百分号编码，反斜杠编码为 `%5C` 且已有百分号编码保持不变；internet 仅输出 http(s)，带 userinfo 的请求或最终 URL 均拒绝，且错误不得回显用户名或密码。请求 headers、MCP auth 和其他凭据不进入引用结果。

root 提示词要求：最终回答涉及本轮 MCP/网页内容时，先调用工具，每个来源一次调用，只提交结论引用到的原子值；在对应引用位置原样使用成功结果的 `markdown`，不得修改链接目标、使用失败项或编造未验证来源。后端不检查最终文本是否照做。

### D7：引用调用是普通的非终态工具轮次

`cite_sources` 可以与其他调用出现在同一 assistant round，但只能引用此前已经完成的工具轮次。由于确定性预分发先于本轮 registry/sub-agent 执行，同轮引用一个正在并行产生的来源会失败；提示词明确要求在来源结果返回后另行调用。

成功的引用调用不修改 `followUps`、clarification、round cap、finalContent 或 artifact gate。模型收到结果后仍需生成正常最终回答。连续失败时的撤回见 D9。

### D8：复用现有持久化，不增加引用副本表

`cite_sources` 的 assistant tool_call 和规范化 tool result 按现有 round-final batch 写入 `tool_calls`。成功 result 中的 `tool_call_id` 和 Markdown 已提供足够的审计快照；不新增消息行类型、SSE 事件、Redis key 或 MySQL 表。

历史重建继续把该工具对作为普通模型 transcript 重放。旧 turn 没有台账时不能在后续 turn 补引用；最终回答里已经生成的 Markdown 只是 assistant 正文，不需要迁移。

### D9：失败预算与工具撤回

失败的引用调用只是普通的 tool 错误，模型可以每轮重发。没有预算时唯一的上限是 `max_rounds`：弱模型会用占位符填满互斥字段并原样重发，直到耗尽整轮配额（2026-12-09 的事故即烧满 500 轮）。

root 以 assistant round 为单位统计失败：某 round 只要存在失败的 `cite_sources` 调用即计为失败 round，全部成功才清零，不含该工具的 round 不改变计数。按 round 而不是按调用计数，使“同一轮里一次成功、一次失败”的循环无法靠成功项不断清零。

连续 3 个失败 round 后，当前 Run 撤回该工具：`toolsJSON` 换成构造时渲染好的 `toolsJSONWithoutCite`（只少 `cite_sources`，其余条目不变），后续请求的 token 估算、compaction 信封与实际请求保持一致；Run 开始时恢复完整列表并清零计数。若第三次失败发生在中间 length 响应的工具分发中，续写函数在分发后重新读取当前 `toolsJSON`，不能继续使用该 round 初始请求里的旧 tools 副本。撤回不依赖模型配合：模型若继续调用，只得到一条固定的“已撤回”结果，不再校验参数、不访问台账、不再计数。

撤回的 round 末尾（该 round 的 `<tool_budget>` 之后）追加一条隐藏 user 指令，说明工具已不在 tools[] 中，要求模型继续完成任务并在不新增引用链接的情况下作答，已验证的 Markdown 仍可使用。它与 artifact 修正一样进入 turn 局部的 live overlay：mid-turn compaction 从持久化行重建上下文，而该指令没有行，只能由 overlay 带回。为避免它被当成用户请求，artifact 意图分类使用 Run 开始时捕获的 live messages，而不是追加过隐藏指令的列表。指令不产生消息行、`tool_calls` 行或 SSE 事件；撤回只记一条 WARN 日志。

预算取 3：给一个顽固来源三次尝试，同时把最坏情况下的浪费限制在三个 round。工具描述和 root 提示词同时要求“失败后修正重试一次，再失败就放弃”，让合作的模型在触及预算前自行退出。

## Risks / Trade-offs

- [模型忽略工具或改写 Markdown，导致最终回答没有规范引用] → 首期明确这是提示词约束而非硬保证；通过工具描述、root 提示词和集成测试覆盖预期路径，后续如需硬保证再单独设计终局校验。
- [精确包含拒绝合法释义或计算结论] → 有意将证明范围限制为文字/数值来源；错误信息引导模型引用实际返回片段，不引入模糊匹配或额外 LLM 判断。
- [模型把整句或整段当作引用值提交] → `values` 必须单行，普通值不超过 80 runes，参数校验与 renderer 两层拒绝；错误信息要求只提交被引用的原子值，工具描述和 root 提示词要求每个来源一次调用。
- [同一工具多次调用得到相同内容] → 拒绝歧义并要求 `tool_call_id`，避免错误归因。
- [大 MCP 结果只有 preview 可校验，或网页经过 digest] → 明确只证明实际工具返回内容，不读取可能被后续覆盖的 spill 文件，也不宣称原始网页包含该文字。
- [并行工具写台账产生数据竞争或跨用户泄漏] → Run 局部 ledger、mutex 和 context 静态 catalog；测试覆盖并发记录和不同 Run 隔离。
- [特殊字符破坏 Markdown 或引入非预期 scheme] → 统一 renderer、严格来源白名单和 table-driven 测试；不允许模型直接提供最终 MCP target。
- [模型反复重发失败的引用调用，直到耗尽 max_rounds] → 连续 3 个失败 round 后撤回工具并追加隐藏指令；撤回不依赖模型配合，伪造调用只得到固定错误。
- [撤回在 turn 中途改变 tools[]，使 provider prefix cache 失效] → 只在失败预算耗尽后发生一次；此时该 turn 已经异常，估算与 compaction 信封随实际 tools[] 变化，保持准确。
- [预算切断本可收敛的引用] → 最多损失引用链接而不影响回答；成功的 round 会清零计数，提示词的退出规则让合作的模型在触及预算前放弃。
- [模型把 operator MCP 的工具名当作 mcp_server，引用连续失败] → `cite_sources` 描述逐一列出该 agent 持有的 operator 工具及其 server 名，schema 标明 `mcp_server` 是 server 名；只列实际持有的工具，不暴露未授权的 server。

## Migration Plan

仅需发布并重启 agent 服务，API/Scheduler/officevers 无需配合。无配置、数据库或缓存迁移。回滚时恢复旧 agent 二进制即可；历史中的 `cite_sources` 工具对仍可作为普通工具记录重建，已生成的 assistant Markdown 不需要清理或改写。失败预算没有配置字段；`services/agent/config.example.yaml` 的 root 提示词新增了退出规则，使用自有提示词的部署需要自行同步这一条。operator MCP 的 server 名列表写在 `cite_sources` 的工具描述里而不是提示词里，使用自有提示词的部署无需为它修改任何配置。

## Open Questions

无。全文替换、终局强制校验、子 Agent/scheduled 支持和原始网页语义校验均明确留作后续独立变更。
