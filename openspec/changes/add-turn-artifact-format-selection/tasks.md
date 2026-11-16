## 1. 请求参数与执行快照

- [ ] 1.1 在 `sendMessageRequest` 增加 `output_format`，实现空值/auto 与五种具体格式的 canonical 校验和扩展名映射，并用 handler 测试验证合法值及 `INVALID_OUTPUT_FORMAT` 在队列、附件 claim、run 执行和 LLM 调用前拒绝。
- [ ] 1.2 在 HTTP `turnRequest`、`turn.Request` 与适配层传递 canonical 格式，补充立即执行路径测试，确认不同 turn 不继承上一份具体格式。
- [ ] 1.3 在 `run.QueueEntry` 增加 `output_format,omitempty` 并完成入队/出队转换，测试具体格式经 pump/reconciler 快照恢复以及旧 JSON 条目缺省为 auto。

## 2. 模型消息与提示词

- [ ] 2.1 在 `turn.Executor` 的当前用户消息构造点渲染受控 `artifact_output_preference` 块，覆盖 prefix/content/格式块顺序、auto 不追加、图片内容处理与请求预算包含格式块的测试。
- [ ] 2.2 验证原始 `content` 仍独立用于 MySQL/Redis 用户行、标题和 memory recall/capture，后续历史重建与 auto turn 不回放旧格式块。
- [ ] 2.3 修改 `renderDocumentPrompt()` 的 Format Selection Rules，保留既有生成门槛和其他文档质量规则，移除固定 HTML/Markdown 限制，并添加具体偏好、auto、普通问答、真实格式及辅助文件范围的 prompt 单元测试。

## 3. 契约与回归验证

- [ ] 3.1 更新 `api/openapi.yaml` 的 `SendMessageRequest`，记录枚举、缺省/auto、条件性生效、400 错误和按 turn 动态变更语义。
- [ ] 3.2 添加或更新立即发送、排队接续和 artifact 最终收集的集成回归，确认格式偏好不改变是否生成产物，也不改变现有 workspace 链接、artifact 检测和版本记录。
- [ ] 3.3 运行 `pkg/handler`、`pkg/turn`、`pkg/run`、`pkg/prompt` 及相关集成测试，随后运行适用的全量 Go 测试、go vet 和 OpenSpec 校验，确认无回归。

