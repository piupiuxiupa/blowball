## 1. 数据库迁移与模型

- [ ] 1.1 新增 `migrations/038_session_turn_selection.sql`：`sessions` 与 `sessions_deleted` 各加 `last_model VARCHAR(128) NULL`、`last_reasoning_effort VARCHAR(16) NULL`、`last_output_format VARCHAR(8) NULL`；头注释写明存量库需手工执行、必须先于 api 与 agent 发布，尾注释给出回退用的 DROP 语句。
- [ ] 1.2 `model.Session` 增加三个 `*string` 字段（`db` 标签对应列名、`json:"-"`），注释说明它们是最近启动 turn 的原始请求选择镜像、只读、不参与请求解析。
- [ ] 1.3 把 `038` 加入 `test/integration/scheduled_session_conversion_mysql_test.go` 的 schema 列表，使该真实 MySQL 测试的 `sessions` / `sessions_deleted` 带上新列。

## 2. 存储层

- [ ] 2.1 新增 `SessionStore.UpdateSessionTurnSelection`：一条 `UPDATE sessions SET last_model = ?, last_reasoning_effort = ?, last_output_format = ?, update_time = update_time WHERE session_id = ?`，空串绑定为 NULL，查询经 `logQuery` 记录；`Store` 提供交互包装，绑定到 scheduled 表组的调用返回错误且不写任何表。
- [ ] 2.2 `GetSessionByID` 的 SELECT 加入三列；`GetScheduledSessionByID` 与两个列表查询保持不变。
- [ ] 2.3 `DeleteSession` 归档语句的 INSERT 与 SELECT 列清单加入三列；scheduled 归档语句不变。
- [ ] 2.4 `service.MySQLStore` 接口加入新方法，并补齐三个 fake 的实现：`pkg/service/fakes_test.go`、`pkg/handler/session_test.go`、`test/integration/harness_test.go` 的 `memoryMySQL`（fake 需保存值并经 `GetSessionByID` 返回，供集成测试断言）。
- [ ] 2.5 新增 MySQL-backed store 测试（`MYSQL_TEST_DSN` 未设置时跳过）：应用 002/008/032/038 后覆盖写入并经 `GetSessionByID` 读回、空值归一为 NULL、镜像写入不改变 `update_time`、删除后 `sessions_deleted` 归档三列、scheduled-bound 调用报错。

## 3. 服务层与 turn 启动写入

- [ ] 3.1 新增 `model.TurnSelection` 值类型（`Model`、`ReasoningEffort`、`OutputFormat`，空串表示未指定）与 `SessionService.RecordTurnSelection`：对前两者做 `TrimSpace`，空串保持为未指定，再调用 store；错误带 `op` 上下文返回。
- [ ] 3.2 `turnRequestFromQueueEntry` 把重新校验所用的 `requestedModel` / `requestedEffort`（含 legacy 条目以 `entry.Model` / `entry.Selection.Effort` 为显式值的口径）填入返回的 `turnRequest`。
- [ ] 3.3 `handler.startTurn` 在 `executor.Start` 成功返回之后，用 `context.WithoutCancel(ctx)` 同步调用 `RecordTurnSelection`；写入失败只记 WARN，`Start` 返回错误时不写。
- [ ] 3.4 补测试：service 的 trim 归一与透传；handler 的启动成功后写入、启动被拒不写、写入失败不改变启动结果。

## 4. 会话详情响应

- [ ] 4.1 `getSessionResponse` 增加顶层 `model`、`reasoning_effort`、`output_format`（`*string`，无 `omitempty`，未指定时为显式 `null`）与 `context_usage`（指针，`omitempty`）；`GetSession` 直接映射三列，不按模型目录校验或改写。
- [ ] 4.2 `GetSession` 在归属校验之后调用既有的 `sessSvc.GetContextUsage`：成功时映射为不含 `session_id` 的内嵌块（`available` 加快照字段）；返回错误时记 WARN 并省略该块，详情仍返回 200。
- [ ] 4.3 补 handler 测试：三字段映射与显式 `null`；内嵌块的可用与不可用两种形状且不含 `session_id`；usage 读取失败时省略块、其余字段不变；非所有者与不存在的会话不触发 usage 读取；`ListSessions` 条目不新增字段。

## 5. API 契约与集成测试

- [ ] 5.1 更新 `api/openapi.yaml`：`SessionDetail` 增加 `model`、`reasoning_effort`、`output_format`（nullable）与 `context_usage`（新增内嵌块的 oneOf schema，不要求 `session_id`）；描述写明三者是最近启动 turn 的原始选择、不作请求缺省，以及 `context_usage` 读取失败时省略；补充示例。
- [ ] 5.2 新增集成测试（`test/integration`）：完整 turn 结束后 `GET /api/v1/sessions/:id` 返回该 turn 的原始选择与 `context_usage`；省略参数的 turn 把三列写回未指定；排队条目被 pump 启动后记录其自身的选择。
- [ ] 5.3 新增回归测试：会话镜像非空且请求省略 `model` / `reasoning_effort` / `output_format` 时，turn 仍使用部署默认与 `auto`。

## 6. 文档与验证

- [ ] 6.1 同步 `CLAUDE.md`（Persistence 的会话上下文快照段落）与 `AGENTS.md`（context-usage 段落），说明选择镜像、详情内嵌快照与迁移先于发布。
- [ ] 6.2 运行 `go build ./...`、`make test`、`make lint` 与 `openspec validate extend-session-detail --strict`，并在 `MYSQL_TEST_DSN` 可用时运行 MySQL-backed store 测试与真实 MySQL 转换集成测试。
- [ ] 6.3 前端仓库（配套改动，在 `blowball-frontend` 完成）：从会话详情恢复模型、思考等级与产物类型选择器，改用详情内的 `context_usage`；同步 `api/openapi.yaml` 并运行 `npm run generate-api`（该仓库工作区当前有未提交的 `openapi.yaml` 改动，同步前先确认）。
