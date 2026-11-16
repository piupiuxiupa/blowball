## Context

`POST /api/v1/sessions/{session_id}/messages` 当前只接收内容、模型/思考等级和附件。`turn.Executor` 已从原始 `content` 构造运行时 `llmContent`，并将原始内容单独交给持久化、标题和记忆路径；这是附加界面选项而不污染 canonical user message 的现有边界。排队消息则通过 `run.QueueEntry` 保存完整请求快照，任何仅存在于 HTTP 请求或进程内存中的新选项都会在接续时丢失。

当前 `renderDocumentPrompt()` 同时决定“是否需要文档产物”和“使用什么格式”，其中格式被固定为默认 HTML、Markdown 仅限显式请求。产物链接、turn 末检测和版本存储已经支持 docx/xlsx/pdf 等文件，无需扩展。

## Goals / Non-Goals

**Goals:**

- 让用户按 turn 选择 `auto/html/docx/pdf/xlsx/md`，并允许后续消息使用不同选择。
- 保持“是否需要产物”的既有判断，格式选择本身不触发生成。
- 格式指令只影响当前 turn 的模型输入，不进入 MySQL、Redis canonical history、标题、记忆或真实用户序号。
- 立即执行、Redis 降级执行、FIFO 接续和队列恢复使用同一份已解析选择。
- 缺省请求不再被提示词固定为 HTML。

**Non-Goals:**

- 不增加“强制每次回复都生成文件”的选项。
- 不实现后端确定性文档转换器、二进制格式校验、扩展名不符重试或格式生成保证。
- 不改变 artifact 链接、检测、版本、预览、下载和 Office 编辑契约。
- 不增加会话级默认格式、用户级偏好或数据库配置。
- 不扩展 scheduled-task API；其现有请求未提供该选项时等价于 `auto`。

## Decisions

### D1: 使用封闭的请求枚举和扩展名映射

`output_format` 接受空值/缺省、`auto`、`html`、`docx`、`pdf`、`xlsx`、`md`。空值与 `auto` 表示自动选择；其余值分别映射到 `.html`、`.docx`、`.pdf`、`.xlsx`、`.md`。UI 的“Excel”和“Markdown”标签使用 canonical API 值 `xlsx` 与 `md`，不增加别名。

非法的非空值在消息 admission 阶段返回 400 `INVALID_OUTPUT_FORMAT`，先于队列写入、run 认领后的执行、附件 claim 和 LLM 调用。该校验与现有 model/effort 校验一样发生在入口。

备选方案是接受任意扩展名或 `excel/markdown` 别名，但这会扩大提示词、测试和前端兼容矩阵，且无法保证任意格式可由现有工具生成，因此不采用。

### D2: 在 Executor 的单一消息构造点附加运行时格式指令

在 `turn.Request`、HTTP 的 `turnRequest` 和二者适配层中传递 canonical `output_format`。`turn.Executor` 保留 `content := req.Content`，只在构造当前 `agent.Message` 时把服务端生成的格式块追加到 `llmContent` 末尾；存在 `LLMContextPrefix` 时顺序为：

```text
LLMContextPrefix

原始用户 content

<artifact_output_preference>
scope: current_turn
format: <canonical-format>
apply_only_when_an_artifact_is_otherwise_needed: true
</artifact_output_preference>
```

`auto`/空值不追加格式块，避免为所有请求增加固定 token 开销。格式块由受控枚举渲染，不接受客户端提供的原始指令文本。现有图片内联先处理 prefix/content，缺失图片的占位符附于原文之后，格式块始终在最终模型用户文本末尾渲染，避免长附件名占位符将格式块挤入 bounded replay 丢弃的中段；预算估算自然包含非空格式块。模型消息在带运行时指令时同时保留不序列化的 canonical content（含历史附件占位符），供既有 live-overlay compaction 按原始用户行精确对齐；保留或摘要当前用户消息时格式块不会丢失、重复追加或移动到工具结果之后。

