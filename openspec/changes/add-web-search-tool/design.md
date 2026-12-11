## Context

`webfetch` 能抓取已知 URL，但没有搜索发现能力。Blowball 的本地 `ToolSpec`、工具授权、并发执行、事件和持久化已经成熟；`add-responses-protocol` 将提供模型级协议路由和 Responses 流式客户端。当前目标网关已实测支持 Responses 原生 `web_search`，返回实际 query、搜索生命周期和 `action.sources`，同时支持 `store:false` 与显式 sources include。

探测也揭示了两个边界：当前网关的 message annotations 为空，不能把综合答案中的值可靠映射到具体 URL；`max_tool_calls:1` 的一次实测仍产生了 2 次搜索，因此它不是当前网关的硬成本控制手段。

## Goals / Non-Goals

**Goals:**

- 向主 Agent 暴露普通本地 `web_search(query)` function tool。
- 让 Chat Completions 和 Responses 主模型都通过同一本地工具循环使用搜索。
- 在独立 Responses sidecar 中执行原生搜索，复用模型连接、用户 token、raw capture 和取消路径。
- 返回最终答案、每次实际搜索的 query/sources 和实际搜索次数，并设置确定性输入输出边界。
- 保持主会话只包含普通 assistant tool_call 与 role=tool 结果。

**Non-Goals:**

- 不接入 Anthropic 或其他搜索协议。
- 不把 Responses 原生 web_search items 直接注入主 agent 请求或持久化历史。
- 不自动进入 `cite_sources` 来源台账，不把搜索 URL 标成已验证网页引用。
- 不改变 `done.usage`、`turn_usage` 或 registry tool 的 usage 聚合通道。
- 不引入独立搜索服务商、数据库表、HTTP API 或新 SSE 事件类型。
- 不承诺 `max_tool_calls` 是当前网关可执行的硬上限。

## Decisions

### D1：搜索是本地工具，Responses 只是 sidecar 实现

主模型看到的 `web_search` 与其他 registry function tools 完全相同。工具执行时调用专用 search model，得到归一化结果后作为普通 tool result 返回。

替代方案是在主请求直接声明 Responses 原生 web_search。该方案要求主 loop、历史回放、来源账本和对外事件都理解服务端工具，而且 Chat Completions 主模型无法共用；sidecar 方案以额外一次专用模型调用换取协议一致性和明显更小的 blast radius。

### D2：工具包与模型适配通过窄 `SearchClient` 隔离

`pkg/tool/websearch` 负责输入 schema、参数校验、结果裁剪、ToolSpec 注册和错误语义，不导入 `pkg/agent`。它依赖窄接口：

```text
Search(ctx, model, query) → SearchResponse{Answer, Searches, SearchCount}
```

`pkg/agent` 提供生产 adapter，把该接口接到 `ClientResolver`。Resolver 按 search model 解析有效协议和连接；只有 Responses 实现支持 Search，其他协议返回明确的 capability error。配置启动校验提前拒绝有效协议不是 Responses 的 search model。

这样不需要为通用 `LLMRequest` 增加原生工具字段，也不需要让 `LLMResponse` 承载搜索专属结构。

### D3：最小配置与显式工具授权

配置仅新增：

```yaml
tools:
  web_search:
    enabled: true
    model: deepseek-v4.1-flash-oai
```

`enabled` 缺省 false；启用时 model 必填且必须存在于启动模型目录。模型有效协议允许来自条目覆盖或全局 `openai.protocol`，但解析结果必须是 `responses`。启用只注册能力，Agent 仍需在 `agents.*.tools` 中列出 `web_search` 才会看到它；启用但未授权不产生模型调用。

工具超时复用现有 `tools.timeouts.web_search`，配置示例给出 90s 建议值；到期、turn 取消或 shutdown 必须取消供应商流。未配置该通用超时时保持现有工具超时的 opt-in 语义，并仍受 turn 总时长限制。

### D4：Responses 搜索请求是独立、无状态的一次性调用

Responses Search 实现使用：

- `tools: [{"type":"web_search"}]`；
- `store:false`；
- `include:["web_search_call.action.sources"]`；
- `max_output_tokens:4096`，限制 sidecar 生成预算；
- `max_tool_calls:1` 作为协议提示。

不使用 `previous_response_id`，不把主会话历史发送给 search model；输入只包含当前工具 query 和固定的搜索回答指令。`max_tool_calls` 只服务于遵守该参数的供应商，本地结果始终报告实际调用数，不宣称强制限制。

Sidecar 可以复用 Responses SSE transport 和 idle watchdog，但不向主 turn 发射正文/reasoning token。最终答案取最后一个含非空 output_text 的 assistant message，避免把“我来搜索”之类的中间 message 拼进答案。

### D5：结果保留搜索调用结构并确定性裁剪

本地工具的 result 包含：

```json
{
  "answer": "...",
  "searches": [
    {"query":"...", "sources":["https://..."]}
  ],
  "search_count": 1
}
```

`searches` 按 Responses output 中 web_search_call 的顺序排列；每个 entry 保存实际 query 和该调用 sources。只有 `action.type=search` 的 completed 项计入 `searches` 和 `search_count`；completed `open_page`/`find_in_page` 属于读取动作，不要求 query 且不产生 search entry。任一 web_search_call 非 completed 仍使整个调用失败。`search_count` 不受来源裁剪影响。

