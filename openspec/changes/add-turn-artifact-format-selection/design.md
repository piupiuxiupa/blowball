## Context

`POST /api/v1/sessions/{session_id}/messages` 当前只接收内容、模型/思考等级和附件。`turn.Executor` 已从原始 `content` 构造运行时用户消息，并将原始内容单独交给持久化、标题和记忆路径；排队消息通过 `run.QueueEntry` 保存完整请求快照，任何仅存在于 HTTP 请求或进程内存中的新选项都会在接续时丢失。

root `Confucius` 已为每个 turn 构造 cache-only `current_status` synthetic user 消息，包含固定时间和保守上下文余量，并通过独立 Redis 状态日志逐 byte 回放。现有协议把它放在真实当前用户消息之前，以 `before_client_msg_id` 锚定；`tool_budget` 则放在工具结果组之后。状态不进入 MySQL canonical history，但必须保持 active transcript append-only，才能维持 provider prefix cache。

已实现的格式选择把 `artifact_output_preference` 追加到真实用户的模型文本末尾。该位置不符合“界面选项与真实用户输入分离”的目标；本设计改为让真实用户消息在前、携带格式偏好的最新 `current_status` 在后，并同步调整回放锚点。

当前 `renderDocumentPrompt()` 同时决定“是否需要文档产物”和“使用什么格式”。产物链接、turn 末检测和版本存储按 workspace 链接与实际文件工作，officevers 和 OnlyOffice 已支持 PPTX，无需新增存储或预览管线。

## Goals / Non-Goals

**Goals:**

- 让用户按 turn 选择 `auto/html/docx/pptx/pdf/xlsx/md`，并允许后续消息使用不同选择；PPT 的 canonical API 值为 `pptx`。
- 保持“是否需要产物”的既有判断，格式选择本身不触发生成。
- 真实用户消息只保留既有 prefix、原文和当前 turn 图片；格式指令并入其后的最新 `current_status`，不进入 MySQL、Redis canonical history、标题、记忆或真实用户序号。
- 仅最新状态中的具体格式偏好生效；最新状态没有偏好块时明确回到 `auto`，不继承旧状态中的选择。
- 立即执行、Redis 降级执行、FIFO 接续和队列恢复使用同一份已解析选择。
- 调整 current-status 的 after-user 锚点，同时保持回放逐 byte、append-only、compaction 和预算估算契约。
- 缺省请求不再被提示词固定为 HTML。

**Non-Goals:**

- 不增加“强制每次回复都生成文件”的选项。
- 不实现后端确定性文档转换器、二进制格式校验、扩展名不符重试或格式生成保证。
- 不改变 artifact 链接、检测、版本、预览、下载和 Office 编辑契约。
- 不增加会话级默认格式、用户级偏好或数据库配置。
- 不扩展 scheduled-task API；其现有请求未提供该选项时等价于 `auto`。
- 不支持旧版 `.ppt`、`powerpoint` 别名，也不移动 `tool_budget` 的既有位置。

## Decisions

### D1: 使用封闭的请求枚举和扩展名映射

`output_format` 接受空值/缺省、`auto`、`html`、`docx`、`pptx`、`pdf`、`xlsx`、`md`。空值与 `auto` 表示自动选择；其余值分别映射到 `.html`、`.docx`、`.pptx`、`.pdf`、`.xlsx`、`.md`。UI 的“PowerPoint/PPT”标签使用 canonical API 值 `pptx`，“Excel”和“Markdown”继续使用 `xlsx` 与 `md`，不增加别名。

非法的非空值在消息 admission 阶段返回 400 `INVALID_OUTPUT_FORMAT`，先于队列写入、run 认领后的执行、附件 claim 和 LLM 调用。该校验与现有 model/effort 校验一样发生在入口。

备选方案是接受任意扩展名、`ppt` 或 `powerpoint` 别名，但这会扩大提示词、测试和前端兼容矩阵，并混淆现代 PPTX 与旧版二进制 PPT，因此不采用。

### D2: 真实用户消息之后渲染携带格式偏好的最新 current_status

