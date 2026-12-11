# web-search Specification

## Purpose

TBD: Define the local `web_search` tool contract and its Responses search sidecar behavior.

## Requirements

### Requirement: web_search 配置与工具授权

系统 SHALL 支持 `tools.web_search.enabled` 与 `tools.web_search.model`。`enabled` 缺省为 false；启用时 model SHALL 非空、存在于 Agent 启动模型目录，且其有效协议 SHALL 解析为 `responses`。未知模型、非 Responses 协议或其他无效配置 SHALL 使 Agent 在业务就绪前启动失败，错误不得包含 URL、API key 或用户 token。

启用时系统 SHALL 在本地 registry 注册名为 `web_search` 的普通 ToolSpec；Agent 只有在既有 `agents.*.tools` 中显式列出该名称时才获得工具。禁用时不得注册；若 Agent 仍引用它，启动/构建 SHALL 通过现有未知工具路径明确失败。该工具 SHALL 使用普通 tool_call/tool_result 与持久化路径，SHALL NOT 新增 SSE 事件或要求 Responses 主模型协议。

#### Scenario: Chat 主模型调用本地搜索

- **WHEN** web_search 已启用并授权，主模型条目使用 chat_completions，search model 使用 responses
- **THEN** 主模型收到普通 function 定义并可调用 web_search，搜索由 Responses sidecar 执行

#### Scenario: Responses 主模型仍调用本地函数

- **WHEN** 主模型与 search model 都使用 responses
- **THEN** 主请求中的 web_search 仍是普通 function tool，原生 web_search 只出现在独立 sidecar 请求中

#### Scenario: 搜索模型协议错误拒绝启动

- **WHEN** tools.web_search.enabled=true，但配置模型不存在或其有效协议为 chat_completions
- **THEN** Agent 启动失败并指出 web_search 模型配置问题，不等待首次工具调用

#### Scenario: 启用不等于授权

- **WHEN** web_search 已启用但某 Agent 的 tools 未列出 web_search
- **THEN** 该 Agent 的 tools[] 不含 web_search，也不会发起 sidecar 搜索

### Requirement: web_search 输入契约

`web_search` SHALL 仅接受一个 `query` 字符串字段，JSON Schema SHALL 设置 `additionalProperties:false`。服务端 SHALL trim query 并要求其为 1–2000 runes；空白、超长、错误类型和未知字段 SHALL 返回普通错误 tool result，不得发起供应商请求。

工具描述 SHALL 说明它用于互联网搜索、返回综合答案与实际来源，并在需要当前轮已验证网页引用时引导模型对选定 URL 使用 `webfetch`。

#### Scenario: 合法查询进入 sidecar

- **WHEN** 模型调用 web_search，query 为带首尾空白的非空有效问题
- **THEN** 服务端以 trim 后的问题调用一次 sidecar，并保持本次普通工具调用身份

#### Scenario: 非法参数不产生外部调用

- **WHEN** query 为空白、超过 2000 runes，或参数含 max_results 等未知字段
- **THEN** 工具返回参数错误且不调用 Responses，模型可在后续 round 修正

### Requirement: Responses 搜索 sidecar 请求与连接

工具 SHALL 通过共享 `ClientResolver` 按配置的 search model 解析协议、专属连接或普通用户 token/global key 规则，并调用 Responses 客户端的搜索能力。其他协议 SHALL 返回明确 capability error，不得改发 Chat Completions 或借用另一模型连接。

Sidecar 请求 SHALL 仅包含当前 query 与固定搜索指令，不携带主会话历史，不使用 previous_response_id；其 tools SHALL 为原生 `{"type":"web_search"}`，并发送 `store:false`、`include:["web_search_call.action.sources"]` 和 `max_output_tokens:4096`。请求 SHALL 发送 `max_tool_calls:1` 作为协议提示，但系统 SHALL NOT 把它视为当前网关的硬次数保证， SHALL 以实际返回的搜索调用数记账和展示。

#### Scenario: 搜索请求使用原生 Responses 能力

- **WHEN** 本地 web_search 接受一个合法 query
- **THEN** sidecar 实发 Responses 请求含原生 web_search、store:false、sources include 和 4096 输出预算，不含主会话消息或 previous_response_id

#### Scenario: 专属连接与用户 token 语义不变

- **WHEN** search model 配置完整专属连接，或未配置专属连接而用户持有 token
- **THEN** 前者只使用条目 URL/key，后者按现有规则使用全局 URL 与用户 token；两种情况的协议均为 Responses

#### Scenario: max_tool_calls 不被误报为硬限制

- **WHEN** 请求发送 max_tool_calls:1，而供应商实际返回两个 completed web_search_call
- **THEN** 本地结果 search_count 为 2，不截断为 1，也不宣称供应商遵守了上限

### Requirement: web_search 结果契约与来源整理

成功结果的 `result` SHALL 包含 `answer`、`searches` 和 `search_count`。`answer` SHALL 取 Responses 最后一个含非空 output_text 的 assistant message，不拼接此前的搜索前言。`searches` SHALL 按 web_search_call 的输出顺序保存每项实际 `query` 及该调用的 `sources`；只有 `action.type=search` 的 completed web_search_call SHALL 进入 `searches` 并计入 `search_count`；completed `open_page`/`find_in_page` 读取动作不要求 query，且不得增加计数。任一 web_search_call 非 completed 的错误语义保持不变，search_count 不受来源裁剪影响。当前 `action.queries` 数组 SHALL 过滤空白项后按原顺序以换行连接到 `query`，仅在无有效数组项时回退到旧 `action.query`；归一化后 query 为空的 completed search SHALL 返回错误。

