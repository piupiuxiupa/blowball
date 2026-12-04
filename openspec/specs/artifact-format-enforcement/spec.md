# artifact-format-enforcement Specification

## Purpose

定义具体 `output_format` 下最终产物的格式校验、单次受控纠正、最终化时序及用量与持久化语义。

## Requirements

### Requirement: 具体格式的确定性产物检查

对具体 `output_format` 且即将成功完成的 root turn，系统 SHALL 在 artifact 快照和事件之前检查当前 turn 顶层 assistant 内容。候选提取 SHALL 复用 turn-artifacts 的 workspace 链接解析和常规非空文件规则，不得扫描 workspace 或用 mtime 归因。目标扩展名 SHALL 来自 OutputFormat.Extension() 并进行 case-insensitive exact match。

任一有效候选匹配目标扩展名时检查通过。只要文本声明了 workspace 链接，但有效候选均不匹配，或目标链接缺失、为空、symlink、不可读，系统 SHALL 直接判定不匹配。auto、待 clarification、取消、LLM 错误和其他异常终止 SHALL NOT 进入本检查。

#### Scenario: 目标文件有效时通过

- **WHEN** 请求 output_format=docx，当前 turn 顶层回复链接一个常规非空 reports/a.docx
- **THEN** 检查通过，不需要意图判定或纠正，随后沿用既有快照与 artifact 事件流程

#### Scenario: 已有其他格式时不匹配

- **WHEN** 请求 output_format=pdf，回复只链接有效的 reports/a.html
- **THEN** 系统直接判定缺少 .pdf，不调用 needs_artifact 分类

#### Scenario: 声明目标但文件无效时不匹配

- **WHEN** 请求 output_format=pptx，回复声明 blowball://workspace/reports/a.pptx，但目标缺失、为空或为 symlink
- **THEN** 系统直接判定不匹配，而不是把无效声明当作普通无产物问答

#### Scenario: auto 与普通问答保持原行为

- **WHEN** output_format 缺省或为 auto，或者 turn 以 clarification/取消/错误结束
- **THEN** 不执行格式强制、意图分类或纠正

### Requirement: 完全未声明链接时按需判定产物意图

当具体格式回复完全没有声明 workspace 链接时，系统 SHALL 每 turn 最多调用一次当前 turn 的 per-user LLMClient，以当前模型、无 tools、固定 128 completion tokens、30s timeout 和严格 JSON Schema 返回 `{needs_artifact:boolean}`。判定输入 SHALL 包含当前用户/live 请求、当前 turn root 输出以及 Document Output Strategy 的文档条件和反例；调用 SHALL NOT 向 SSE 发送 token/reasoning。

needs_artifact=true SHALL 进入不匹配纠正；false SHALL 将本轮视为普通非产物回复并成功完成。已有任何声明链接时 SHALL NOT 进行该辅助调用。

调用错误、超时、非法 JSON/schema 或 validator 未配置时，系统 SHALL fail-open 到既有完成路径，记录 WARN，并在顶层 `done.meta.artifact_validation_skipped=true`；其他完成路径 SHALL 省略该键。

#### Scenario: 普通问答无需文件

- **WHEN** 用户询问“2+2 等于多少”并选择 pdf，最终回复“4”且没有 workspace 链接，结构化判定返回 needs_artifact=false
- **THEN** turn 正常完成，不要求生成 PDF，也不进入纠正

#### Scenario: 文档任务完全漏交付

- **WHEN** 用户要求生成季度报告并选择 docx，最终只有正文且没有链接，判定返回 needs_artifact=true
- **THEN** 系统判定缺少 .docx 并进入一次纠正

#### Scenario: 意图判定不可用不拖垮主对话

- **WHEN** 无链接的具体格式 turn 在意图调用时超时或返回非法 JSON
- **THEN** 系统按变更前行为完成，记录 WARN，done.meta.artifact_validation_skipped 为 true，不进入自动纠正

### Requirement: 产物不匹配最多纠正一次

