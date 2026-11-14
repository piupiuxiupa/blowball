# Delta: service-roles

## REMOVED Requirements

### Requirement: Process role selection
**Reason**: 开发单体 `cmd/blowball`（`serve --role all|api|agent`）退役；角色不再由运行时选择，而是由所运行的二进制钉死（`blowball-api` / `blowball-agent`）。
**Migration**: 以 `blowball-api` 替代 `serve --role api`，以 `blowball-agent` 替代 `serve --role agent`；`--role all` 无替代物——分别运行两个服务（split-service-configs）。

## MODIFIED Requirements

### Requirement: Role-scoped route ownership

API SHALL 保留鉴权/普通会话 CRUD/消息历史/标题/工作空间/skills/模型等 CRUD，任务 HTTP 管理和运行历史改经 Scheduler RPC，新增任务会话/资源只读或管理接口。Agent SHALL 保留普通流式消息、turn 取消/事件恢复、MCP 工具列表，并提供任务 Run 显式取消；SHALL 不注册任务 CRUD/历史 HTTP。

#### Scenario: api 角色不注册流式消息端点
- **WHEN** 以 api 启动
- **THEN** 普通 POST /api/v1/sessions/:session_id/messages 返回 404

#### Scenario: api 角色不注册 turn 生命周期端点
- **WHEN** 以 api 启动
- **THEN** 普通 turn cancel/events 和任务 Run cancel 不注册，返回 404

#### Scenario: 模型列表由 api 角色提供
- **WHEN** api 在线
- **THEN** GET /api/v1/models 提供目录，agent 端口返回 404

#### Scenario: agent 角色不注册 CRUD 路由
- **WHEN** 以 agent 启动
- **THEN** 普通/任务会话列表历史、工作空间及模型 CRUD 均不注册

#### Scenario: turn 生命周期端点由 agent 角色提供
- **WHEN** 以 agent 启动
- **THEN** 现有普通 cancel/events 和任务 Run 显式取消可用

#### Scenario: MCP 工具列表由 agent 角色提供
- **WHEN** 以 agent 启动
- **THEN** GET /api/v1/mcp/tools 仍可用

#### Scenario: api 角色管理定时任务
- **WHEN** API 与 Scheduler 可用但 Agent 离线
- **THEN** 不需要执行的任务管理/历史功能可用，主服务不启动本地 Agent 或调度

#### Scenario: agent 角色不注册任务管理路由
- **WHEN** 请求 agent 的任务 CRUD/运行历史 HTTP
- **THEN** 返回 404；其 Agent 管理工具使用内部 RPC

### Requirement: Per-role HTTP listener

`blowball-api` SHALL 在 `server.port` 上启动 HTTP 服务；`blowball-agent` SHALL 在 `server.agent_port` 上启动 HTTP 服务。`server.port` SHALL 只出现在 api 服务的配置文件、`server.agent_port` SHALL 只出现在 agent 服务的配置文件（见 `per-service-config`）。每个服务的 HTTP 服务各自独立进行 graceful shutdown。

#### Scenario: api 角色监听 server.port
- **WHEN** 以 `api` 角色启动且 `server.port` 为 8080
- **THEN** HTTP 服务监听 0.0.0.0:8080

#### Scenario: agent 角色监听 server.agent_port
- **WHEN** 以 `agent` 角色启动且 `server.agent_port` 为 8081
- **THEN** HTTP 服务监听 0.0.0.0:8081

#### Scenario: agent 角色端口可独立配置
- **WHEN** `server.agent_port` 未在配置中指定
- **THEN** 系统使用默认 agent 端口（如 8081）或启动时报错提示必须显式配置，二选一由实现决定并在日志中说明

### Requirement: Role-aware log file

系统 SHALL 按角色命名 `{data-dir}/logs/` 下的日志文件：`blowball-api` 写入 `blowball-api.log`，`blowball-agent` 写入 `blowball-agent.log`，以避免两个进程的 lumberjack 实例争用同一文件。

#### Scenario: api 角色日志文件名
- **WHEN** 以 `api` 角色启动且 `logging.output` 包含文件
- **THEN** 在 `{data-dir}/logs/` 下产生并写入 `blowball-api.log`

#### Scenario: agent 角色日志文件名
- **WHEN** 以 `agent` 角色启动且 `logging.output` 包含文件
- **THEN** 在 `{data-dir}/logs/` 下产生并写入 `blowball-agent.log`

### Requirement: Scheduled task runtime ownership

Scheduler SHALL 独立承担后台调度与恢复；api/agent SHALL 均不启动该模块。Agent SHALL 通过内部执行 RPC 共用现行 turn/Run registry/Agent 处理任务，并持有执行凭证/时限；API SHALL 只提供非 LLM 内部及公共管理/历史能力，不构造 Agent 依赖。跨服务任务管理、启动授权和资源引用 SHALL 经内部 RPC。

