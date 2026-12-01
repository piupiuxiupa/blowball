## MODIFIED Requirements

### Requirement: 指定识图模型的 base64 内联调用

识图调用 SHALL 作为一次独立的 Chat Completion 请求发给 `tools.xizhi.view_image.model` 指定的识图模型：图片以 base64 data URL 编码为 user message 的 `image_url` content part，question 作为同消息的 text part。图像 SHALL NOT 进入主对话的请求、历史或持久化。`tools.xizhi.view_image.enabled` 为 true 时，`model` MUST 能解析到数据库模型目录启动快照中的条目，否则 Agent 启动 MUST 报错并拒绝就绪。`max_output_tokens`（默认 2048，零/负回退）SHALL 作为该请求的输出 token 上限。识图模型的 thinking 能力和目录元数据 SHALL 来自同一固定快照，运行中修改数据库不热更新。识图模型调用失败或超时 SHALL 作为普通工具错误返回，主对话流程 MUST NOT 因此中断。

#### Scenario: 识图模型收到图与问题

- **WHEN** 一次合法的 `xizhi_view_image` 调用执行
- **THEN** 系统向配置的识图模型发出一次请求，user message 由 question 文本 part 与 `image_url` base64 data URL part 组成
- **AND** 主模型收到的工具结果中不包含图像数据

#### Scenario: 识图模型不在模型目录

- **WHEN** 配置 `tools.xizhi.view_image.enabled: true` 且 `model` 不在数据库模型目录启动快照中
- **THEN** Agent 在模型快照加载后的启动校验阶段失败，服务拒绝就绪并报出明确错误

#### Scenario: 识图模型调用失败

- **WHEN** 识图模型请求返回错误或超时
- **THEN** 工具按错误 envelope（`{"status":1,"error":...}`）返回，当前 turn 继续执行
