## Why

普通交互 turn 当前只有轮数、流空闲和部分工具级限制，没有总运行时长上限。模型或工具持续推进时，turn 可以运行数小时；心跳还会不断续期 session 认领和 run key，因此这些 TTL 不能充当安全兜底。

## What Changes

- Agent 新增 `messages.max_turn_duration`，省略时默认 `2h`，显式非正值拒绝加载。
- 普通交互 turn 从正式 running 起计总运行时长；排队等待不计入。
- 超时后按系统自动取消处理：停止遵守 context 的执行、保存部分输出、释放 session，终态为 `cancelled`。
- 超时时发送并持久化现有 `agent_error` 事件，`meta.error_code=turn_timeout`，content 为友好提示；手动取消不产生该提示。
- 定时任务保持既有 `scheduler.max_run_duration` 与 `TASK_TIMEOUT` 语义，不使用交互 turn 的两小时默认值。

## Capabilities

### Modified Capabilities

- `turn-run-lifecycle`: 增加普通交互 turn 的总运行时长、超时通知与终局要求。
- `per-service-config`: 将 `messages.max_turn_duration` 归入 agent 独占配置并规定默认值和校验。

## Impact

- 修改配置解析、agent 装配、turn 执行上下文和终局处理。
- 更新 agent 配置示例与 `api/openapi.yaml` 的既有 `agent_error` 错误码说明。
- 不新增 HTTP 路由、SSE 事件类型、数据库表或迁移。
- 默认行为变为运行两小时后自动取消；已有 Nacos 配置可省略该字段，重启 agent 后生效。回滚到旧二进制前须移除该新配置 key。
