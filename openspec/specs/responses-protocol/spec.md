# responses-protocol Specification

## Purpose

定义 OpenAI Responses 协议适配契约：内部请求与流式事件的双向归一化、无状态工具历史回放、终态与用量映射，以及与现有观测、超时、重试和生命周期能力的兼容。

## Requirements

### Requirement: Responses 请求转换

当实际模型解析为 `responses` 协议时，共享 LLM 调用 SHALL 通过 OpenAI Responses API 发起流式请求，并在 adapter 边界把内部请求转换为 Responses wire shape。首个 system/developer 提示 SHALL 映射为 `instructions`；user 文本与当前 turn 图片 SHALL 分别映射为 `input_text` 与 `input_image`；assistant 正文与工具调用 SHALL 保持原有顺序；内部逻辑输出配额 SHALL 映射为 `max_output_tokens`。

Chat Completions 的嵌套 function tool 定义 SHALL 转换为 Responses 平铺的 `type=function`、`name`、`description`、`parameters` 结构。源定义未声明 `strict` 时 SHALL 显式发送 `strict:false`，显式 `true` SHALL 保留，避免 Responses 缺省严格校验改变普通工具的可选字段契约。thinking 家族的解析 effort SHALL 映射为 Responses reasoning effort，非 thinking 家族 SHALL NOT 发送 reasoning 参数。已有结构化输出请求 SHALL 映射为 Responses `text.format`，映射失败 SHALL 显式报错且不得静默退化为自由文本。该 `StreamChat` 路径 SHALL 拒绝除 function 外的工具类型，不得把内部 Chat wire JSON 原样透传。

#### Scenario: 文本、图片和输出配额进入 Responses 请求

- **WHEN** Responses 模型收到带 system 提示、当前 turn 图片和逻辑输出配额的内部请求
- **THEN** 实发请求包含对应 instructions、input_text、input_image 和 max_output_tokens，且不发送 Chat Completions 的 max_tokens 或 max_completion_tokens

#### Scenario: 普通函数定义转换

- **WHEN** 内部 tools JSON 含 `{"type":"function","function":{"name":"webfetch",...}}`
- **THEN** Responses 实发 tools 中对应项为平铺的 function 定义，name 与 JSON Schema 内容保持不变

#### Scenario: 结构化输出不静默丢失

- **WHEN** Responses 调用携带既有 ResponseFormat JSON Schema
- **THEN** adapter 将其映射到 text.format；无法映射时调用失败且不发出缺失输出约束的请求

#### Scenario: 非 function 工具被明确拒绝

- **WHEN** 本变更的通用 StreamChat 请求含 `type=web_search` 或其他非 function 工具
- **THEN** adapter 在调用前返回明确错误，不透传该工具；后续搜索 sidecar 使用独立能力契约

### Requirement: Responses 流式事件归一化

Responses adapter SHALL 将 `response.output_text.delta` 依次交给正文回调，将 `response.reasoning_text.delta` 依次交给 reasoning 回调，并按 item 身份聚合 function-call 的名称、call_id 和参数分片。`response.refusal.delta` SHALL 使用同一正文通道，终态 refusal 内容 SHALL 按 item、output_index 与 content_index 去重，仅在此前未流式输出该内容项时补入，不得跳过同 item 的其他 content_index、重复输出或归一化为空成功回答。一个响应包含多个 output message 或 output item 时，正文 SHALL 按实际流式发射顺序累计，使回调、最终内部 Content 和既有持久化路径一致。

Function call 的 item `id` 与 `call_id` SHALL 保持各自语义；交给本地工具循环的调用标识 SHALL 是能由后续 function_call_output 配对的 call_id。参数只有在完成事件中形成完整 JSON 后才进入既有参数解析/分诊路径。

#### Scenario: 正文和 reasoning 分流

- **WHEN** Responses SSE 依次产生 reasoning_text.delta 与 output_text.delta
- **THEN** 两类内容分别进入现有 reasoning 与 token 回调，最终内部响应同时保留聚合值

#### Scenario: 函数参数跨多个 delta

- **WHEN** 一个 function_call 的 arguments 被拆成多个 response.function_call_arguments.delta，随后到达 done/output_item.done
- **THEN** 内部 ToolCall 只包含一份按序拼接的完整参数，名称和 call_id 与完成 item 一致

#### Scenario: 多个 output message 不丢失已流式正文

- **WHEN** Responses 在一个响应中先后产生两个 message output item
- **THEN** 两段正文按到达顺序进入回调并累计到内部 Content，不仅保留最后一段

