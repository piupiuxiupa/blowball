## 1. 模型目录与配置契约

- [x] 1.1 新增顺序 SQL migration，为 `model_catalog_entries` 增加空串默认的 `protocol` 列，并同步相关手写测试 schema、加载查询和 `docs/model-catalog.example.sql`。
- [x] 1.2 在 `modelcatalog.Entry` 与快照校验中保留协议覆盖状态，支持空值、`chat_completions`、`responses`，覆盖非法值、空白规范化、启动失败和 Redis/`/models` 形状不变测试。
- [x] 1.3 为 Agent 的 `OpenAIConfig` 增加 `protocol` 及默认 `chat_completions`，实现非法值和 API 角色误配拒绝，并更新 `services/agent/config.example.yaml` 与配置测试。

## 2. 协议感知的连接解析

- [x] 2.1 扩展 `ClientResolver`，为全部目录条目保存协议覆盖，并实现“条目协议 → 全局默认协议”的确定性解析。
- [x] 2.2 将客户端工厂扩展为按有效协议构造 Chat Completions 或 Responses 客户端，保持现有测试可替换工厂的 seam。
- [x] 2.3 添加共享连接、专属连接、用户 token、目录外 title model 与两种协议的组合测试，验证凭证优先级、URL/key 隔离及失败不跨协议/连接回退。

## 3. Responses 请求与历史转换

- [x] 3.1 新增基于现有 `openai-go/v3` Responses 服务的客户端实现，复用 API key、base URL 和 raw sink 配置。
- [x] 3.2 实现 system/instructions、user 文本、assistant 正文及内部消息顺序转换，拒绝无法表示或不支持的角色/工具类型而不静默丢内容。
- [x] 3.3 实现 Chat 嵌套 function tools 到 Responses 平铺定义的转换，以及 assistant tool calls 和 role=tool 到 function_call/function_call_output 的无状态回放测试。
- [x] 3.4 实现当前 turn 图片到 `input_image`、ResponseFormat 到 `text.format`、逻辑输出配额到 `max_output_tokens`、thinking effort 到 reasoning 参数的映射及错误测试。
- [x] 3.5 验证请求不使用 `previous_response_id`，且不根据内部 ReasoningContent 伪造原生 reasoning item；记录目标网关对简化回放的兼容边界。

## 4. Responses 流式聚合与终态

- [x] 4.1 处理 Responses SSE 的正文和 reasoning delta，支持多个 output message 按到达顺序回调并累计，保证回调与最终 Content 一致。
- [x] 4.2 按 item 聚合 function_call 的名称、call_id 和 arguments delta/done，覆盖多调用、空分片、参数截断及完整 JSON 分诊测试。
- [x] 4.3 处理 completed/incomplete/failed 和流错误，归一化 stop/tool_calls/length，并映射 prompt/completion/total/reasoning usage。
- [x] 4.4 添加终态边界测试：length+tool_calls 不直接派发、failed 不包装为正常 stop、部分正文和 usage 按现有规则保留。

## 5. 共享横切能力

- [x] 5.1 接入 Responses 实发请求与缝合终态的 raw capture，覆盖 Responses 图片 base64 脱敏、无凭据、无新 chunk 行及失败 error 行测试。
- [x] 5.2 让 Responses SSE 复用 stream idle watchdog、caller-cancel 优先、typed timeout 和现有瞬态错误分类，覆盖首帧、帧间、持续活跃和取消竞争测试。
- [x] 5.3 将 Responses 的 max_output_tokens 截断接入现有 length continuation，验证扩容实发值、内容累计、工具分诊、用量和 Chat 参数映射不变。
- [x] 5.4 保持现有上下文溢出识别、语义错误快速失败和重试预算语义，并补充 Responses 错误体测试。

## 6. 集成验证与文档

- [x] 6.1 在单元/集成 harness 中增加 Responses fake SSE 场景，覆盖根 Agent 与普通 function tool 的完整多轮闭环，以及历史重建后的工具结果回放。
- [x] 6.2 更新相关运行文档，说明模型协议字段、全局缺省、迁移顺序、全副本重启、回滚方法和不支持 encrypted reasoning 回放的边界。
- [x] 6.3 使用当前配置网关和 `deepseek-v4.1-flash-oai` 执行一次 opt-in Responses 主链路契约验证，覆盖流式正文/reasoning、普通函数调用及无状态 tool result 回放；不纳入默认测试套件。
- [x] 6.4 检查本变更没有引入 Anthropic、主循环原生 web_search、公开 `/models` 字段或供应商会话状态，并同步任何实现期规范偏差到 change artifacts。

## 7. 仓库门禁

- [x] 7.1 在全部实现与测试代码完成后执行 `gofmt`、`make test`、`make lint`、`openspec validate --all --strict --no-interactive` 和 `git diff --check`，记录实际结果及任何平台/真实服务限制。

## Verification Record

- `gofmt`: applied to all changed Go files; final `gofmt -l` returned no files.
- `make test`: passed with exit code 0 on the complete rerun, including race-enabled integration and patched Nacos dependency tests. The first run hit transient Nacos fixture port-pair allocation failures; those tests passed in the clean full rerun.
- `make lint`: passed.
- `openspec validate --all --strict --no-interactive`: 87 passed, 0 failed.
- `git diff --check`: passed.
- Task 6.3: passed against the configured gateway with `deepseek-v4.1-flash-oai` (2026-12-10), covering streaming content/reasoning, one ordinary function call, and stateless tool-result replay. The opt-in test uses explicit `OPENAI_BASE_URL`/`OPENAI_API_KEY` process values and remains skipped by default.
