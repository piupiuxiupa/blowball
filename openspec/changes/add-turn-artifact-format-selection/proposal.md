## Why

当前系统提示词在需要生成文档产物时默认 HTML，并限制 Markdown 仅在用户明确提出时使用，前端无法为单次对话请求指定期望的产物形式。需要让用户在 HTML、Word、PowerPoint、PDF、Excel、Markdown 等格式之间按 turn 动态切换，同时不把格式选择变成“必须生成文件”的触发条件。

现有实现把格式块直接追加到模型可见的真实用户 `content` 末尾，没有复用 cache-only `current_status`。本变更同时修正这一定位：真实用户消息保持独立，`current_status` 与当轮格式偏好合并为其后的 synthetic user 消息，避免界面选项混入真实用户输入。

## What Changes

- 为 `POST /api/v1/sessions/{session_id}/messages` 增加可选 `output_format` 参数，支持 `auto`、`html`、`docx`、`pptx`、`pdf`、`xlsx`、`md`；缺省与 `auto` 等价，非法值返回 400。UI 的 PPT 选择使用 canonical 值 `pptx`，目标扩展名为 `.pptx`。
- 真实用户消息只承载既有 prefix、原始 `content` 和当前 turn 图片；其后的 cache-only `current_status` 用户消息同时承载时间/上下文状态与服务端渲染的当轮格式块，不新增独立的格式 synthetic 消息。
- 仅最新 `current_status` 中的具体格式偏好生效；最新状态没有格式块即为 `auto`。旧状态及其格式块可逐 byte 回放，但不得继承为当前选择。
- 将 `current_status` 的 canonical 回放锚点从真实用户消息之前改为之后（`after_client_msg_id`），保持 active transcript append-only 和 provider prefix-cache 稳定；旧 before-user 状态日志失效并开启新缓存纪元。
- 持久化用户原文、标题生成、记忆召回与记忆捕获继续使用未修改的 `content`。compaction 重建最新状态时保留当轮格式选择，完整请求估算覆盖格式块。
- 修改 Document Output Strategy：是否生成产物仍由现有条件判断；只有确定需要产物时才应用最新状态中的格式偏好。指定格式时优先使用对应扩展名，未指定时根据内容自主选择，不再固定默认 HTML 或限制 Markdown。
- 将已解析的 `output_format` 纳入立即执行与排队执行的同一份 turn 快照，保证 FIFO 接续和进程恢复后仍按用户当轮选择执行；旧队列条目缺省为 `auto`。
- 保持现有产物链接、检测、版本快照、预览和下载机制不变；本变更不增加确定性格式转换、产物扩展名验证或生成失败重试，也不增加旧版 `.ppt` 或 `powerpoint` 别名。

## Capabilities

### New Capabilities

- `turn-artifact-format-selection`: 定义按消息请求选择条件性产物格式、参数校验、最新状态中的运行时指令及跨执行路径保持选择的契约。

### Modified Capabilities

- `agent-runtime-status`: `current_status` 移到真实当前用户消息之后，使用 after-user canonical 锚点回放；旧 before-user 缓存开启新纪元，compaction 和 live overlay 遵循新顺序。
- `system-prompt-rendering`: Document Output Strategy 从固定 HTML/Markdown 规则改为“先判断是否需要产物，再按最新状态中的当轮偏好或自动选择格式”，并加入 PPTX 映射。
- `session-message-queue`: 队列条目的完整请求快照增加当轮 `output_format`，接续执行不得丢失该选择，旧条目保持兼容。

## Impact

- 影响 `api/openapi.yaml`、消息请求 DTO、`pkg/handler` 的立即/排队适配、`pkg/run` 队列快照、`pkg/turn` 请求传递、`pkg/agent` 的 current-status 构造、`pkg/model`/`pkg/turn` 的状态锚点与回放、`pkg/prompt` 文档输出提示词及相关测试。
- `SendMessageRequest` 与队列条目均为 additive JSON 字段，不要求数据库迁移；runtime-status Redis 条目增加 after-user 锚点，旧 before-user 条目按缓存失效处理。
- 缺省请求仍被接受，但产物格式从“默认 HTML”变为“自动选择”，属于有意的模型行为变化。
- 混部或回滚时，新旧 agent 可能使对方的状态日志失效并开启新缓存纪元；这会损失缓存前缀，不得影响 durable history 或 turn 成败。回滚到不支持 `pptx` 的版本可能拒绝新请求或丢失该偏好，需协调版本和队列。
