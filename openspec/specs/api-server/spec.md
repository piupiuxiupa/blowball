# api-server Specification

## Purpose

定义后端 HTTP API 服务能力，包括 Gin HTTP 服务、CORS 中间件、统一错误响应、API 路由注册、trace_id 请求上下文、结构化日志以及 graceful shutdown。

## Requirements

### Requirement: Gin HTTP server
系统 SHALL 使用 Gin 框架为当前角色启动 HTTP 服务，监听端口由角色决定：`api` 角色与 `all` 角色监听 `server.port`，`agent` 角色监听 `server.agent_port`。

#### Scenario: Server starts on configured port
- **WHEN** 服务以 `api` 或 `all` 角色启动，config.yaml 中 server.port 为 8080
- **THEN** HTTP 服务监听 0.0.0.0:8080

#### Scenario: Agent role starts on agent port
- **WHEN** 服务以 `agent` 角色启动，config.yaml 中 server.agent_port 为 8081
- **THEN** HTTP 服务监听 0.0.0.0:8081

### Requirement: CORS middleware
系统 SHALL 配置 CORS 中间件，允许前端跨域访问。

#### Scenario: CORS headers in response
- **WHEN** 前端发送 OPTIONS 预检请求
- **THEN** 响应包含 Access-Control-Allow-Origin、Access-Control-Allow-Methods、Access-Control-Allow-Headers

### Requirement: Unified error response
系统 SHALL 使用统一的错误响应格式。

#### Scenario: Error response format
- **WHEN** 任何接口返回错误
- **THEN** 响应 body 为 {"error": {"code": "ERROR_CODE", "message": "描述信息"}}

### Requirement: API routing
系统 SHALL 按当前角色注册对应的 API 路由组（角色与路由的对应关系见 `service-roles`）：`all` 角色注册下列全部路由，`api` 角色注册其中的 CRUD 子集，`agent` 角色仅注册流式消息端点与 MCP 工具列表。下列路由清单描述 `all` 角色注册的完整目录。

#### Scenario: Auth routes
- **WHEN** 服务以注册 auth 路由的角色（`api`、`all`）启动
- **THEN** 注册 POST /api/v1/auth/login（无需鉴权）

#### Scenario: Session routes
- **WHEN** 服务以 `api` 或 `all` 角色启动
- **THEN** 注册以下需要鉴权的路由：
  - GET /api/v1/sessions
  - POST /api/v1/sessions
  - GET /api/v1/sessions/:session_id
  - GET /api/v1/sessions/:session_id/messages

- **AND** 当且仅当角色为 `all` 时，额外注册 POST /api/v1/sessions/:session_id/messages（流式端点；`agent` 角色独立注册此路由）

