## 1. 前置能力与配置

- [x] 1.1 确认 `add-responses-protocol` 已实现并通过其契约测试，目标 search model 可通过模型目录和 `ClientResolver` 解析为 Responses；若前置能力缺失则停止本 change。
- [x] 1.2 新增 `tools.web_search.enabled/model` 配置、默认值和严格校验，覆盖缺省关闭、启用缺 model、未知模型、非 Responses 有效协议及凭据不泄露测试。
- [x] 1.3 更新 `services/agent/config.example.yaml`，展示 search model、agents.tools 授权和 `tools.timeouts.web_search: 90s` 建议配置。

## 2. 搜索 sidecar 与连接解析

- [x] 2.1 在工具包定义窄 `SearchClient` 及规范化 SearchResponse 类型，在 `pkg/agent` 实现适配，避免工具包导入 agent 形成依赖环。
- [x] 2.2 扩展 `ClientResolver` 的搜索入口，复用实际模型的协议、专属连接、用户 token/global key 和禁止跨连接回退规则；非 Responses 返回明确 capability error。
- [x] 2.3 在 Responses 客户端实现独立 Search 调用，实发原生 web_search、store:false、sources include、max_output_tokens=4096、max_tool_calls=1，且不携带主会话或 previous_response_id。
- [x] 2.4 复用 Responses SSE transport 聚合搜索调用，选择最后一个非空 output_text message 作为 answer，并按 output 顺序收集每次 web_search_call 的 query、sources 和实际 search_count。

## 3. 本地 web_search 工具

- [x] 3.1 新增 `pkg/tool/websearch` 的 ToolSpec 注册与工具描述，schema 仅允许 query，服务端执行 trim、1–2000 runes 和未知字段校验，非法输入不发起外部请求。
- [x] 3.2 在 Agent 装配中按 enabled 注册工具并保持 agents.*.tools 授权语义，覆盖启用未授权、禁用后引用、Chat 主模型和 Responses 主模型测试。
- [x] 3.3 实现 `{answer,searches,search_count}` 结果，保持每次搜索的 query/sources 对应关系，并验证 search_count 不受来源裁剪或 max_tool_calls 提示影响。
- [x] 3.4 实现 answer 100 KiB UTF-8 安全截断与可见标记、每 search 来源去重、总来源 50 条上限、URL 4096 bytes 和绝对 http(s)/无 userinfo 校验。
- [x] 3.5 实现未实际搜索、非 completed 搜索、failed/incomplete、空最终答案等错误路径，全部使用现有标准工具 envelope，不伪造成功或中止其他独立工具。

## 4. 生命周期、观测与既有契约

- [x] 4.1 将 `tools.timeouts.web_search`、turn 取消和 shutdown 传播到 Responses sidecar，覆盖超时、首帧停滞、执行中取消和 goroutine 退出测试。
- [x] 4.2 以 agent=`web_search` 接入 Responses raw capture，验证实发请求、终态、usage、实际搜索次数及无 API key、Authorization、URL userinfo 或新 chunk 行。
- [x] 4.3 添加回归测试证明 `done.usage`、`turn_usage` 和 registry usage 聚合未改变，并在文档中明确 sidecar usage 仅通过 raw capture 观测。
- [x] 4.4 验证搜索 sources 不自动进入 cite_sources 台账；需要 verified internet 引用时，只有当前轮 webfetch 的实际网页内容能沿用既有引用路径。

## 5. 集成与真实网关验证

- [x] 5.1 在集成 harness 分别用 Chat Completions 主模型和 Responses 主模型完成“模型调用 web_search → fake Responses 搜索 → 普通 tool result → 最终回答”的闭环。
- [x] 5.2 验证工具对按现有消息/tool_calls 路径持久化和重建，无 Responses 原生 search item、新 SSE 事件或新 HTTP API 泄漏到主会话。
- [x] 5.3 更新相关运行文档，说明前置 change、配置/重启/回滚、结果边界、max_tool_calls 非硬限制、引用隔离和 turn usage exclusion。
- [x] 5.4 使用当前配置网关与 `deepseek-v4.1-flash-oai` 执行 opt-in 真实搜索，检查 answer、实际 query/sources、search_count、store:false 和 raw capture；记录 max_tool_calls 是否仍被忽略，不将其作为硬上限断言。
- [x] 5.5 检查实现未引入 Anthropic、独立搜索服务商、自动 verified 搜索引用或供应商会话状态，并同步任何实现期规范偏差到 change artifacts。

## 6. 仓库门禁

- [x] 6.1 在全部实现与测试代码完成后执行 `gofmt`、`make test`、`make lint`、`openspec validate --all --strict --no-interactive` 和 `git diff --check`，记录实际结果及任何平台/真实服务限制。

## Verification Record

- `gofmt`: applied to every changed Go file; final `gofmt -l` returned no files.
- Focused web-search unit and integration tests: passed for `pkg/tool/websearch`, `pkg/agent`, and both main protocols in `test/integration`.
- `make test`: final run passed with exit code 0, including race-enabled integration and patched Nacos dependency tests. The first run included failures in the new implementation/fixtures, which were fixed; two existing resolver/Responses cases that also failed only in that loaded run passed in isolation and in both subsequent full runs.
- `make lint`: passed with exit code 0.
- `openspec validate --all --strict --no-interactive`: 87 passed, 0 failed.
- `git diff --check`: passed.
- Platform: darwin. Linux-only executor/sandbox runtime coverage was not separately exercised.
- Task 5.4: passed against the explicitly supplied gateway with `deepseek-v4.1-flash-oai` (2026-12-10). `TestResponsesWebSearchGatewayContract` completed in 10.58s and verified answer, actual queries/sources, `search_count`, `store:false`, usage, and sanitized raw capture. It returned 2 completed web_search_call items with 19 retained sources and 3533 total tokens; the gateway ignored `max_tool_calls:1` (`max_tool_calls_ignored=true`), which is recorded only as an observation, not a hard-limit failure.
