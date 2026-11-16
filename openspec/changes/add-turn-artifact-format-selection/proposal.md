## Why

当前系统提示词在需要生成文档产物时默认 HTML，并限制 Markdown 仅在用户明确提出时使用，前端无法为单次对话请求指定期望的产物形式。需要让用户在 HTML、Word、PDF、Excel、Markdown 等格式之间按 turn 动态切换，同时不把格式选择变成“必须生成文件”的触发条件。

## What Changes

- 为 `POST /api/v1/sessions/{session_id}/messages` 增加可选 `output_format` 参数，支持 `auto`、`html`、`docx`、`pdf`、`xlsx`、`md`；缺省与 `auto` 等价，非法值返回 400。
- 将格式选择作为当前 turn 的运行时指令附加到模型可见的用户消息中，持久化用户原文、标题生成、记忆召回与记忆捕获继续使用未修改的 `content`。
- 修改 Document Output Strategy：是否生成产物仍由现有条件判断；只有确定需要产物时才应用格式偏好。指定格式时优先使用对应扩展名，未指定时根据内容自主选择，不再固定默认 HTML 或限制 Markdown。
- 将已解析的 `output_format` 纳入立即执行与排队执行的同一份 turn 快照，保证 FIFO 接续和进程恢复后仍按用户当轮选择执行；旧队列条目缺省为 `auto`。
- 保持现有产物链接、检测、版本快照和下载机制不变；本变更不增加确定性格式转换、产物扩展名验证或生成失败重试。

## Capabilities

### New Capabilities

- `turn-artifact-format-selection`: 定义按消息请求选择条件性产物格式、参数校验、运行时消息注入及跨执行路径保持选择的契约。

### Modified Capabilities

- `system-prompt-rendering`: Document Output Strategy 从固定 HTML/Markdown 规则改为“先判断是否需要产物，再按当轮偏好或自动选择格式”。
- `session-message-queue`: 队列条目的完整请求快照增加当轮 `output_format`，接续执行不得丢失该选择，旧条目保持兼容。

## Impact

- 影响 `api/openapi.yaml`、消息请求 DTO、`pkg/handler` 的立即/排队适配、`pkg/run` 队列快照、`pkg/turn` 请求与模型消息构造、`pkg/prompt` 文档输出提示词及相关测试。
- `SendMessageRequest` 与队列条目均为 additive JSON 字段，不要求数据库迁移。
- 缺省请求仍被接受，但产物格式从“默认 HTML”变为“自动选择”，属于有意的模型行为变化。
