## Why

Blowball 目前只有抓取已知 URL 的 `webfetch`，缺少面向自然语言问题的互联网搜索入口。基于 `add-responses-protocol` 提供的 Responses 能力，可以把供应商原生搜索封装成普通本地工具，使 Chat Completions 与 Responses 主模型都能通过同一工具循环搜索，而无需把服务端工具状态扩散到主会话。

## What Changes

- 新增可配置的本地 `web_search` function tool，Agent 通过现有 `agents.*.tools` 授权并像其他本地工具一样调用。
- 工具接受单个非空 `query`，内部使用专用 search model 发起 Responses 搜索；主模型协议与 search model 协议解耦。
- 复用 `ClientResolver` 的模型专属连接、用户 token、raw capture 和取消语义；search model 必须解析为 Responses，错误配置在启动时失败。
- Responses 搜索请求使用 `store:false` 并显式请求 sources；`max_tool_calls` 仅作为协议提示，不作为当前网关的硬次数保证。
- 工具返回最终搜索答案、每次实际搜索的 query 与来源 URL、以及实际搜索次数；对输入、答案、URL 和总来源数设置明确边界。
- 搜索使用独立 sidecar 调用，不将 Responses 原生 search items 注入主会话，也不依赖 `previous_response_id`。
- 本变更不接入 Anthropic，不自动把搜索来源接入 `cite_sources` 的 `verified` 引用，不改变 `done.usage` / `turn_usage` 聚合；sidecar 用量继续由 raw capture 记录。
- 不新增 HTTP API，不改变现有 `webfetch` 行为。

## Capabilities

### New Capabilities

- `web-search`: 定义本地 `web_search` 工具的配置、授权、输入输出、Responses sidecar、来源整理、结果边界、错误/取消和观测语义。

### Modified Capabilities

无。现有模型目录、工具循环、引用和 turn usage 契约均保持不变；本变更通过新增能力复用它们。

## Impact

- 依赖 `add-responses-protocol` 的模型协议路由与 Responses 客户端；应先完成并验证该 change。
- 主要新增 `pkg/tool/websearch` 与 `pkg/agent` 的搜索适配代码，修改 Agent 配置、启动校验和 `services/agent` 装配。
- 复用现有 `openai-go/v3`，无需新增第三方搜索服务或 SDK 依赖。
- 更新 Agent 配置示例、相关运行文档和 opt-in 真实网关验证；无需新增数据库 migration 或 HTTP contract 变更。