边界固定为：用户 query trim 后 1–2000 runes；最终 answer 最多 100 KiB，超出时 UTF-8 安全截断并带可见标记；所有 searches 合计最多保留 50 个来源；来源按各自 search 内首次出现顺序去重。仅保留最长 4096 bytes 的绝对 http(s) URL，拒绝含 userinfo 的 URL，不把其他 scheme 或凭据带入结果。

供应商当前返回 `action.queries` 时，过滤空白项并按数组顺序以换行连接进既有 `query` 字段，以保留一次 search call 的全部实际问题；仅当该数组没有有效项时回退到已弃用的 `action.query`。归一化后仍无实际 query 的 completed search 返回错误，不写空查询成功结果。

成功至少要求一个 completed web_search_call 和一个非空最终答案。搜索可以合法地没有 sources，此时对应 `sources=[]`；但模型完全未执行搜索、搜索调用失败、Responses failed/incomplete 或最终答案为空时，工具返回错误，不把模型凭记忆生成的答案伪装成搜索结果。

### D6：沿用普通工具生命周期与观测，不扩大持久化面

`web_search` 使用现有 tool_call/tool_result、标准 status envelope、并行工具执行、round cap 和历史工具对回放，不新增 SSE 或消息类型。Raw capture 以 `web_search` 作为 sidecar agent 标签记录实际 Responses 请求与终态，包含 search usage；failed/incomplete 仍按工具错误返回，但 `kind=error` 的结构化 raw payload 同时保留错误、供应商 status、usage 和实际 completed search_count，即使最终 answer 缺失也不丢弃已收到成本。API key、Authorization header 和 URL userinfo 不进入日志或工具结果。

Sidecar usage 首版不并入主 turn 的 `done.usage` / `turn_usage`，因为 registry tools 当前没有 usage 回传通道；该 exclusion 必须在运行文档中明确，避免把 turn usage 误解为包含全部副驾成本。

### D7：搜索来源不等于已验证网页引用

由于当前网关没有提供 answer span 到 URL 的可靠 annotations，本变更不把 search sources 加入 `cite_sources` 台账，也不将同一份 answer 复制为每个 URL 的可验证文本。

主 Agent 若需要现有 `verified` internet 引用，应先对选定 URL 调用 `webfetch`，再按既有 webfetch 来源路径执行 `cite_sources`。搜索工具描述应明确“返回搜索答案与来源；需要引用网页原文时使用 webfetch”，而不是暗示来源内容已经逐页验证。

### D8：fake Responses 契约测试加一次真实网关验证

单元测试覆盖配置、授权、参数、请求 shape、SSE 聚合、最终 message 选择、来源去重/裁剪、错误和取消。集成测试分别用 Chat Completions 与 Responses 主模型调用同一个本地工具，验证主协议不影响 sidecar。

真实网关验证是 opt-in 发布门禁，覆盖实际搜索、sources、store:false 和实际 search_count；特别检查 `max_tool_calls` 是否仍被忽略，但测试不得把它当作当前网关硬上限。

## Risks / Trade-offs

- [当前网关可能忽略 max_tool_calls，成本和延迟仍会扩张] → 只把它作为提示，使用输出预算、可配置工具超时和实际 search_count 观测；不宣称硬次数上限。
- [综合答案与 URL 之间缺少可靠映射] → 不提供自动 verified 引用；需要强引用时通过 webfetch 获取当前轮网页内容。
- [sidecar 比主模型原生搜索多一次模型调用] → 使用明确的低成本 search model，避免主循环协议改造，并用 raw capture 记录真实成本。
- [多段 message 容易把搜索前言混入答案] → 只选择最后一个非空 output_text message，并添加对应 fixture。
- [来源可能是跟踪跳转 URL 或带敏感 userinfo] → 保留实际来源顺序但校验 scheme/长度并拒绝 userinfo；不宣称 URL 已规范化或内容已访问。
- [主模型可能把无来源答案当成已搜索] → 至少要求一个 completed web_search_call；未搜索或失败均返回错误。

## Migration Plan

1. 先完成并部署 `add-responses-protocol`，确认目标 search model 以 Responses 正常工作。
2. 在 Agent 配置启用 `tools.web_search` 并设置 model，在目标 agents 的 tools 中授权 `web_search`；建议同时配置 `tools.timeouts.web_search: 90s`。
3. 按配置来源更新本地文件或 Nacos，并重启 Agent 副本；无需新增数据库 migration。
4. 执行 fake 集成测试和一次真实搜索，检查普通工具事件、sources、raw capture 与 turn usage exclusion。
5. 回滚时先从所有 agents.tools 移除 `web_search`，再设置 enabled=false，发布完整配置并重启 Agent 副本；不得在仍有引用时单独禁用，否则工具不再注册并会按未知工具路径构建失败。主模型协议无需回滚，历史中的普通工具对仍可按现有规则读取。

## Open Questions

无阻塞问题。若后续要求搜索成本进入 turn usage、搜索来源直接进入 cite_sources，或主模型原生交错搜索，应分别作为独立变更设计，不在本实现中隐式扩展。
