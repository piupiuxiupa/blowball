## 1. 数据库结构与来源归档

- [x] 1.1 使用下一个可用 migration 序号，为 `sessions` 和 `sessions_deleted` 增加可空 `converted_from_scheduled_session_id`，仅在 live `sessions` 建唯一索引；用 fresh schema 和存量 schema 测试验证存量行均为 NULL、归档列无唯一约束。
- [x] 1.2 扩展会话持久化模型和普通 `DeleteSession` 归档字段列表以保留转换来源；添加测试证明普通新建会话不受影响、转换副本删除后来源进入归档且 live 唯一映射被释放。

## 2. 跨源事务复制核心

- [x] 2.1 在 `pkg/store/mysql` 增加转换专用测试 fixture，先覆盖源/目标自增 ID 冲突、owner/source 隔离和事务回滚，再定义仅用于转换的窄 store 方法与结果类型，不扩展通用跨表 fallback。
- [x] 2.2 实现事务内源行锁定、owner 复核和 live 来源映射查询；已有映射直接返回，首次转换创建带新 UUID v7、当前 trace、当前 create/update 时间和来源映射的普通 session，且不携带 task/occurrence/run 字段。
- [x] 2.3 按 `(msg_time,msg_index,id)` canonical 顺序复制消息并记录每条旧消息 ID → 新消息 ID；保留内容、序号、时间、状态、reasoning、附件 JSON、trace/client/run/agent_instance 等重建字段，用 ID 冲突测试证明现有普通行不被覆盖。
- [x] 2.4 按稳定顺序复制 title、tool_calls、turn_usage、subagent_instances/subagent_runs 和 attachments 登记；数值自增主键由目标表生成，tool_call_id、agent_instance_id、sub-agent run_id 和附件 UUID 保持稳定。
- [x] 2.5 复制全部 context_compactions，并用消息映射重写 `boundary_msg_id` 与非空附件 `message_id`；保留 boundary index/time 和 latest-wins 顺序，对缺失/错位映射添加硬失败及全事务回滚测试。
- [x] 2.6 实现并发唯一冲突后的回滚与按源 ID + owner 回查；用并发测试证明多个首次转换只产生一个 live 副本，所有成功响应返回同一 session ID，异主映射不泄露。

## 3. 转换服务、停止守卫与附件文件

- [x] 3.1 在 `pkg/service` 增加转换协调服务和领域错误，先验证 owner/source，再处理既有映射；首次复制复用 scheduled 删除的 execution-fact guard，覆盖 running/uncertain/hold 的 409 映射和 guard 错误不落任何数据。
- [x] 3.2 增加会话作用域附件复制能力，安全解析 `data/{user}/attachments/{session}` 下的源/目标路径，保留附件 UUID 和 bytes；测试缺失源文件、目标写失败、路径逃逸及源文件永不修改。
- [x] 3.3 按“文件先准备、数据库后提交”编排首次转换，并在数据库失败或并发竞争失败时清理本次新目标目录；测试无附件零开销、文件失败无数据库行、数据库失败无对外可见半份副本。
- [x] 3.4 验证转换服务不读写源 `msgs:`/`session:`/`compaction:` 缓存，不创建目标 run claim、事件流、队列或 runtime status；目标首次读取可通过普通 MySQL read-through 重建缓存。

## 4. HTTP API 与服务装配

- [x] 4.1 在 scheduled-session handler 增加 `Convert`，成功统一返回 HTTP 200 `{"session_id":"..."}`；覆盖 401、404 `NOT_FOUND`、409 `EXECUTION_STOP_NOT_PROVEN`（转换文案）和 500 `INTERNAL`，保持删除端点错误文案不变。
- [x] 4.2 在 `RegisterAPIRoutes` 注册 authenticated `POST /api/v1/scheduled-sessions/:session_id/convert` 并完成 `services/apiserver` 依赖装配；路由测试证明 Agent partition 没有该端点，也没有新增 scheduled 发送/重跑路由。
- [x] 4.3 更新 `api/openapi.yaml` 的转换 path、响应 schema 和错误契约，运行仓库现有 OpenAPI 校验；将合同同步到 frontend checkout 并运行 `npm run generate-api`，若该仓库不在本环境则明确记录为外部跟进项。

## 5. 端到端行为与回归验证

- [x] 5.1 添加完整存储集成测试：多轮消息、并行工具调用、多次 compaction、usage、嵌套子 Agent 和附件转换后，普通消息/工具联合、子 Agent list/get/history、最新 usage 与源一致，源 scheduled 行保持不变。
- [x] 5.2 添加转换后继续对话测试：向副本发送新消息并触发工具调用，验证只写普通表组、新 turn 使用新 trace/run 和普通模型选择；向源 ID 发送仍返回 404。
- [x] 5.3 对压缩源副本执行 turn-start reconstruction，验证新 boundary ID 与原 index/time 命中同一行，锚点、summary、retained tail 和工具结果摘要与源语义一致；缺失映射不得静默退回完整历史。
- [x] 5.4 添加缓存与生命周期集成测试：源/副本同存时缓存互不串扰，转换后目标无 generating/run 状态，删除任一方不影响另一方，workspace 链接与 file_versions 不增加副本。
- [x] 5.5 运行相关 package 测试、`go test -race ./...`、`make lint` 和 `make build-all`，保存并核对全部结果。

## 6. 文档与提案校验

- [x] 6.1 更新 CLAUDE.md、相关运行文档和 scheduled-task-sessions 说明，记录显式复制出口、保留源/独立删除、新 UUID、停止守卫、附件失败边界和非破坏性回滚。
- [x] 6.2 运行 `openspec validate convert-scheduled-session-to-interactive --type change --strict --no-interactive`，确认所有 spec 场景和 tasks checkbox 均可解析。