`turn.Request`、HTTP 的 `turnRequest` 和适配层继续传递 canonical `output_format`，并将该语义值显式提供给 root `Confucius` 的 current-status 构造路径；不得从用户文本反解析。真实用户消息不再追加格式块，`CanonicalContent` 也不需要因为格式选择而设置。初始模型消息顺序为：

```text
既有 history ...

user（真实用户消息）
  LLMContextPrefix（如有）

  原始用户 content
  当前 turn 图片（如有）

user（cache-only，RuntimeStatus=current_status）
  <current_status>
    timestamp / context_usage / latest-status note
  </current_status>

  <artifact_output_preference>（仅具体格式）
    scope: current_turn
    format: <canonical-format>
    extension: <canonical-extension>
    apply_only_when_an_artifact_is_otherwise_needed: true
  </artifact_output_preference>
```

格式块与 `<current_status>` 位于同一条 synthetic user 消息，不新增第三条消息，也不把格式文本嵌入真实用户 `content`。`auto`/空值不渲染具体格式块；`tool_budget` 的位置和语义不变。

只有最新 `current_status` 中的具体偏好是当前有效值。旧状态及其格式块可以按原内容回放，但只表达对应历史 turn；最新状态没有格式块时就是 `auto`，即使前一份状态包含 `docx`、`pptx` 等选择。系统提示词和测试都必须明确这一优先级，避免 Redis 命中与 miss 产生不同的格式继承语义。

compaction 清理旧状态并重建最新 `current_status` 时，必须继续使用同一个 turn 的已解析选择，不能因 synthetic 状态被排除出 compaction 输入而丢失偏好。`newCurrentStatusForRequest` 的保守测量消息和 compaction 的状态开销预留均包含实际格式块，估算候选使用与最终请求相同的消息顺序。

未设置 live-overlay-applied 标记的压缩 hook 走 source-alignment 回退时，先按 `RuntimeStatus` 类型标记排除 mutable round 中的 synthetic 状态，再与 canonical retained tail 对齐；不能让 after-user 状态或尾部 tool_budget 把仍保留的当前用户误判为已被压缩并重复追加。

持久化继续消费原始 `content`，因此 MySQL、`msgs:{session_id}`、SSE 用户记录、标题、memory recall/capture 和 durable 历史重建只看到用户原文。格式块只进入 cache-only runtime-status 内容及实际 LLM 请求捕获。

### D3: current_status 使用 after-user canonical 锚点

`model.RuntimeStatus` 增加 `after_client_msg_id`。root 为当前 turn 写入 `current_status` 时，将该字段设为当前真实用户行的确定性 `client_msg_id`（`{trace_id}:0`），回放器在匹配的唯一真实 user 消息之后立即插入该状态。锚点校验继续检查目标确实是 canonical user 行、位置唯一、序号递增、状态恰好插入一次，且不得插入 assistant tool_calls 与结果之间。

`tool_budget` 继续使用 `after_tool_call_id`，其协议校验不变。新 `current_status` 不再生成 `before_client_msg_id`；升级前遗留的 before-user 状态条目被视为旧锚点格式，整份状态日志作废并 best-effort 清理，然后开启新缓存纪元。不得把 before-user 与 after-user 两种位置混合回放，也不为保留旧缓存而改写其内容或锚点。

该迁移只损失 cache-only 状态。混部时旧 agent 无法识别 after-user 条目，也应走既有的整份日志失效路径；无论哪一版本清理日志，都不得影响 MySQL canonical history 或使 turn 失败。

### D4: 队列快照保存语义值，而不是渲染后的提示词

`run.QueueEntry` 增加 `output_format,omitempty`，`queueEntryFromRequest` 写入，`turnRequestFromQueueEntry` 原样恢复到 start-ready 请求。队列中保存 `docx`、`pptx` 等语义值，格式块只在最新 `current_status` 构造时渲染，避免提示词文案变更导致新旧队列条目行为不一致。

旧条目缺少字段时零值等价 `auto`。队列等待期间不修改用户消息历史，也不把该合成指令写入队列展示内容。

### D5: 系统提示词保留生成门槛，替换固定格式规则

