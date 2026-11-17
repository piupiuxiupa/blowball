## Why

分服务配置禁止 API 携带 `agents` 后，API 的 `AnyOutputSchema` 永远为 false；Agent 启用 schema 时，API 会保存其运行时必然拒绝的非 none effort 定时任务。需要恢复保存与执行准入的一致性，而不是恢复统一配置或向 API 复制执行配置。

## What Changes

- 增加两份配置共享的 `openai.any_output_schema` 布尔标志，实际 schema 仍只属于 Agent。
- Agent 加载时验证标志与实际 schema 一致；API 通过标志恢复模型/effort 冲突校验。
- 补充本地/Nacos 解析、默认 effort 冲突、任务保存与执行准入一致性的回归。
- 更新服务模板与迁移说明：未启用 schema 的旧配置保持兼容；启用 schema 的部署同步补充两份标志。

## Capabilities

### Modified Capabilities
- `per-service-config`: 保留角色隔离并明确共享 schema 校验信息。

## Impact

影响 `pkg/config`、`pkg/modelselect`、服务配置模板及部署说明；不增加 HTTP 字段、gRPC 方法、数据库迁移、LLM 调用或配置来源监听。
