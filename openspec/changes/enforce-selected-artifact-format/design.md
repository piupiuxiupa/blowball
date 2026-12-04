## Context

具体 `output_format` 已通过 turn-scoped context 进入最新 `current_status`，但它目前只是提示词偏好。Confucius 在无 tool calls 的自然响应后直接返回；adapter 收到 done 时才以 `topLevelAssistantText(MergeEvents(events))` 调用 `artifact.Service.FinalizeTurn`，此时再纠正会导致错误产物已经快照和广播。

现有 artifact 归因只接受最终顶层 assistant 文本中的 `blowball://workspace` 链接，且 `snapshotOne` 已排除目录、symlink、缺失和空文件。设计必须复用这套归因，不扫描 workspace、不按 mtime 猜测文件归属。

## Goals / Non-Goals

**Goals:**

- 在具体格式且确实需要产物的 turn 中，保证最终候选至少含一个有效目标扩展名文件，否则进入一次受控纠正或明确失败。
- 保留普通问答、澄清和闲聊不生成文档的现有语义。
- 统一校验与最终化的文本来源、链接解析和有效文件规则。
- 将辅助调用纳入用量/日志，同时保持取消、round cap、上下文预算和持久化安全。

**Non-Goals:**

- 不把具体格式变成普通问答的强制文件生成开关；auto 完全不变。
- 不验证文件内容真实性、不转换格式、不保证 MD/HTML 等文本类型的语义质量。
- 不撤回已流出 token、不删除错误草稿、不增加无限自动重试。
- 不引入新的 SSE event type、配置项、数据库字段或外部服务。

## Decisions

### D1: 在 Confucius 最终返回前安装无副作用 validator

`pkg/artifact` 提取共享的候选检查逻辑：先从文本声明链接，再对每个链接做现有 path 校验与 `Lstat`，返回声明数、有效文件 path/size/mime/extension；该 Inspect 路径不上传、不写 file_versions、不发事件。FinalizeTurn 使用同一候选路径再做快照，避免两套解析。

`pkg/turn.Executor` 用当前 userID/workspaceRoot/artifact service 构造 turn-scoped validator，并通过 context 安装到 detached turn context。`pkg/agent` 只依赖函数类型，不反向依赖 turn。Confucius 在具体 output_format 且即将成功返回时调用；auto、待 clarification、错误和取消直接跳过。

Confucius 累积本 turn 每个 root assistant round 实际流出的 content，sub-agent 内容不计入。测试必须证明这段文本与 adapter 的 `topLevelAssistantText(MergeEvents(events))` 对同一事件流得到相同候选；最终化仍发生在 adapter 的 done 拦截点。

### D2: 使用三分支判定，只有完全未声明链接才调用意图模型

设期望扩展名为 `OutputFormat.Extension()`，扩展名比较使用 case-insensitive exact match：

1. 任一有效候选具有目标扩展名：通过，不做意图调用。
2. 文本声明了 workspace 链接，但所有有效候选都不是目标扩展名，或目标缺失、空、symlink、不可读：直接不匹配。模型已经表现出交付意图，无需分类。
3. 文本完全没有声明 workspace 链接：调用一次 `needs_artifact` 判定。true 则不匹配，false 则按普通问答成功结束。

这只证明“链接 + 常规非空文件 + 扩展名”，不把 `mime.TypeByExtension` 或 http sniff 当成内容真实性证明。

### D3: needs_artifact 是一次有界、结构化、非流式辅助调用

仅 D2 的分支 3 触发。复用 Confucius 的 per-user `LLMClient` 和当前 turn model，请求不含 tools，不发送 token/reasoning 到 hub，使用固定 128 completion tokens、30s timeout 和只含 boolean `needs_artifact` 的 JSON Schema response_format。输入包含当前用户/live 请求、当前 turn root 输出及 Document Output Strategy 的文档条件与反例；不新增历史读取。

严格解析响应和未知字段。每 turn 最多一次意图调用；纠正后的复核复用已知 required=true，不再次分类。辅助调用 usage 加入 Confucius 和 turn total，raw capture 照常记录，但不更新 `LastRoundContextTokens`——分类请求不是主对话的下一轮上下文大小。