首次确认不匹配时，系统 SHALL 发出 `agent_error`，其 `meta.error_code=artifact_format_mismatch`、`meta.retry=true`，并携带期望扩展名和实际有效扩展名；该事件后 SHALL NOT 立即发送 agent_end。系统 SHALL 向 in-memory round 追加服务端控制的 synthetic user 纠正指令，要求生成并链接目标格式，然后继续 tool-enabled Confucius 循环。

每 turn SHALL 最多注入一次纠正指令。纠正不得重置 max_rounds、request/context budget、retry budget 或 cancellation；若没有剩余 tool-enabled round，系统 SHALL 直接终态失败而非突破上限。纠正后的复核 SHALL 复用已确定的产物需求，不得再次调用意图分类。

#### Scenario: 纠正后生成目标文件

- **WHEN** 首次回复只有 HTML 而用户选择 docx，纠正后的后续轮次生成并链接有效 report.docx
- **THEN** turn 可成功完成，只有一组最终 artifact 快照/事件在最终回复后产生

#### Scenario: 纠正后仍不匹配明确失败

- **WHEN** 唯一一次纠正后仍没有有效目标扩展名产物
- **THEN** 系统发出无 retry=true 的 artifact_format_mismatch agent_error和 agent_end，返回错误使 done.meta.usage.error 非空，不宣称格式交付成功

#### Scenario: round cap 不被纠正绕过

- **WHEN** 首次不匹配发生时已没有剩余 tool-enabled round
- **THEN** 系统直接按 artifact_format_mismatch 终态失败，不新增超出 max_rounds 的工具轮次

### Requirement: 最终快照和事件只在产物判定结束后执行

需要格式检查的 turn SHALL 在检查、必要纠正及最终判定全部结束后才调用一次 FinalizeTurn。中间不匹配回复 SHALL NOT 提前触发版本快照或 artifact 事件。成功、意图 false 和 fail-open 路径沿用现有最终化；最终 artifact_format_mismatch 失败时仍 SHALL 快照并宣布实际存在的有效产物，同时保留 done error，无有效产物则摘要为空。

校验与 FinalizeTurn SHALL 对同一当前 turn 顶层 assistant 内容使用共享候选解析/有效文件规则，不得出现一方扫描 workspace、另一方只读链接的分叉。

#### Scenario: 中间错误产物不提前快照

- **WHEN** 首次回复链接错误格式并进入纠正
- **THEN** 此时不上传版本、不写 file_versions、不发 artifact 事件；最终判定结束后才统一最终化

#### Scenario: 最终失败仍保留实际文件事实

- **WHEN** 纠正失败但当前 turn 最终内容仍链接一个有效 HTML 文件
- **THEN** 该 HTML 可按现有规则快照和发出 artifact 事件，done 同时携带 artifact_format_mismatch 错误

### Requirement: 辅助调用用量、流式历史与真实用户消息保持可追溯

意图调用和纠正产生的 token SHALL 折入 Confucius 与 turn total/by_agent，并进入现有 raw capture；意图分类 SHALL NOT 覆盖主对话的 LastRoundContextTokens。首次不匹配已流出的 token SHALL 保留，系统不得撤回或重写。

纠正前后的 assistant 内容、工具对和错误标记 SHALL 按现有 incremental/round-final 路径持久化；首次 retry mismatch SHALL 关闭其 round，并以 `messages.status=artifact_format_retry` 保留可恢复语义，避免与纠正工具占位共享 client_msg_id。synthetic 纠正指令 SHALL NOT 成为 MySQL 用户行，不得修改真实用户 content、标题或 memory 输入。

#### Scenario: 辅助判定计入成本但不污染上下文尺寸

- **WHEN** 一次 needs_artifact 调用产生 usage 后模型无需纠正并完成
- **THEN** usage.total/by_agent.Confucius 包含该调用，raw capture 可还原请求响应，context_tokens 仍以主对话最后实际轮次为准

#### Scenario: 已流出错误草稿成为历史事实

- **WHEN** 首次不匹配正文已经通过 token 事件发送，随后纠正成功
- **THEN** 历史保留首次正文、retry 错误标记和纠正后内容，不伪造单一未出错的回复，也不新增纠正用户消息
