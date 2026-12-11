## Context

Blowball 的 agent loop 通过 `pkg/agent.LLMClient` 消费内部 `LLMRequest` / `LLMResponse`，不直接依赖 SDK 类型；但当前唯一生产实现是 `OpenAIClient.StreamChat`，请求、消息、工具和流式分片均按 Chat Completions 转换。`ClientResolver` 已集中处理模型专属连接、用户 token、raw capture sink 和 stream idle timeout，模型目录则以 MySQL 为权威来源并在启动时形成固定快照。

Responses 与 Chat Completions 的主要差异是：输入由 message/content 和独立 output items 组成，普通函数工具采用平铺定义，函数结果使用 `function_call_output`，SSE 事件按 output item 和 content part 分型，输出配额为 `max_output_tokens`。当前 `openai-go/v3 v3.39.0` 已提供 Responses 非流式与流式客户端，无需新增 SDK。

针对当前已配置网关与 `deepseek-v4.1-flash-oai` 的探测已确认：Responses 流式正文/reasoning、普通 function call、参数 delta、`function_call_output` 无状态回放均可用；省略上一轮 reasoning item 的回放也已成功。该实测只作为当前网关的兼容性证据，不扩展为所有 Responses 供应商的通用保证。

## Goals / Non-Goals

**Goals:**

- 允许每个模型目录条目独立选择 `chat_completions` 或 `responses`，缺省保持 Chat Completions。
- 为不在目录中的 title model 等调用提供 Agent 级全局默认协议。
- 保持现有 `LLMClient`、agent 工具循环、模型/effort/配额解析和 SSE 对外事件契约不变。
- 在 Responses adapter 内完成请求转换、流式归一化、普通函数工具闭环和无状态历史回放。
- 复用连接解析、凭证隔离、raw capture、idle watchdog、瞬态重试和 length continuation。
- 为后续 `add-web-search-tool` 提供可复用的 Responses 客户端基础，但不提前暴露搜索工具。

**Non-Goals:**

- 不接入 Anthropic Messages 或其他协议。
- 不在主 agent loop 注入 Responses 原生 `web_search` 或其他服务端工具。
- 不使用 `previous_response_id` 代替 Blowball 自有历史，也不新增供应商会话状态。
- 不保存或回放 encrypted reasoning item，不承诺官方 OpenAI 所有 reasoning/store/ZDR 组合的完整兼容。
- 不改变 `/models` 响应、turn usage、消息表、工具事件或 SSE 对外 schema。
- 不实现本地 `web_search`；该功能由后续 change 承担。

## Decisions

### D1：协议是模型目录元数据，并提供 Agent 级缺省

`model_catalog_entries` 新增可空/空串的 `protocol` 字段，规范化后仅接受空值、`chat_completions` 与 `responses`；空值表示该条目没有协议覆盖。协议随启动快照进入进程内存，沿用目录的完整校验和重启生效语义。

Agent 的 `openai.protocol` 提供相同枚举的全局缺省，供目录外 title model 和未声明协议的目录条目使用；条目非空协议优先。为保持存量部署兼容，全局缺省是 `chat_completions`，因此未配置任何新字段时全部模型行为不变。协议是运维元数据，不进入 `/models`，也不改变 Redis 公开目录快照形状。

替代方案是只做全局开关，但它无法在同一部署中混用 Chat 与 Responses 模型；只做条目配置则无法表达目录外 title model 的协议，因此采用两级解析。

### D2：保留 `LLMClient`，在 `pkg/agent` 增加 Responses adapter

新增 `ResponsesClient` 实现现有 `LLMClient.StreamChat`，复用 openai-go 的 `Responses.NewStreaming`。现有 `OpenAIClient` 保持 Chat Completions 实现，主 agent、sub-agent、title、compaction、vision 和 digest 不需要认识 Responses SDK 类型。

首版不把 LLM 类型迁移到新 `pkg/llm` 包：现有类型和测试都集中在 `pkg/agent`，迁移会扩大无关 blast radius。若后续增加更多协议，再单独评估包边界。

### D3：Resolver 分离“协议查找”与“连接覆盖”

Resolver 为所有目录条目保存协议，而不仅仅为具有专属 `base_url/api_key` 的条目保存连接。解析一次调用时：

1. 按实际 `LLMRequest.Model` 找条目协议；未命中条目则使用全局默认协议。
2. 命中完整专属连接时，仅覆盖 URL/key，并按条目协议构造客户端，不读取用户 token。
3. 未命中专属连接时，保持现有全局 URL + 用户 token/global key 规则，再按解析出的协议构造客户端。
4. 构造、认证或调用失败只在同一模型、协议和连接上走现有错误/重试通道，不切换协议或连接。

这样可覆盖“Responses 模型使用全局共享连接”的情况，也不会让协议选择绕过现有凭证隔离。

### D4：在 adapter 边界转换请求，不让内部消息变成 Responses 类型

请求转换规则如下：