调用错误、超时或 schema/JSON 非法时 fail-open 到原有完成路径，记录 WARN，并设置顶层 `done.meta.artifact_validation_skipped=true`。validator 未 wiring 也采用同一降级标志；正常完成或实际执行纠正时省略该键。

### D4: 一次纠正是一笔注入预算，不重置 round/cancel/budget

首次确认不匹配时，发 `agent_error`：`error_code=artifact_format_mismatch`、`meta.retry=true`，并附 expected extension 与观察到的有效扩展名；此非终态错误后不发 agent_end。随后向 in-memory round 追加一条服务端控制的 synthetic user 指令，列出期望格式、无效/缺失候选和“生成真实文件并以 workspace 链接交付”的要求，然后继续正常 tool-enabled 循环。

每 turn 最多注入一次该指令，但纠正可以包含正常文件工具调用及后续最终回复；不单独禁工具。所有新增模型轮次仍受原 max_rounds、request budget、compaction、retry budget 和 cancellation 约束，纠正标志不得重置它们。若首次不匹配时已无剩余 tool-enabled round，则直接终态失败，不突破 round cap。

纠正指令不修改真实用户 content，不写 MySQL 用户行，不进入标题/memory 输入；它会出现在 raw LLM capture 中，以保留实际请求事实。

### D5: 再次不匹配必须显式失败，快照只在最终判定后执行

纠正后仍不匹配时返回 `artifact_format_mismatch` 错误，发同码 agent_error（无 retry=true）和 agent_end；orchestrator 的 `done.meta.usage.error` 按现有错误路径携带失败。不得把“已生成其他格式”当作成功。

adapter 仅在 root Run 已结束后调用一次 FinalizeTurn，因此中间错误草稿不会提前快照/广播。最终失败时仍按现有规则快照并宣布实际存在的有效产物，同时保留 done error；没有有效产物则 artifact 摘要为空。这样用户能访问实际文件，又不会把格式契约失败隐藏掉。

### D6: 流式与持久化采用追加事实，不做回滚

首次不匹配的正文 token 可能已经发送，系统不撤回。`agent_error{retry=true}` 是前端显示“格式不符，正在纠正”的既有事件通道。错误草稿、工具调用和纠正后的回复均按既有 round-final/incremental 路径持久化；retry mismatch 会关闭首个持久化 round，避免错误标记与纠正工具占位共享 client_msg_id，其 error 行以既有 `messages.status=artifact_format_retry` 保留可恢复语义。synthetic 纠正指令不生成用户行。后续 turn 会看到实际 assistant 历史，但不需要重放隐藏纠正指令。

## Risks / Trade-offs

- [意图分类误判 false，文档任务仍可能无产物通过] → 使用原 Document Output Strategy 和当前输出做结构化判定，记录 raw capture；该辅助语义判断不被声称为绝对正确，真正的文件检查由代码完成。
- [普通问答在选择格式后增加 done 前延迟] → 只有完全无声明链接才调用，128 token 上限、无工具、不流式、不自动重试；失败立即降级。
- [错误草稿和纠正回复都出现在 UI/历史] → retry 元数据让前端标识中间失败；不隐藏或篡改已流出事实。
- [纠正恰好撞上 round/context cap] → 安全上限优先，直接 artifact_format_mismatch；不添加绕过 cap 的工具轮次。
- [Inspect 与 FinalizeTurn 之间文件被并发修改] → 最终化仍按现有 Lstat/读取规则重新检查，不用 Inspect 结果盲发事件；本变更不引入跨会话 workspace 文件锁。
- [校验文本与 artifact 最终文本分叉] → 用同一事件流做对比测试，覆盖工具前言、length continuation、round-cap wrap-up 和纠正后的多轮内容。

## Migration Plan

先发布识别 retry/terminal mismatch 与 skipped 元数据的前端，再发布 agent。请求/存储无迁移。回滚 agent 即恢复提示词-only 行为；已持久化的纠正轮次和 agent_error 仍是合法历史，无需清理。

## Open Questions

无。纠正预算固定一次、意图调用固定一次且 fail-open、格式真实性与自动转换明确不在范围内。