#### Scenario: Workspace routes
- **WHEN** 服务以 `api` 或 `all` 角色启动
- **THEN** 注册以下需要鉴权的路由：
  - GET /api/v1/workspace/files
  - POST /api/v1/workspace/upload
  - GET /api/v1/workspace/files/*path
  - GET /api/v1/workspace/files/*path/content
  - GET /api/v1/workspace/search（工作区条目搜索；响应契约见 `workspace-api` 的 Search workspace entries 需求）

#### Scenario: Tool and skill routes
- **WHEN** 服务以 `api` 或 `all` 角色启动
- **THEN** 注册需要鉴权的 GET /api/v1/skills
- **AND** GET /api/v1/mcp/tools 由 `agent` 角色注册（`all` 角色亦注册）

### Requirement: Session creation route
系统 SHALL 暴露 POST /api/v1/sessions 路由，用于服务端生成并返回新的 session_id。

#### Scenario: Route is authenticated
- **WHEN** 服务启动
- **THEN** POST /api/v1/sessions 位于鉴权路由组内，未携带有效 token 时返回 401

### Requirement: Session messages route
系统 SHALL 暴露 GET /api/v1/sessions/:session_id/messages 路由，用于分页读取会话历史消息。

#### Scenario: Route is authenticated
- **WHEN** 服务启动
- **THEN** GET /api/v1/sessions/:session_id/messages 位于鉴权路由组内，未携带有效 token 时返回 401

### Requirement: Session detail route

系统 SHALL 暴露 GET /api/v1/sessions/:session_id 路由，用于读取单个会话的详情（响应契约见 `session-management` 的 Session detail 需求）。

#### Scenario: Route is authenticated

- **WHEN** 服务以 `api` 或 `all` 角色启动
- **THEN** GET /api/v1/sessions/:session_id 位于鉴权路由组内，未携带有效 token 时返回 401

#### Scenario: Route is not registered by the agent role

- **WHEN** 服务以 `agent` 角色启动
- **THEN** GET /api/v1/sessions/:session_id 不被注册，对该端点的请求返回 404

### Requirement: Session content search route

系统 SHALL 在 `api` 角色的 authenticated session 路由分区注册静态 `GET /api/v1/sessions/search`，由会话内容搜索 handler 处理并遵循统一 JWT 和错误响应。该静态路由 SHALL 与 `/sessions/:session_id` 明确区分，不得被当作值为 search 的 session detail。独立 `agent` 角色 SHALL NOT 注册该 CRUD 查询路由。

#### Scenario: API 分区注册搜索路由

- **WHEN** apiserver 启动并注册会话 CRUD 路由
- **THEN** GET /api/v1/sessions/search 位于 authenticated 路由组，未认证请求返回 401，认证请求进入 session-content-search handler

#### Scenario: Agent 分区不注册搜索路由

- **WHEN** 独立 agent 服务仅注册流式消息与工具路由
- **THEN** GET /api/v1/sessions/search 返回 404，不构造 SessionService 搜索依赖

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

### Requirement: Request context with trace_id
系统 SHALL 为每个 HTTP 请求生成唯一 trace_id，贯穿整个请求链路。

#### Scenario: Trace ID generated per request
- **WHEN** 任何 API 请求到达
- **THEN** 中间件生成 UUID v7 格式的 trace_id，写入 gin.Context，传递到 service、agent、store 各层

#### Scenario: Trace ID in logs
- **WHEN** 请求处理过程中记录日志
- **THEN** 日志包含 trace_id 字段，可按 trace_id 追踪完整请求链路

### Requirement: Structured logging
系统 SHALL 使用 zap 结构化日志，关键操作必须记录日志。日志编码格式由 `logging.format` 控制（默认 `json`，可选 `console`）；日志默认同时输出到控制台与文件（见“Log file persistence and rotation”）。

#### Scenario: Log format defaults to JSON
- **WHEN** 服务运行且未设置 `logging.format` 或将其设为 `json`
- **THEN** 日志使用 JSON 格式，包含 timestamp、level、trace_id、message 等字段

#### Scenario: Console format
- **WHEN** 配置 `logging.format: console`
- **THEN** 日志改用 console 编码格式输出，仍包含 timestamp、level、trace_id、message 等字段

#### Scenario: Key operation logging
- **WHEN** 以下操作发生时
- **THEN** 记录日志：用户登录、Agent 调用开始/结束、tool 调用、消息存储写入、错误发生

### Requirement: Graceful shutdown
系统 SHALL 支持 graceful shutdown，收到 SIGTERM/SIGINT 时优雅退出。

#### Scenario: Graceful shutdown on signal
- **WHEN** 服务收到 SIGTERM 或 SIGINT 信号
- **THEN** 系统停止接收新请求，等待进行中的请求完成（最长 10 秒），然后关闭数据库和 Redis 连接

### Requirement: Deletion routes
系统 SHALL 在鉴权路由组内注册会话删除与工作空间删除两条路由。

#### Scenario: Session delete route
- **WHEN** 服务启动
- **THEN** 注册需要鉴权的 `DELETE /api/v1/sessions/:session_id`

#### Scenario: Workspace delete route
- **WHEN** 服务启动
- **THEN** 注册需要鉴权的 `DELETE /api/v1/workspace/files/*path`

#### Scenario: Deletion routes require auth
- **WHEN** 未携带有效 token 访问任一删除路由
- **THEN** 返回 HTTP 401

### Requirement: Command-line interface

主服务 SHALL 以两个独立二进制提供 CLI：`blowball-api` 与 `blowball-agent`（角色钉死，无 `--role` flag，见 `service-roles`）。二者 SHALL 裸命令行运行——`-f/--config`（配置文件路径，默认 `config.yaml`）与 `-d/--data-dir`（运行时数据根目录，默认当前工作目录）为顶层 flag，无需 `serve` 子命令；对齐 `blowball-scheduler` 的裸跑先例。`blowball-api` SHALL 额外提供 `seed` 子命令（`--username`/`--password`/`--dry-run`）；两个二进制均 SHALL 支持 `version` 与 `help`。分发规则：首参为保留字（api 的 `seed`，两者的 `version`/`help`/`-h`）时走子命令，否则全部参数按 serve 路径的 flag 解析；未知裸词或未知 flag SHALL 以非零码退出且不启动服务。

#### Scenario: 裸运行启动 HTTP 服务
- **WHEN** 执行 `blowball-api -f api.yaml`（或 `blowball-agent -f agent.yaml`，可选附带 `-d`）
- **THEN** 系统按该服务的角色与配置启动 Gin HTTP 服务（含路由注册、graceful shutdown）

#### Scenario: seed 子命令创建用户
- **WHEN** 执行 `blowball-api seed --username alice`（可选附带 `--password`、`-f`、`-d` 等）
- **THEN** 系统以 api 配置创建 bcrypt 密码用户

#### Scenario: 指定配置文件路径
- **WHEN** 执行 `blowball-api -f /etc/blowball/api.yaml`
- **THEN** 系统从 `/etc/blowball/api.yaml` 加载配置并以 api 角色校验

#### Scenario: flag 默认值
- **WHEN** 未传入 `-f` 或 `-d`
- **THEN** 配置文件路径默认为当前工作目录下的 `config.yaml`，数据根目录默认为当前工作目录

#### Scenario: 未知子命令或未知标志以非零码退出
- **WHEN** 执行 `blowball-agent frobnicate`，或传入未定义的 flag
- **THEN** 系统打印用法并以非零状态码退出，不启动服务

#### Scenario: 传入 --role 被拒绝
- **WHEN** 执行 `blowball-api --role agent` 或 `blowball-agent --role all`
- **THEN** flag 解析失败，非零退出，不启动服务

### Requirement: Runtime data root
系统 SHALL 从 `-d/--data-dir` 指定的单一运行时根目录派生四类落盘位置：每用户数据 `{data-dir}/data`、日志文件 `{data-dir}/logs`、全局 skills `{data-dir}/skills`、操作员工具目录 `{data-dir}/tools`；若根目录或所需子目录不存在，则 SHALL 在启动时创建。`{data-dir}/tools` 用于存放操作者为沙箱内 `bash` 工具提供的 CLI 二进制（`python`/`pip_install` 专用执行器已移除），将在沙箱内以只读方式挂载到 `$HOME/.local/bin`。

#### Scenario: 默认根解析到当前工作目录
- **WHEN** 未指定 `-d`
- **THEN** 数据根为当前工作目录，四类路径分别解析为 `./data`、`./logs`、`./skills`、`./tools`（与历史布局一致，新增 `./logs` 与 `./tools`）

#### Scenario: 自定义根重新定位四类状态
- **WHEN** 以 `-d /var/lib/blowball` 运行任一主服务二进制
- **THEN** 每用户数据、日志、全局 skills、操作者工具分别写入 `/var/lib/blowball/data`、`/var/lib/blowball/logs`、`/var/lib/blowball/skills`、`/var/lib/blowball/tools`

#### Scenario: 自动创建缺失目录
- **WHEN** 指定的根目录或其子目录尚不存在
- **THEN** 系统在启动时创建这些目录（权限 0o755），包括 `{data-dir}/tools`

#### Scenario: 操作者工具目录始终被创建
- **WHEN** 服务启动且 `{data-dir}/tools` 尚不存在
- **THEN** 系统创建 `{data-dir}/tools`（即使其为空），以便 Landlock 规则与沙箱挂载始终可解析

### Requirement: Log file persistence and rotation
系统 SHALL 将结构化日志写入 `{data-dir}/logs/` 下的文件，并按 `logging.file` 配置（`max_size_mb`、`max_backups`、`max_age_days`、`compress`）经 lumberjack 进行轮转；输出目标由 `logging.output`（默认同时包含控制台与文件）控制。

#### Scenario: 日志写入文件
- **WHEN** 服务运行
- **THEN** 在 `{data-dir}/logs/` 下产生日志文件并持续写入结构化日志

#### Scenario: 控制台与文件双写
- **WHEN** `logging.output` 为默认值（同时包含控制台与文件）
- **THEN** 每条日志同时出现在控制台（stderr）与 `{data-dir}/logs/` 下的文件中

#### Scenario: 按大小轮转
- **WHEN** 日志文件大小超过 `logging.file.max_size_mb`
- **THEN** 触发轮转：当前文件被重命名（并在 `compress: true` 时压缩），新日志继续写入同名新文件

#### Scenario: 限制保留备份数
- **WHEN** 轮转后保留的备份文件数超过 `logging.file.max_backups`
- **THEN** 最旧的备份文件被删除

#### Scenario: 可禁用文件输出
- **WHEN** `logging.output` 仅包含控制台（不含文件）
- **THEN** 系统不创建或写入日志文件，仅向控制台输出

#### Scenario: 日志目录自动创建
- **WHEN** 启动时 `{data-dir}/logs/` 不存在
- **THEN** 系统在初始化日志器之前创建该目录

### Requirement: Workspace search route

系统 SHALL 暴露 GET /api/v1/workspace/search 路由，用于按名字搜索工作区文件与目录（响应契约见 `workspace-api` 的 Search workspace entries 需求）。该路由位于鉴权路由组内，在 `/workspace/{search,files}` 静态节点分叉注册（与 `upload` 同款），不经由 `GET /workspace/files/*path` catch-all 派发。

#### Scenario: Route is authenticated

- **WHEN** 服务以 `api` 或 `all` 角色启动
- **THEN** GET /api/v1/workspace/search 位于鉴权路由组内，未携带有效 token 时返回 401

#### Scenario: Route is not registered by the agent role

- **WHEN** 服务以 `agent` 角色启动
- **THEN** GET /api/v1/workspace/search 不被注册，对该端点的请求返回 404