- 首个 system/developer 提示映射为 Responses `instructions`；其余输入保持原有顺序。若未来出现多条 system/developer，adapter 必须显式保持其内容与顺序，不能静默丢弃。
- user 文本映射为 `input_text`，当前 turn 图片映射为 base64 `input_image`；raw capture 仍使用结构化图片脱敏占位。
- assistant 正文映射为 assistant output message；其 `ToolCalls` 依次展开为 `function_call` items。
- 内部 role=`tool` 消息映射为 `function_call_output`，`ToolCallID` 对应上一轮的 `call_id`，正文作为字符串 output。
- Chat 形态的 `{"type":"function","function":{...}}` 工具定义转换为 Responses 平铺的 `{"type":"function","name":...,"description":...,"parameters":...}`；源定义未声明 `strict` 时显式发送 `strict:false`，仅保留显式 `true` 的严格模式，避免 Responses 缺省严格校验改变普通工具的可选字段契约；本变更的 `StreamChat` 不接受其他工具类型。
- `MaxCompletionTokens` 映射为 `max_output_tokens`；thinking 家族的 effort 映射为 Responses `reasoning.effort`，非 thinking 家族不发送 reasoning 参数。
- 现有 `ResponseFormat` JSON Schema 映射为 Responses `text.format`；映射失败按现有参数错误路径返回，不静默降级为自由文本。

不采用“把内部 JSON 原样发给 Responses”的方式，因为两套工具和消息形状不同，隐式透传会产生难以诊断的网关错误。

### D5：按 Responses SSE 事件聚合并归一化为现有响应语义

Adapter 至少处理：

- `response.output_text.delta` → `onToken` 并按到达顺序累计正文；
- `response.reasoning_text.delta` → `onReasoning` 并累计 reasoning；
- `response.function_call_arguments.delta/done` 与 function-call `response.output_item.added/done` → 按 item id 聚合调用名称、`call_id` 和完整 arguments；
- `response.completed` → 聚合 output、usage 与终态；
- `response.incomplete` / `response.failed` / 流错误 → 现有错误或 length 语义。

多个 output message 的正文按实际流式发射顺序累计，使回调、持久化和最终 `LLMResponse.Content` 一致。存在可派发 function calls 且响应正常完成时归一化为 `tool_calls`；无工具调用时为 `stop`。因 `max_output_tokens` 截断时归一化为 `length`，由现有 continuation helper 决定是否续写。Usage 映射到现有 prompt/completion/total/reasoning 字段。

### D6：无状态回放，不伪造原生 reasoning item

每次调用都从 Blowball 的内部消息重建 Responses input，不使用 `previous_response_id`。普通工具闭环只要求 assistant function-call items 与对应 `function_call_output` 配对。

现有 `ReasoningContent` 仍用于流式展示和既有持久化，但首版不把它伪造成带原生 id/encrypted content 的 Responses reasoning item，也不为回放新增数据库字段。当前网关已实测省略 reasoning item 的工具结果回放可用；其他供应商若要求完整原生 reasoning 回放，应显式视为本变更之外的兼容增强。

### D7：共享观测、取消与重试横切契约

Responses 请求在参数组装完成后写入现有 raw capture request 行，终态写入缝合 response/error 行；不得记录 API key 或 Authorization header，也不得产生新的 chunk 行。

Idle watchdog 按 Responses SSE frame 重置同一 `openai.stream_idle_timeout` 计时器，覆盖首帧和中间帧；caller cancellation 优先。错误分类继续区分瞬态错误、上下文溢出和语义/参数错误，length continuation 与 retry 均重发同一逻辑请求。Responses 的 `max_output_tokens` 使用现有逻辑预算及每次扩容值，raw request 可据此验证预算序列。

### D8：以协议契约测试保护现有行为

为 Responses adapter 使用 fake SSE server 覆盖文本、reasoning、函数参数分片、多工具调用、工具结果回放、图片脱敏、结构化输出、usage、length、failed/incomplete、idle timeout、取消和 raw capture。Resolver 测试覆盖共享/专属连接与两种协议的笛卡尔组合。

现有 Chat Completions 测试必须在未配置协议时不变。另保留当前真实网关的 opt-in 契约验证步骤，不把真实供应商调用纳入默认测试套件。

## Risks / Trade-offs

- [供应商对 Responses 的事件或参数支持存在差异] → 使用 fake SSE 做规范契约测试，并对目标网关执行 opt-in 实测；失败显式暴露，不自动回退 Chat Completions。
- [省略原生 reasoning 回放并不适用于所有模型/组织策略] → 将其写成明确兼容边界；当前目标网关已实测，后续再增加 encrypted/raw item 持久化。
- [Responses 一个响应可包含多个 message 和 output items] → 按流式顺序处理，避免只取最后一条导致回调与最终正文不一致。
- [结构化输出和图片字段映射可能与第三方网关不完全兼容] → adapter 内集中转换并增加请求级测试，禁止静默忽略原请求能力。
- [模型协议配置错误会把请求发往不支持的端点] → 启动校验枚举，错误包含模型和协议但不泄露 URL/key；不在运行时静默切换协议。
- [新增目录列涉及多副本快照一致性] → 沿用现有启动读取和全量重启规则，不引入热更新。

## Migration Plan

1. 新增顺序 migration，为 `model_catalog_entries` 增加空串默认的 `protocol` 列；同步示例 SQL 和测试 schema。
2. 发布代码后，未修改配置/目录的部署仍全部使用 Chat Completions。
3. 需要 Responses 时，为目标条目设置 `protocol='responses'`；目录外 title model 如需 Responses，再在 Agent 配置设置全局 `openai.protocol`。
4. 按模型目录既有规则重启全部 API/Agent 副本，使同一代际目录生效。
5. 回滚时先把受影响条目恢复为 `chat_completions` 并重启，再回滚代码。新增列可保留，回滚代码仍按旧行为运行；只有确认不再使用后才单独删除列。

## Open Questions

无阻塞问题。官方 OpenAI encrypted reasoning 回放、其他 Responses 供应商兼容性和原生服务端搜索均作为后续独立增强，不阻塞本变更。
