## Why

本地会话 `01a2649d-f64a-7867-8ea5-be1a77d81503` 证明当前流程会让模型主动分批调用，但单批原子校验使一个歧义或 label 错误拖垮整批；连续失败后，撤回指令又被模型理解为“最终回答不要引用”，导致第一轮已有 26 条成功结果却输出 0 条引用。产品要求始终完整输出数据，同时尽可能提高已验证引用的采用率。

## What Changes

- **BREAKING（模型工具结果契约）**：候选项改为逐条验证。顶层 JSON/schema 错误仍拒绝整批；单个候选的 Markdown、来源或内容错误进入按 1-based 输入位置标识的 `errors[]`，不再阻断其他候选返回 `citations[]`。
- 模型只修正并重试 `errors[]` 中的失败项，已成功项不重复提交。部分成功仍算含失败的引用 round，既有连续失败预算与撤回时机不变。
- Run 内保存并去重所有已成功规范 Markdown。撤回后仍须完整回答，适用的已验证 Markdown 必须复用；未验证值可以保留纯文本，但不得编造新链接。
- 自然结束时检测“正文中出现已成功验证的值、却仍使用纯文本”的明显漏采用情况，最多追加一次隐藏纠正指令和对应成功结果，让模型重新输出完整回答；不直接改写正文，不增加第二次纠正。
- 审查修复：可能纠正的轮次先缓冲 token/reasoning，gate 通过后才发布，避免首版与修订版在 SSE、MergeEvents 和持久化中粘连；artifact 格式硬约束优先于引用纠正，引用不得耗尽最后的格式纠正预算。
- Source Citations 和工具描述改为“尽可能覆盖所有输出用到的来源数字”，不再要求通过省略未验证数据实现表面的 100% 覆盖。

## Capabilities

### Modified Capabilities

- `result-provenance`: 从单批原子结果改为逐项结果，修订失败重试、撤回后完整输出、成功引用复用和一次最终采用纠正。

## Impact

- 主要修改 `pkg/agent/provenance.go`、`pkg/agent/confucius.go`、`pkg/prompt/source_citations.go` 及对应测试。
- 不修改 HTTP/gRPC、数据库、SSE 事件类型或前端链接 scheme；`cite_sources` 仍是 internal 非终态工具。
- 不做后端全局数字替换，不在最终 token 后直接改写回答，不增加额外 LLM 校验调用。真实模型覆盖效果仍需部署后验证。