#### Scenario: Agent role executes without an API process
- **WHEN** Agent 在线但所需 API 身份/资源校验不可用
- **THEN** 不能绕过校验启动新任务，不回退内嵌调度；已接受任务按可靠状态和既定时限处理

#### Scenario: API role remains lightweight
- **WHEN** 只有 API 与 Scheduler 在线
- **THEN** 管理/历史可用，不运行模型或加载 Agent

### Requirement: Role-scoped internal RPC listeners

API/Agent SHALL 按角色提供独立配置的内部 RPC 能力。内部监听 SHALL 不改变公共 HTTP 角色/端口，并遵循默认 mTLS 或显式 `plaintext_token` 模式的身份认证与原服务身份授权。主服务未启用内部 RPC 时，缺少 Scheduler endpoint SHALL NOT 阻止普通主服务启动；明确启用但配置不完整时 SHALL 拒绝 RPC 初始化，不能通过关闭认证或更换模式规避配置错误。配置完整后，Scheduler 暂时不可达 SHALL NOT 阻止普通主服务启动。旧启用内嵌调度配置 SHALL 给出明确迁移错误/指引，不能启动第二调度器。api 与 agent 各自的 `internal_rpc.listen` SHALL 独立配置（同机部署不得共用同一监听地址）。

#### Scenario: Scheduler is offline at main service startup
- **WHEN** Scheduler 暂时不可达
- **THEN** 普通主服务可启动；任务调用明确不可用，无本地 fallback

#### Scenario: Legacy embedded scheduling configuration remains
- **WHEN** 主服务仍配置旧 scheduled_tasks.enabled=true
- **THEN** 明确提示迁移且不启动内嵌实例，禁止静默双调度

#### Scenario: Disabled internal RPC preserves normal startup
- **WHEN** 主服务 `internal_rpc.enabled: false`，安全凭证或 Scheduler endpoint 未配置
- **THEN** 不创建内部监听或客户端，不校验未使用的安全凭证，普通聊天/HTTP 角色行为保持不变

#### Scenario: Explicitly enabled RPC needs complete configuration
- **WHEN** 主服务明确启用内部 RPC，但所选模式所需凭证或 endpoint 不完整
- **THEN** 配置/初始化明确失败，不跳过认证，不自动改用另一模式

### Requirement: Standalone role-pinned service binaries

系统 SHALL 提供两个独立服务二进制:`blowball-api`(固定 api 角色)与 `blowball-agent`(固定 agent 角色)。二者 SHALL 以裸命令行运行(对齐 `blowball-scheduler` 先例):`blowball-agent [-f config] [-d dir]` 直接启动服务,SHALL NOT 要求 `serve` 子命令;`blowball-api` 裸运行即启动服务,并 SHALL 保留 `seed` 子命令(用户管理是 api 职责)与 `version`/`help`。二者 SHALL 接受 `-f/--config` 与 `-d/--data-dir` flag,各自加载仅属于本服务的配置文件(见 `per-service-config`);SHALL NOT 提供 `--role` flag(传入 SHALL 非零退出)。

#### Scenario: blowball-api 独立启动
- **WHEN** 运行 blowball-api(合法 api 配置,不含任何 LLM 凭据)
- **THEN** 仅注册 API 路由分区并在 server.port 监听,不构造 orchestrator/OpenAI 客户端/tool registry

#### Scenario: blowball-agent 独立启动
- **WHEN** 运行 blowball-agent(合法配置)
- **THEN** 仅注册 Agent 路由分区并在 server.agent_port 监听,提供 scheduledruntime 内部 RPC 服务端

#### Scenario: 独立二进制拒绝 --role
- **WHEN** 运行 blowball-api --role agent 或 blowball-agent --role api
- **THEN** 非零退出,不启动服务

#### Scenario: api 二进制的 seed 子命令
- **WHEN** 运行 blowball-api seed --username alice
- **THEN** 以 api 配置创建 bcrypt 密码用户

#### Scenario: 裸运行无需子命令
- **WHEN** 运行 blowball-agent -f agent.yaml -d /var/lib/blowball
- **THEN** 直接启动 agent 服务,不要求 serve 子命令

### Requirement: Thin assembly entry reuse

两个服务二进制 SHALL 复用同一套服务装配包(`services/apiserver` 与 `services/agent` 的导出装配),SHALL NOT 各自维护 wiring 副本;角色差异 SHALL 只体现在装配入口选择,而非重复实现。

#### Scenario: 装配单一来源
- **WHEN** 检查 blowball-api 与 blowball-agent 的服务构造代码
- **THEN** 二者均调用 services/apiserver 与 services/agent 的导出装配包,无重复 wiring