`renderDocumentPrompt()` 保留现有文档触发条件、文件写入、命名、质量、回复摘要和反例要求，仅调整 Format Selection Rules：

- 最新 `current_status` 带有具体格式偏好且本轮本来就需要产物时，主要最终产物使用该格式和扩展名，包括 `pptx -> .pptx`。
- 只有最新状态中的偏好有效；最新状态没有具体偏好时表示 `auto`，忽略旧状态中的格式块，结合用户自然语言要求、内容结构、数据形态和可用工具自主选择，不设固定默认格式，也不再禁止主动选择 Markdown。
- 具体 UI 选择与同一消息中的其他格式暗示冲突时，以经过校验的当前 turn UI 选择为准；`auto` 时尊重用户在内容中明确提出的格式。
- 格式偏好约束主要最终产物，不要求临时脚本、中间文件或辅助文件改用同一扩展名。
- 提示词要求生成真实的所选格式，不得仅修改扩展名；无法生成时应说明限制，不得静默换成另一种格式。

不把 `output_format` 加入静态 `RenderInput`：格式是当轮运行时偏好，由 root 最新 `current_status` 表达，SubAgent system prompt 构造保持不变。

### D6: 格式选择是提示约束，不新增确定性验证管线

现有 artifact 服务继续按最终回复中的 `blowball://workspace/...` 链接收集实际文件。初版通过提示词和真实文件生成指引提高遵循度，但不在 turn 末拒绝其他扩展名或自动重试。

备选方案是在 artifact finalization 中强制校验并转换，这需要理解主要产物、安装/管理多种转换依赖并定义失败恢复，明显超出本次“条件性偏好”的范围。

## Risks / Trade-offs

- [模型可能忽略格式或生成伪格式文件，尤其 PPTX 需要真实 OOXML 结构] → 在系统提示词和用户侧受控格式块中重复“真实格式/不得改扩展名/不得静默替换”的约束；初版明确非确定性，后续如需要再单独立项做产物验证。
- [旧状态中的具体偏好被模型误当成当前选择] → 明确只有最新状态生效、最新无块即 auto，并覆盖 Redis hit/miss、相邻 turn 和 compaction 测试；不改写旧状态。
- [移动 current_status 破坏回放位置或前缀] → 同步引入 after-user 锚点、协议校验和顺序测试，旧 before-user 日志直接开启新纪元。
- [混部或回滚时新旧 agent 互相清理状态日志] → 按既有 cache-only 降级路径 WARN 并继续 turn，尽快统一 agent 副本；durable 数据不受影响。
- [缺省请求的产物类型不再稳定为 HTML] → 在 OpenAPI 和变更说明中明确 `auto` 语义；需要固定格式的客户端必须显式传值。
- [新增状态指令增加少量上下文并可能影响模型判断] → 仅具体格式追加分组，块保持短小，并由现有完整请求预算和 compaction 机制覆盖。
- [把偏好用于所有文件会产生不合理辅助产物] → 规范限定主要最终产物，中间文件仍走 `tmp/` 和现有清理约定。

## Migration Plan

1. 先更新 runtime-status 锚点与回放、current-status 构造、prompt、turn/queue 传递与 HTTP 校验，再更新 OpenAPI 和前端；无数据库迁移。
2. 旧客户端不传字段即为 `auto`，旧队列条目按相同语义接续；`pptx` 对新旧队列 JSON 都是普通字符串，但只有新版本赋予其具体格式语义。
3. 升级后旧 before-user 状态日志在首次读取时失效并开启新缓存纪元。滚动混部和回滚期间，新旧版本可安全地使对方状态日志失效，但应尽快统一 agent 副本以恢复前缀缓存命中率。
4. 回滚到不支持 `pptx` 的版本可能拒绝新请求或丢失已入队条目的新格式偏好；回滚前协调 agent 版本和队列，不回写或迁移 durable 数据。

## Open Questions

无。已确认：格式选择只在“本轮确实需要生成产物”时生效；真实用户消息在前、最新 `current_status` 在后；只有最新状态中的偏好生效，最新无块即 auto；PPT 使用 `pptx -> .pptx`。
