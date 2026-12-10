## Why

前端需要在打开或切换会话时恢复该会话上次使用的模型、思考等级和产物类型选择，并随会话详情一起展示上下文用量。但这三个值是按请求（per-turn）参数：解析后的模型只留在 `turn_usage.model`，思考等级和产物类型没有任何持久化落脚点，前端选择目前是全局或组件内的临时状态，刷新即丢失。上下文用量虽已持久化，却要另一个端点单独读取。需要在会话行上记录最近启动 turn 的原始请求选择，并由单会话详情一并返回。

## What Changes

- `sessions` 新增三个可空列 `last_model`、`last_reasoning_effort`、`last_output_format`，记录会话最近一次启动的 turn 的原始请求选择（`NULL` 表示该参数未指定）；`sessions_deleted` 同步镜像这三列。
- 交互 turn 启动时写入镜像：HTTP 快路径、队列 pump 和无互斥降级路径共用的 `handler.startTurn` 是唯一写入点。写入尽力而为，失败只记 WARN，不影响 turn。
- 镜像是只读的展示状态：turn 管线不读取它。省略 `model` / `reasoning_effort` / `output_format` 的请求继续按部署默认解析，不从会话继承。
- `GET /api/v1/sessions/{session_id}` 响应新增顶层 `model`、`reasoning_effort`、`output_format`，以及内嵌的 `context_usage`。
- 上下文快照不在 `sessions` 上另存副本：详情内的 `context_usage` 与 `GET /api/v1/sessions/{session_id}/context-usage` 读取同一最新 `turn_usage` 行、返回同一快照形状；独立端点保持不变。
- 会话列表 `GET /api/v1/sessions`、`scheduled_sessions` 与定时任务执行路径不变。

## Capabilities

### New Capabilities

- `session-turn-selection`: 定义会话最近启动 turn 的原始请求选择镜像——写入时机与取值口径、只读不继承、会话详情返回，以及存量会话与转换副本的空值语义。

### Modified Capabilities

- `session-management`: Session detail 响应增加 `model`、`reasoning_effort`、`output_format` 与内嵌 `context_usage`。
- `session-context-usage`: 会话详情 SHALL 内嵌同一上下文快照（同一读取来源与形状），并定义内嵌读取失败时的降级；独立端点契约不变。

## Impact

- 数据库：新增迁移 `038`，`sessions` 与 `sessions_deleted` 各加三个可空列；存量行保持 `NULL`，无需回填。
- 后端代码：`pkg/model`（`Session`）、`pkg/store/mysql`（`GetSessionByID` 的 SELECT、新的镜像写入方法、归档语句）、`pkg/service`（`MySQLStore` 接口、`SessionService` 的写入与详情读取）、`pkg/handler`（`startTurn` 写入、pump 路径补原始轴、`GetSession` 响应）及其测试；`MySQLStore` 的三个测试 fake 需补实现。
- API：`api/openapi.yaml` 的 `SessionDetail` schema，纯 additive；需同步到 `blowball-frontend` 并运行 `npm run generate-api`。
- 部署：新列进入 `GetSessionByID` 的 SELECT，该查询位于 `POST /messages` 归属校验等热路径，迁移必须先于 api 与 agent 两个二进制上线；列可空，旧二进制回滚不受影响。
- 文档与前端：`CLAUDE.md`、`AGENTS.md` 的相关说明；前端配套改动（选择器恢复、改用详情内的 `context_usage`）在 `blowball-frontend` 仓库另行提出。
