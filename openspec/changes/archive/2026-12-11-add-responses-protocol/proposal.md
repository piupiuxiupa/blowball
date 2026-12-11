## Why

Blowball 当前所有模型调用都经过 Chat Completions，无法使用仅在 OpenAI Responses API 上提供的模型能力与服务端工具。需要先提供可配置、默认兼容现有部署的 Responses 主调用协议，为后续本地 `web_search` 工具的 Responses sidecar 提供统一连接、流式响应和观测基础。

## What Changes

- 为模型目录条目增加 `chat_completions` / `responses` 协议选择；未配置任何新字段时全部使用 `chat_completions`，存量模型无需修改行为。
- 为 Agent 的全局 OpenAI 配置增加默认协议，供不在可选模型目录中的 title model 等调用使用；目录条目的协议覆盖全局默认值。
- 扩展现有 `ClientResolver`，在保持模型专属连接、用户 token、禁止跨连接回退和凭证保密语义的同时，按实际模型协议构造对应客户端。
- 使用现有 `openai-go/v3` 的 Responses API 实现流式正文、reasoning、普通 function tools、工具结果回放、图片、结构化输出、用量和结束原因的内部归一化。
- 让 Responses 调用沿用现有 raw capture、stream idle watchdog、瞬态重试和 length continuation 契约。
-  Responses 的历史回放采用 Blowball 自有的无状态消息回放，不依赖 `previous_response_id`；本变更不承诺保存或回放 encrypted reasoning item。
- 本变更不接入 Anthropic，不实现 `web_search`，不新增模型管理或搜索相关 HTTP API，也不改变 `/models` 的公开响应结构。

## Capabilities

### New Capabilities

- `responses-protocol`: 定义 Responses 请求转换、SSE 事件归一化、普通函数工具闭环、无状态历史回放、协议专属参数映射，以及与现有 agent loop 的兼容边界。

### Modified Capabilities

- `database-backed-model-catalog`: 模型条目增加协议元数据及其校验、缺省、快照保密和重启生效规则。
- `per-service-config`: Agent 配置增加全局默认 LLM 协议及非法值拒绝规则。
- `per-model-connections`: 连接解析从单纯构造 Chat Completions 客户端扩展为按模型协议构造客户端，同时保持现有凭证优先级与隔离不变量。
- `llm-length-continuation`: 保持逻辑输出预算和续写语义不变，明确 Responses 的 `max_output_tokens` 映射及输出截断识别。

## Impact

- 主要影响 `pkg/agent` 的 LLM 客户端与 `ClientResolver`、`pkg/modelcatalog`、MySQL 模型目录加载、`pkg/config` 和 Agent 装配。
- 需要新增一个顺序 SQL migration，并同步 `docs/model-catalog.example.sql`、Agent 配置示例及相关运行文档。
- 继续使用现有 `github.com/openai/openai-go/v3`，无需新增 Responses SDK 依赖。
- 默认部署继续使用 Chat Completions；只有显式选择 `responses` 的模型走新协议。
- `add-web-search-tool` 将依赖本变更提供的协议路由与 Responses 客户端基础。
