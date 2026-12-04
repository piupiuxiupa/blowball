## Why

`output_format` 目前只通过提示词约束模型，最终回复即使漏交付或交付其他格式也会正常完成。需要在保留“普通问答不因格式选项而生成文件”的前提下，用代码校验最终产物，并对确实需要产物的 turn 执行一次受控纠正。

## What Changes

- 对具体 `output_format` 的自然成功 turn，在 artifact 快照和事件之前复用现有 workspace 链接提取及有效文件规则，检查是否至少存在一个常规、非空且扩展名匹配的文件；`auto` 保持现状。
- 已有有效产物但缺少目标扩展名时直接判定不匹配；完全无产物时，使用当前 turn 模型进行一次低输出预算、无工具的结构化 `needs_artifact` 判定，仅当结果为 true 时打回纠正。
- 不匹配时追加服务端控制的纠正指令并保留工具能力，使模型生成并链接目标文件；每个 turn 最多纠正一次，不因纠正重置 round cap、取消或上下文预算保护。
- 纠正后仍不匹配时发出 `agent_error`（`artifact_format_mismatch`）并令 `done` 携带错误；首次纠正使用同一错误码的非终态 `agent_error` 且 `meta.retry=true`，不新增 SSE 事件类型。
- 意图判定失败时保留主对话可用性：按现有行为完成，记录 WARN 和 `done` 的 `artifact_validation_skipped` 元数据；判定与纠正的 token 均计入 usage 和 raw capture。
- clarification、取消、LLM 错误和其他非正常终止不执行产物兜底；已流出的 token 不撤回，纠正前后的历史均按现有规则持久化。
- 本变更只校验交付链接、文件有效性和扩展名，不声称验证 OOXML/PDF 等内容真实性，不执行自动格式转换。

## Capabilities

### New Capabilities

- `artifact-format-enforcement`: 定义条件性产物意图判定、确定性格式检查、单次纠正、流事件/错误、降级、usage 和快照排序契约。

### Modified Capabilities

- `turn-artifact-format-selection`: 保留条件性格式偏好，同时移除“不要求后端扩展名验证或自动重试”的旧禁令，增加选定格式下的校验与纠正语义。
- `turn-artifacts`: 对需要目标格式的 turn，将最终快照和 artifact 事件延后到校验/纠正结束，并规定最终失败的产物收尾行为。
- `agent-orchestration`: Confucius 的自然终止路径增加产物校验、按需意图调用和单次 tool-enabled 纠正分支，相关调用纳入既有用量归因。

## Impact

- 影响 `pkg/agent` 的 Confucius 终轮和辅助结构化调用、`pkg/artifact` 的无副作用检测接口、`pkg/turn` 的 turn-scoped validator wiring 与事件元数据。
- 校验与最终化必须共享同一当前 turn 顶层 assistant 内容及候选提取逻辑，避免校验集合和 artifact 事件集合分叉。
- 不修改消息请求中的 `output_format` 枚举，不新增配置项、数据库 migration、外部依赖或格式转换服务。
- 前端需识别可恢复的格式纠正信号、最终 `artifact_format_mismatch` 和验证降级元数据。
