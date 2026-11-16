## ADDED Requirements

### Requirement: Session context usage route

系统 SHALL 在 `api` 角色的 authenticated session 路由分区注册 `GET /api/v1/sessions/:session_id/context-usage`，使前端无需访问 agent 分区即可读取 durable 最近 turn 上下文快照。该端点 SHALL 遵循统一 JWT、统一错误响应和 session 归属校验，不得在仅提供流式消息能力的独立 `agent` 角色中重复注册 CRUD 查询端点。

#### Scenario: API 分区注册上下文查询

- **WHEN** apiserver 启动并注册会话 CRUD 路由
- **THEN** GET /api/v1/sessions/:session_id/context-usage 位于 authenticated 路由组
- **AND** 请求由会话上下文快照 handler 处理

#### Scenario: 未认证请求被拒绝

- **WHEN** 客户端未携带有效 JWT 请求该端点
- **THEN** 系统返回 HTTP 401
- **AND** 不查询会话或 usage 数据

#### Scenario: Agent 分区不新增 CRUD 路由

- **WHEN** 独立 agent 服务仅注册其流式消息与工具路由
- **THEN** 不因为 agent 生成 usage 元数据而在该服务新增会话上下文查询端点

