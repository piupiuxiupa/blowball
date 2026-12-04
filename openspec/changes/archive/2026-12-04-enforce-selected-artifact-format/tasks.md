## 1. 无副作用检测与 turn wiring

- [x] 1.1 在 `pkg/artifact` 从 FinalizeTurn 提取共享 Inspect/候选检查，返回声明链接数、有效 path/size/mime/extension，复用 path 校验与 Lstat 常规非空文件规则；测试目录、symlink、缺失、空文件、路径穿越、大小写扩展名，并断言 Inspect 无上传、索引写入或事件。
- [x] 1.2 在 `pkg/agent` 定义轻量 validator/intent 上下文接口，在 `pkg/turn.Executor` 用当前 userID、workspaceRoot、artifact service 和 OutputFormat.Extension() 安装 turn-scoped 实现；测试 auto、validator nil 和 detached turn context 传播，避免 agent 反向依赖 turn。

## 2. Confucius 终轮判定与意图调用

- [x] 2.1 在 Confucius 收集当前 turn 各 root assistant round 的实际流出 content，排除子 Agent；用同一事件流对照 `topLevelAssistantText(MergeEvents(events))`，覆盖工具前言、并行工具、length continuation、wrap-up 和多轮纠正，确保校验与最终化候选一致。
- [x] 2.2 在自然成功返回/wrap-up 成功路径接入三分支判定：目标有效直接通过、有声明但错误/无效直接不匹配、完全无声明才进入意图判定；测试六种具体格式、auto、错误/取消，以及与 clarification 同树实施时 awaiting 终态跳过。
- [x] 2.3 实现每 turn 最多一次的 needs_artifact 结构化调用：复用 per-user client/current model，无 tools、128 completion tokens、严格 boolean JSON Schema、不向 hub 发 token；用 fake client 验证 true/false、输入中的 Document Output Strategy、未知字段/非法 JSON/错误/超时及仅调用一次。
- [x] 2.4 实现意图失败和 validator 未配置的 fail-open、WARN 与顶层 `done.meta.artifact_validation_skipped=true`；测试普通路径省略该键，并验证辅助 usage 进入 Confucius/total 与 raw capture但不覆盖 LastRoundContextTokens。

## 3. 单次纠正、终态错误与最终化

- [x] 3.1 实现首次不匹配的非终态 `agent_error{error_code:artifact_format_mismatch,retry:true}`、期望/实际扩展名元数据和服务端 synthetic user 纠正指令；测试指令后继续 tool-enabled 循环、一次注入预算、生成并链接目标后成功。
- [x] 3.2 实现纠正后仍不匹配及无剩余 tool-enabled round 的终态失败：同码 agent_error（无 retry）→ agent_end → done.meta.usage.error；测试 max_rounds、request budget、compaction、retry budget 和 cancellation 均不被重置或绕过。
- [x] 3.3 保证 adapter 只在最终判定后调用一次 FinalizeTurn；测试中间错误草稿无快照/file_versions/artifact 事件，成功与 fail-open 正常最终化，最终失败仍宣布实际有效产物且保留 done error。
- [x] 3.4 验证 incremental/round-final 持久化保留首次正文、retry 标记、工具对和纠正后回复，synthetic 纠正指令不产生 MySQL 用户行，真实用户 content、标题和 memory 输入保持不变。

## 4. 端到端契约与验证

- [x] 4.1 添加 turn 集成测试覆盖：auto 零变化、普通问答+具体格式意图 false、文档漏文件意图 true 后纠正、已有错误格式、无效目标链接、纠正失败、意图失败降级和取消/round-cap 路径。
- [x] 4.2 更新 `api/openapi.yaml` 中相关 SSE/done/error 元数据、`CLAUDE.md`/`AGENTS.md` 和本 change specs；在 `blowball-frontend` 同步契约并识别可恢复 retry 与终态 mismatch，展示正在纠正及最终失败而不撤回已有正文。
- [x] 4.3 运行 artifact/agent/turn/handler 相关单元与集成测试，再运行 `make test` 和 `make lint`；检查版本快照次数、usage/raw capture、历史重建和 scheduled turn 无回归。
