## ADDED Requirements

### Requirement: Session content search route

系统 SHALL 在 `api` 角色的 authenticated session 路由分区注册静态 `GET /api/v1/sessions/search`，由会话内容搜索 handler 处理并遵循统一 JWT 和错误响应。该静态路由 SHALL 与 `/sessions/:session_id` 明确区分，不得被当作值为 search 的 session detail。独立 `agent` 角色 SHALL NOT 注册该 CRUD 查询路由。

#### Scenario: API 分区注册搜索路由

- **WHEN** apiserver 启动并注册会话 CRUD 路由
- **THEN** GET /api/v1/sessions/search 位于 authenticated 路由组，未认证请求返回 401，认证请求进入 session-content-search handler

#### Scenario: Agent 分区不注册搜索路由

- **WHEN** 独立 agent 服务仅注册流式消息与工具路由
- **THEN** GET /api/v1/sessions/search 返回 404，不构造 SessionService 搜索依赖
