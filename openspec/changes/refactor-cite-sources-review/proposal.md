## Why

现有 `cite_sources` 要求主模型先提交原子候选链接，并由后端逐字匹配来源；这无法验证换算、计算、释义和完整回答中的来源归属，也不能发现整篇回答里的漏引。需要把工具升级为完整草稿审核流程：独立审核模型先判断内容、数值、来源和覆盖，代码随后只校验引用格式与安全，通过的回答不再由主模型重述。

## What Changes

- **BREAKING（模型工具参数契约）**：`cite_sources` 从 1–20 条 `citations[]` 候选链接改为接收一份完整 Markdown 回答草稿；旧候选参数不再作为新调用契约保留。
- 开启逐 turn 溯源时，代码注入新的 Source Citations 提示词，要求主模型在回答涉及本轮 MCP/webfetch 内容时，逐项包装引用并提交完整草稿审核。
- 新增独立审核模型调用。审核输入为完整草稿和当前 Run 来源台账，审核数值与语义支持、换算/计算、来源真实性与归属、当前 Run 边界以及漏引/漏套格式，并返回逐项、可定位的结构化结果。审核思考等级可通过 `tools.cite_sources_review.reasoning_effort` 独立配置，缺省保持 `none`。
- **BREAKING（验证语义）**：工具代码不再执行数值比较、label 逐字包含、来源存在性、`tool_call_id` 消歧或台账匹配；这些内容由审核模型判断。代码只校验完整 Markdown 中的引用格式、`anchor_mcp`/http(s) 目标语法、编码和 URL 安全。
- 审核模型与代码格式校验按此顺序执行，两者均通过才接受草稿。审核或格式失败时返回具体原因，主模型修改完整草稿后重新提交。
- **BREAKING（终局行为）**：通过审核的完整草稿由后端直接作为最终回答发布，不再要求主模型重述，也不再仅做“已验证值漏采用”的一次纠正。
- **BREAKING（失败预算）**：每个 Run 最多审核五份草稿，包含第一次，按草稿计数且不因部分通过清零。第五次仍未通过时以 `format_only` 发布最新完整草稿，所有格式安全引用均保留，不再进行第六次全文生成。
- 审核模型超时、异常、结果不可解析或请求超出上下文时不得判定通过，直接以 `format_only` 发布；审核批准集合不再决定已有链接是否保留。默认不启用固定证据字节上限，按实际审核请求的 token 估算决定是否调用审核模型。

## Capabilities

### New Capabilities

无。

### Modified Capabilities

- `result-provenance`: 将原子候选、确定性原文包含证明、候选结果复用和非终态工具流程，改为完整草稿的 best-effort 模型审核、格式校验、token 上下文预算以及 `accepted`/`format_only` 直接发布语义。

## Impact

- 主要影响 `pkg/agent/provenance*.go`、`pkg/agent/confucius.go`、`pkg/prompt/source_citations.go` 及对应单元/集成测试。
- 需要为引用审核接入独立模型配置、超时、输出上限和结构化结果解析；可复用现有 LLMClient、模型目录与 webfetch 独立模型适配模式。
- 直接发布草稿会改变 agent 终局、token/reasoning 缓冲、事件释放和最终消息持久化路径；引用工具仍使用 internal 事件，不新增客户端事件类型。
- 不修改 HTTP 请求开关、数据库表、前端引用 scheme，也不让审核模型重新执行 MCP/webfetch 或发起网络请求。
- `improve-cite-sources-coverage` 已完成但尚未归档；本变更以其 delta 和当前代码为行为基线，归档/同步时需消除主 spec 中旧的原子校验、禁止额外 LLM 和非终态条款。
