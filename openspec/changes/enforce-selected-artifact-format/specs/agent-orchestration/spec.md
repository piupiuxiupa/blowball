## ADDED Requirements

### Requirement: Selected-artifact final-round correction

Confucius SHALL 在自然成功返回前执行 `artifact-format-enforcement` 定义的 turn-scoped 检查。需要纠正时，root loop SHALL 把服务端纠正指令加入当前 round 并继续既有 tool-enabled 循环，而不是发 done；纠正后仍不匹配 SHALL 通过现有错误返回路径产生 agent_end 和 done.meta.usage.error。该分支 SHALL 复用正常 usage 累积、上下文预算、取消和 round-cap 保护，不得另建无限重试循环。

#### Scenario: 自然终止前先通过产物门禁

- **WHEN** Confucius 收到无 tool_calls 的最终响应且当前 turn 选择了具体 output_format
- **THEN** 在返回最终内容前先执行产物检查；需要产物但目标缺失时进入一次纠正而非立即自然终止

#### Scenario: 纠正使用正常轮次与用量归因

- **WHEN** 产物纠正触发文件工具和后续最终回复
- **THEN** 这些调用按 Confucius 正常 round 处理并累积 usage，max_rounds、compaction、retry 和 cancel 行为保持有效

#### Scenario: 辅助意图调用不改变主对话上下文测量

- **WHEN** Confucius 为无链接回复调用 needs_artifact
- **THEN** 该调用计入 Confucius/turn usage 和 raw capture，但不作为 LastRoundContextTokens 的主对话最终轮次