Answer 超过 100 KiB 时 SHALL UTF-8 安全截断并以可见截断标记结束。所有 searches 合计 SHALL 最多保留 50 个来源；每个 search 内的 sources SHALL 按首次出现顺序去重。来源仅保留最长 4096 bytes 的绝对 http(s) URL，含 userinfo 或其他 scheme 的条目 SHALL 被排除且不得进入日志或结果。

成功 SHALL 至少要求一个 completed web_search_call 和非空最终 answer。已完成搜索可以返回空 sources，此时对应 entry 的 sources 为 `[]`，answer 仍可由模型说明未发现可靠结果。

#### Scenario: 最终答案不包含搜索前言

- **WHEN** Responses 先输出“我来搜索”message，再输出真正的最终 message
- **THEN** 本地 answer 只包含最后一个非空最终 message，不拼接前言

#### Scenario: 多次搜索保留各自 query 和来源

- **WHEN** Responses 完成两个 web_search_call，各自带不同 query 和 sources
- **THEN** 结果按原顺序含两个 searches entry，search_count 为 2，来源不与另一次查询混排

#### Scenario: 来源去重和总量裁剪

- **WHEN** 某 search 重复返回同一 URL，或全部搜索的可保留来源超过 50 条
- **THEN** 每个 search 内重复 URL 仅保留首次出现，总来源最多 50 条，search_count 仍反映实际搜索次数

#### Scenario: 不安全或无效来源被排除

- **WHEN** sources 包含带 userinfo 的 https URL、file scheme、相对 URL 或超过 4096 bytes 的 URL
- **THEN** 这些条目不进入结果或日志，其余合法来源保持原顺序

### Requirement: 搜索失败、超时与取消语义

模型未执行 web_search、任一 web_search_call 状态非 completed、Responses failed/incomplete、最终答案为空或来源处理后无法满足成功条件时，工具 SHALL 通过现有标准 envelope 返回错误，SHALL NOT 把供应商部分输出伪装成成功搜索。

工具 SHALL 支持现有 `tools.timeouts.web_search`；配置正值到期时 SHALL 取消供应商流并返回既有超时错误。Turn 取消、shutdown 或 hub 终止 SHALL 沿 context 取消 sidecar，不得在工具返回后继续写 raw 终态以外的模型输出。未配置工具超时时 SHALL 保持该通用能力的 opt-in 行为，并仍受既有 turn 总时长约束。

#### Scenario: 模型没有真正搜索

- **WHEN** Responses 正常完成但只有 message、没有 completed web_search_call
- **THEN** 本地工具返回错误，主模型不能把该答案当作已执行搜索的结果

#### Scenario: 搜索超时取消供应商调用

- **WHEN** tools.timeouts.web_search=90s 且 sidecar 在该期限内未完成
- **THEN** 工具按现有超时路径返回错误，Responses 流被取消，调用方取消优先级不被改变

#### Scenario: 搜索失败保留普通工具语义

- **WHEN** sidecar 返回 response.failed 或 web_search_call 非 completed
- **THEN** 工具产生错误 tool result，不新增 agent-specific 事件，不中止其他并行的独立工具调用

### Requirement: 搜索观测与 turn usage 边界

Responses sidecar SHALL 使用现有 raw capture 记录实发请求与终态，agent 标签为 `web_search`，并保留实际 search usage、模型和错误信息。捕获 SHALL NOT 包含 API key、Authorization header 或来源 URL 的 userinfo，SHALL NOT 新增 chunk 行。

本变更 SHALL NOT 修改 `done.usage`、`turn_usage` 或 registry tool 的 usage 聚合结构；sidecar token 用量只通过 raw capture 观测。运行文档 SHALL 明确该 exclusion，避免将主 turn usage 解释为包含搜索副驾成本。

#### Scenario: 搜索调用可在 raw capture 中关联

- **WHEN** 一次本地 web_search 成功或失败
- **THEN** raw capture 含共享 call_id/seq 的 Responses request 与 response/error 行，agent 为 web_search，usage 和实际搜索次数可供排查

#### Scenario: 主 turn usage 形状不变

- **WHEN** 一个 turn 调用 web_search 并完成
- **THEN** done.usage 与 turn_usage 不新增 sidecar 字段或改变既有聚合，搜索用量仍可在 raw capture 中查询

### Requirement: 搜索来源与 verified 引用隔离

`web_search` 的 sources SHALL 作为“搜索供应商返回的来源”呈现，SHALL NOT 自动进入当前 Run 的 `cite_sources` 来源台账，SHALL NOT 因 answer 中出现某个值就把任意来源 URL 标记为 verified。

最终回答需要现有 verified internet Markdown 时，Agent SHALL 先对所选来源执行当前轮 `webfetch`，再按既有网页来源契约调用 `cite_sources`。本变更 SHALL NOT 修改 cite_sources 的参数、失败预算、事件或持久化行为。

#### Scenario: 搜索 URL 不自动成为 verified 引用

- **WHEN** web_search 返回 answer 和多个 sources，但当前轮未执行 webfetch
- **THEN** cite_sources 不能仅凭这些搜索结果生成 verified internet 引用

#### Scenario: 通过 webfetch 建立网页证据

- **WHEN** 模型从 web_search 选择一个 URL，随后在当前轮成功 webfetch 并调用 cite_sources
- **THEN** 引用按既有 webfetch 最终 URL 和实际 body 校验，与搜索 sidecar 没有隐式共享状态