持久化继续消费 `content`，因此 MySQL、`msgs:{session_id}`、SSE 用户记录、标题、memory recall/capture 和后续历史重建只看到用户原文。相比在 handler 预先拼接 content，这一方式不会污染 canonical history；相比新增 synthetic 消息，它不需要扩展 runtime-status 回放协议。

### D3: 队列快照保存语义值，而不是渲染后的提示词

`run.QueueEntry` 增加 `output_format,omitempty`，`queueEntryFromRequest` 写入，`turnRequestFromQueueEntry` 原样恢复到 start-ready 请求。队列中保存 `docx` 等语义值，格式块只在 Executor 渲染，避免提示词文案变更导致新旧队列条目行为不一致。

旧条目缺少字段时零值等价 `auto`。队列等待期间不修改用户消息历史，也不把该合成指令写入队列展示内容。

### D4: 系统提示词保留生成门槛，替换固定格式规则

`renderDocumentPrompt()` 保留现有文档触发条件、文件写入、命名、质量、回复摘要和反例要求，仅调整 Format Selection Rules：

- 当前消息带有具体格式偏好且本轮本来就需要产物时，主要最终产物使用该格式和扩展名。
- 缺省/`auto` 时，模型结合用户自然语言要求、内容结构、数据形态和可用工具自主选择，不设固定默认格式，也不再禁止主动选择 Markdown。
- 具体 UI 选择与同一消息中的其他格式暗示冲突时，以经过校验的当前 turn UI 选择为准；`auto` 时尊重用户在内容中明确提出的格式。
- 格式偏好约束主要最终产物，不要求临时脚本、中间文件或辅助文件改用同一扩展名。
- 提示词要求生成真实的所选格式，不得仅修改扩展名；无法生成时应说明限制，不得静默换成另一种格式。

不把 `output_format` 加入 `RenderInput`：格式是当轮用户级偏好，不是静态系统提示词属性，追加到当前用户消息即可保持 root/SubAgent system prompt 构造不变。

### D5: 格式选择是提示约束，不新增确定性验证管线

现有 artifact 服务继续按最终回复中的 `blowball://workspace/...` 链接收集实际文件。初版通过提示词和真实文件生成指引提高遵循度，但不在 turn 末拒绝其他扩展名或自动重试。

备选方案是在 artifact finalization 中强制校验并转换，这需要理解主要产物、安装/管理多种转换依赖并定义失败恢复，明显超出本次“条件性偏好”的范围。

## Risks / Trade-offs

- [模型可能忽略格式或生成伪格式文件] → 在系统提示词和用户侧受控格式块中重复“真实格式/不得改扩展名/不得静默替换”的约束；初版明确非确定性，后续如需要再单独立项做产物验证。
- [缺省请求的产物类型不再稳定为 HTML] → 在 OpenAPI 和变更说明中明确 `auto` 语义；需要固定格式的客户端必须显式传值。
- [混部或回滚时旧 agent 忽略新队列字段] → 滚动升级时尽快统一 agent 副本；回滚只丢失新格式偏好，不影响用户原文和队列兼容性。
- [追加指令增加少量上下文并可能影响模型判断] → 仅具体格式追加分组，块保持短小，并由现有完整请求预算和 compaction 机制覆盖。
- [把偏好用于所有文件会产生不合理辅助产物] → 规范限定主要最终产物，中间文件仍走 `tmp/` 和现有清理约定。

## Migration Plan

1. 先更新 prompt、turn/queue 传递与 HTTP 校验，再更新 OpenAPI 和前端；无数据库迁移。
2. 旧客户端不传字段即为 `auto`，旧队列条目按相同语义接续。
3. 回滚可直接恢复旧代码；新版本已入队消息仍能按旧结构反序列化，但格式偏好可能被忽略，不回写或迁移队列数据。

## Open Questions

无。已确认格式选择只在“本轮确实需要生成产物”时生效，不强制生成。