### Requirement: Responses 无状态工具结果回放

Responses 调用 SHALL 从 Blowball 自有内部消息重建 input，SHALL NOT 要求 `previous_response_id` 或供应商侧 conversation 状态。历史中的 assistant 工具调用 SHALL 展开为 function_call items，后续内部 role=`tool` 消息 SHALL 转换为携带相同 call_id 的 function_call_output，正文作为字符串 output。

首版 SHALL NOT 根据内部 ReasoningContent 伪造原生 Responses reasoning item，也 SHALL NOT 为 encrypted reasoning 新增持久化。缺少原生 reasoning item 时的可回放性 SHALL 由目标网关契约验证确认；不支持该边界的供应商不得通过静默丢弃工具历史来伪装成功。

#### Scenario: 工具结果形成完整下一轮请求

- **WHEN** 上一轮 Responses 输出 function_call，本地工具执行后产生 role=tool 消息
- **THEN** 下一次请求包含原 function_call 与对应 function_call_output，call_id 一致且 output 等于实际工具结果

#### Scenario: 不依赖供应商 response 状态

- **WHEN** 进程重启后从 Blowball 持久化历史重建一个含工具对的 Responses 请求
- **THEN** 请求不引用 previous_response_id，仍能表达完整工具调用与结果

#### Scenario: 不伪造 reasoning 身份

- **WHEN** 历史仅保存内部 ReasoningContent 字符串
- **THEN** adapter 不编造 Responses reasoning item id、encrypted_content 或签名；目标网关不接受该简化历史时返回显式兼容性错误

### Requirement: Responses 终态和用量归一化

正常完成且含可派发 function calls 的 Responses SHALL 归一化为 `finish_reason=tool_calls`，正常完成且不含工具调用时为 `stop`。因 `max_output_tokens` 导致的 incomplete 响应 SHALL 归一化为 `length`，并保留已接收正文和工具分片供现有 length continuation 分诊；failed 响应与流错误 SHALL 走现有错误通道，不得作为正常 stop。

Responses usage SHALL 映射到现有 prompt/completion/total/reasoning token 字段，保持 turn 聚合方式不变。存在工具调用但终态为 length 时，仍由现有 `shouldDispatchToolCalls` 规则决定不得直接执行终态截断调用。

#### Scenario: 正常函数调用进入本地循环

- **WHEN** response.completed 的 output 含完整 function_call
- **THEN** 内部响应 finish_reason 为 tool_calls，现有 agent loop 可派发该调用

#### Scenario: 输出上限触发 length 语义

- **WHEN** Responses 终态为 incomplete 且原因是 max_output_tokens
- **THEN** 内部 finish_reason 为 length，已接收内容和 usage 不丢失

#### Scenario: 失败响应不是正常完成

- **WHEN** Responses 发出 response.failed 或流以协议错误终止
- **THEN** 调用返回错误，不把已接收的部分正文包装为 finish_reason=stop 的正常回答

### Requirement: Responses 保留共享观测与生命周期契约

Responses 调用 SHALL 沿用 `llm-raw-capture` 的请求/终态记录、`llm-stream-watchdog` 的帧间空闲超时、`per-model-connections` 的连接隔离和现有瞬态重试/取消语义。Raw request SHALL 是参数组装后的实际 Responses JSON，图片 base64 SHALL 在捕获前替换为既有结构化脱敏占位；不得记录 API key 或 Authorization header，也不得新增 chunk 行。

Watchdog SHALL 把每个接受的 Responses SSE frame 视为活动证据，包括 reasoning、工具、搜索无关的空 delta 和 usage frame；调用方取消 SHALL 优先于 watchdog。瞬态重试 SHALL 保持相同模型、协议、连接和逻辑请求，不得自动改发 Chat Completions。

#### Scenario: Responses 请求和终态进入 raw capture

- **WHEN** 一次 Responses 流式调用成功或失败
- **THEN** 现有 sink 收到共享 call_id/seq 的 request 与 response/error 行，request 为实发 Responses JSON且不含图片 base64 或凭据

#### Scenario: Responses 长生成不因总时长被 watchdog 误杀

- **WHEN** Responses 流持续产生 reasoning、正文或工具 frame，总时长超过 idle timeout 但帧间间隔均未超限
- **THEN** 调用继续；只有帧间间隔超限才产生既有 typed idle-timeout error

#### Scenario: 协议错误不跨协议重试

- **WHEN** Responses 请求因端点不支持或参数错误失败
- **THEN** 错误沿现有通道暴露，不自动切换到 Chat Completions、其他连接或默认模型
