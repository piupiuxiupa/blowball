## ADDED Requirements

### Requirement: Document Output Strategy 使用动态条件性格式选择

`RenderSystemPrompt` 渲染的 Document Output Strategy SHALL 保持独立的“是否需要文档产物”判断，并将格式选择定义为仅在该判断成立后应用的第二步。提示词 SHALL NOT 固定默认 HTML，也 SHALL NOT 限制 Markdown 只能由用户显式提出。

提示词 SHALL 指示：真实当前用户消息之后的最新 `current_status` 带有具体 `artifact_output_preference` 时，主要最终产物使用其格式和对应扩展名，包括 `pptx -> .pptx`。只有最新状态中的具体偏好有效；最新状态没有具体偏好时表示 `auto`，旧状态中的格式块不得继承为当前选择。自动模式下根据用户自然语言要求、内容结构、数据形态与可用工具自主选择。提示词 SHALL 保留普通问答、澄清、闲聊和简单计算不生成文档的反例，并明确格式偏好本身不是生成触发条件。

提示词 SHALL 要求生成真实目标格式，不得只修改文件扩展名；无法生成所选格式时应说明限制，不得静默替换格式。该格式规则 SHALL 与既有文件命名、工作空间写入、产物链接和质量要求并存。

#### Scenario: 最新状态中的具体格式偏好覆盖自动选择

- **WHEN** 系统提示词与最新 current_status 中携带 current-turn `docx` 或 `pptx` 偏好的文档任务共同生效
- **THEN** 提示词指示主要最终产物使用真实 `.docx` 或 `.pptx`
- **AND** 不再默认生成 `.html`

#### Scenario: 最新状态没有偏好时不继承旧格式

- **WHEN** 历史 current_status 含有 docx 偏好，但最新 current_status 没有具体格式块
- **THEN** 当前 turn 按 auto 处理，不继承 docx
- **AND** 提示词要求模型根据当前任务自主选择合适格式
- **AND** 不包含 DEFAULT to HTML 或 Markdown 仅限显式请求的固定规则

#### Scenario: 格式偏好不改变生成门槛

- **WHEN** 普通短问答的最新 current_status 携带 `pdf` 格式偏好
- **THEN** 提示词仍根据普通问答反例不要求生成文档
- **AND** pdf 偏好仅在原本需要产物时适用

#### Scenario: 不允许伪造目标格式

- **WHEN** 当前主要最终产物受到 `pptx`、`pdf` 或 `xlsx` 偏好约束
- **THEN** 系统提示词要求模型生成真实对应格式，而不是把 HTML、文本或其他文件仅重命名为目标扩展名
- **AND** 无法生成时要求明确说明而非静默交付另一种格式
