## 1. 请求参数与执行快照

- [x] 1.1 扩展 `sendMessageRequest` 的 `output_format` 为 `auto/html/docx/pptx/pdf/xlsx/md`，实现空值/auto 与六种具体格式的 canonical 校验和扩展名映射；用 handler 测试覆盖 PPTX 以及 `ppt`、`powerpoint` 等非法值在队列、附件 claim、run 执行和 LLM 调用前返回 `INVALID_OUTPUT_FORMAT`。
- [x] 1.2 在 HTTP `turnRequest`、`turn.Request` 与适配层传递 canonical 格式，补充立即执行路径测试，确认不同 turn 不继承上一份具体格式。
- [x] 1.3 在 `run.QueueEntry` 增加 `output_format,omitempty` 并完成入队/出队转换，测试格式经 pump/reconciler 快照恢复以及旧 JSON 条目缺省为 auto。
- [x] 1.4 将已解析格式显式传入 root `Confucius` 的 current-status 构造路径，并补充 `pptx` 经立即执行、FIFO pump 和 reconciler 快照恢复后不丢失的测试。

## 2. 真实用户消息、最新状态与提示词

- [x] 2.1 从真实用户模型消息中移除 `artifact_output_preference` 拼接；保持 prefix、原始 content、图片和 CanonicalContent 的既有语义，验证 MySQL/Redis canonical 用户行、标题和 memory recall/capture 仍只使用原始 content。
- [x] 2.2 将 `current_status` 移到真实当前用户消息之后，并在同一条 cache-only 用户消息的 `</current_status>` 后渲染具体格式块；auto 不追加，格式偏好不成为独立 synthetic 消息。
- [x] 2.3 实现“仅最新状态中的偏好生效，最新无块即 auto”：覆盖旧状态含 docx、下一 turn auto、相邻 turn 改选 pptx、Redis hit/miss 语义一致，以及 compaction 重建最新状态保留当轮选择的测试。
- [x] 2.4 将格式块纳入 `newCurrentStatusForRequest` 保守测量、完整请求预算和 compaction 状态开销预留，验证估算与最终请求采用相同消息顺序。
- [x] 2.5 修改 `renderDocumentPrompt()` 的 Format Selection Rules：加入 `pptx -> .pptx` 和最新状态优先级，保留生成门槛、真实格式要求、主要最终产物范围和其他文档质量规则，移除固定 HTML/Markdown 限制并更新 prompt 单元测试。

## 3. Runtime-status 回放与迁移

- [x] 3.1 为 `model.RuntimeStatus` 增加 `after_client_msg_id`，root 以 `{trace_id}:0` 写入 current-status 锚点，回放器在唯一真实 canonical user 行之后按原 Seq、原内容插入状态。
- [x] 3.2 扩展回放协议校验：after-user 与 after-tool 锚点互斥、角色/位置/序号有效且每项恰好插入一次；`tool_budget` 行为不变，active transcript 继续满足 append-only 和工具配对约束。
- [x] 3.3 将旧 `before_client_msg_id` current-status 日志视为旧格式并作废整份日志、best-effort 清理后开启新缓存纪元；覆盖升级、混部/回滚形状和清理失败不影响 durable history 或 turn 的测试。
- [x] 3.4 更新 current-status 后的 live overlay、terminal response、SubAgent snapshot 与 compaction 投影测试，确认 synthetic 状态仍被排除且当前真实用户图片可准确恢复。
- [x] 3.5 补充未标记 hook 的 preflight 与 after-tool 回退对齐回归：排除 source 状态，当前用户不重复，图片、runtime prefix、工具单元及最新格式偏好保持原语义。

## 4. 契约与回归验证

- [x] 4.1 更新 `api/openapi.yaml` 的 `SendMessageRequest`：加入 `pptx` 枚举和 `.pptx` 映射，保留缺省/auto、条件性生效、400 错误和按 turn 动态变更语义；同步前端契约并重新生成 API 类型。
- [x] 4.2 更新立即发送、排队接续、runtime-status 回放和 artifact 最终收集的集成回归，确认真实用户消息在前、最新状态在后，格式偏好不改变是否生成产物，也不改变 workspace 链接、artifact 检测、PPTX 版本记录和预览路径。
- [x] 4.3 运行 `pkg/model`、`pkg/agent`、`pkg/handler`、`pkg/turn`、`pkg/run`、`pkg/prompt` 及相关集成测试，随后运行适用的全量 Go 测试、go vet 和 OpenSpec 校验，确认无回归。
- [x] 4.4 同步 `CLAUDE.md`、`AGENTS.md` 和适用的主 specs 中关于格式枚举、current_status 顺序和回放锚点的说明。
