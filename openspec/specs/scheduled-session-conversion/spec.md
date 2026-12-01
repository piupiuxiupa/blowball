# scheduled-session-conversion Specification

## Purpose

定义将已可靠停止的 scheduled 任务会话以保留源、事务化、幂等方式复制为独立 interactive 会话的行为与安全边界。

## Requirements

### Requirement: 鉴权的保留源副本转换端点

系统 SHALL 在 API partition 提供 `POST /api/v1/scheduled-sessions/{session_id}/convert`，仅允许已认证所有者将一个 scheduled 任务会话复制为普通 interactive 会话。首次成功 SHALL 返回 HTTP 200 和 `{"session_id":"<new-id>"}`。源任务会话、其 occurrence 关联和 scheduled 内容 SHALL 保持不变且继续只读；新副本 SHALL 出现在普通会话列表并可通过普通发送消息端点继续对话。系统 SHALL NOT 因此开放向 scheduled 会话发送消息或手动重跑。

#### Scenario: 首次转换成功

- **WHEN** 所有者转换一个已有可靠停止证明且包含历史消息的任务会话
- **THEN** 响应为 HTTP 200 并携带新正式 session ID，普通会话详情和消息接口可读取完整副本
- **AND** 源任务会话仍可通过 scheduled 详情和消息接口读取，原内容不变

#### Scenario: 转换不开放任务会话续聊

- **WHEN** 转换完成后客户端尝试向源 scheduled session ID 发送普通用户消息
- **THEN** 普通发送端点仍返回 404，只有新正式 session ID 能创建后续交互 turn

#### Scenario: 未认证转换被拒绝

- **WHEN** 客户端未携带有效 JWT 调用转换端点
- **THEN** 返回 HTTP 401，不读取或修改任何会话内容

### Requirement: 新会话身份与独立缓存生命周期

每个首次转换生成的正式会话 SHALL 使用新的 UUID v7，SHALL NOT 复用 scheduled 源 session ID。普通副本的当前来源 SHALL 为 `interactive`，不得携带 scheduled task/occurrence/run 作为普通会话任务身份。源与副本的消息、session 和 compaction 缓存 SHALL 因新 ID 完全隔离；转换 SHALL NOT 移动、复制或清理源缓存，目标缓存 SHALL 按普通 MySQL read-through 规则重建。

#### Scenario: 源和副本同时存在但缓存不串扰

- **WHEN** 源任务会话和正式副本均有消息或 compaction 缓存
- **THEN** 两者使用不同 session ID 派生的缓存键，任一方的读取、追加或删除不改变另一方缓存内容

#### Scenario: 目标缓存按需重建

- **WHEN** 转换成功前源会话存在 `msgs:{source}` 和 `compaction:{source}`，目标缓存尚不存在
- **THEN** 转换不复制或改名这些源 key，目标首次读取从普通 MySQL 表重建自己的缓存

#### Scenario: 源与副本可独立删除

- **WHEN** 转换后用户删除源任务会话或正式副本中的一个
- **THEN** 另一个会话及其数据库内容、缓存和附件文件保持可用，不受跨表组 FK 或级联删除影响

### Requirement: 持久化单副本幂等转换

系统 SHALL 为普通会话持久化可空的 `converted_from_scheduled_session_id`，并在 live `sessions` 上对其施加唯一约束。对仍存在且归属当前用户的源会话，重复或并发转换 SHALL 返回同一个仍存在的正式 session ID，SHALL NOT 创建第二个副本或增量刷新已有副本。普通会话删除归档 SHALL 保留该来源值但不继承 live 唯一约束；正式副本删除后，若源仍存在，后续转换 SHALL 允许创建一个新副本。

#### Scenario: 重复转换返回既有副本

- **WHEN** 同一所有者对同一源会话成功转换后再次调用转换端点
- **THEN** 两次响应携带相同 session ID，普通会话和消息行数不因第二次调用增加

#### Scenario: 并发转换收敛为一个副本

- **WHEN** 同一所有者对同一源会话并发发起多个首次转换
- **THEN** 数据库唯一约束和冲突回查使所有成功响应返回同一 session ID，只存在一个 live 正式副本

#### Scenario: 删除副本后可重新转换

- **WHEN** 正式副本已按普通删除流程归档并清除，源任务会话仍存在
- **THEN** 再次转换创建具有新 UUID 的完整副本，归档中的旧副本仍保留其来源值且不阻塞新映射

### Requirement: 转换需要可靠停止证明并隐藏他人资源

首次复制前，系统 SHALL 使用与 scheduled 会话删除相同的权威 execution facts 验证源已停止。运行中、`uncertain`、`hold` 或任何仍可能执行的状态 SHALL 返回 HTTP 409 和错误码 `EXECUTION_STOP_NOT_PROVEN`。execution fact 读取失败 SHALL 使转换失败且不开始复制。缺失、普通会话 ID 或跨用户 scheduled ID SHALL 统一返回 HTTP 404 `NOT_FOUND`，不得泄露存在性或 owner 信息。已成功建立的映射重复读取不重新复制源内容。

#### Scenario: 活动或不确定执行拒绝转换

- **WHEN** 源会话处于 running、uncertain、hold 或其他没有可靠停止证明的状态
- **THEN** 返回 409 `EXECUTION_STOP_NOT_PROVEN`，普通表、目标附件目录和 Redis 运行状态均无新增内容

#### Scenario: 执行事实读取失败不假定停止

- **WHEN** 首次转换前 execution fact guard 返回错误
- **THEN** 转换返回 500 `INTERNAL`，不开始数据库或文件复制

#### Scenario: 跨用户转换不可见

- **WHEN** 用户尝试转换其他用户的任务会话，或把普通 session ID 用作转换源
- **THEN** 返回 404 `NOT_FOUND`，不读取消息缓存，不写普通表，不复制附件

### Requirement: 完整且事务化的持久化上下文复制

首次转换 SHALL 在一个数据库事务中复制源 session、title、messages、tool_calls、turn_usage、context_compactions、subagent_instances、subagent_runs 和 attachments 登记。消息 SHALL 保留原有 `(msg_time,msg_index,id)` 所表达的顺序及 canonical 重建所需字段；usage、compaction 和子 Agent 行 SHALL 保持原有时间顺序和 latest-wins 语义。新普通 session 的创建/更新时间 SHALL 为转换时刻，历史消息时间和内容 SHALL 保持原值。任一读、写或引用校验失败 SHALL 回滚所有目标数据库写入，源表不变。

#### Scenario: 含工具和子 Agent 的会话完整复制

- **WHEN** 源会话包含多轮消息、并行工具调用、标题、usage 和多级子 Agent run
- **THEN** 副本的普通消息读取、工具 payload 联合、子 Agent list/get/history 和最新 usage 均与源对应内容一致，目标 session ID 除外

#### Scenario: 中途写入失败整体回滚

- **WHEN** 任一目标子表写入在会话复制过程中失败
- **THEN** 不保留新普通 session 或任何已写入的目标子行，源 scheduled 表组保持原样

#### Scenario: 副本后续消息使用普通持久化规则

- **WHEN** 转换完成后用户向副本发送新消息并完成工具调用
- **THEN** 新用户行和 round finals 只写普通表组，scheduled 源表不增加任何内容

### Requirement: 自增消息 ID 及内部引用重映射

目标 messages、tool_calls、turn_usage、compactions 和子 Agent 等带数值自增主键的行 SHALL 使用目标表生成的新主键，不得复制可能与现有普通行冲突的源自增 ID。附件 UUID SHALL 保留，以维持消息 `attachments_json` 引用；其文件通过新 session 目录隔离。转换 SHALL 保存每条源消息 ID 到目标消息 ID 的映射，并用它重写 compaction 的 `boundary_msg_id` 和非空附件 `message_id`；`boundary_msg_index`、`boundary_msg_time`、消息内容和其他稳定字符串身份 SHALL 保持原值。任何所需映射缺失或不一致 SHALL 使转换失败并回滚，SHALL NOT 静默依赖完整历史降级。

#### Scenario: 源自增 ID 与普通表现有 ID 冲突

- **WHEN** 源 scheduled_messages 的 ID 与普通 messages 已有行相同
- **THEN** 转换仍成功，目标消息获得不同且唯一的新 ID，现有普通行不被覆盖

#### Scenario: 压缩会话转换后按原 checkpoint 续接

- **WHEN** 源会话含一个或多个 compaction，转换后用户继续对话
- **THEN** 最新目标 compaction 的新 boundary ID、原 boundary index/time 精确命中同一目标消息，turn-start stitching 保留原锚点、summary 和 retained tail 语义

#### Scenario: 压缩边界无法映射时拒绝副本

- **WHEN** 源 compaction 引用的消息无法映射到本次复制的目标消息
- **THEN** 转换失败并回滚，不创建一个会在后续 turn 静默退回完整历史的正式会话

### Requirement: 附件文件复制与共享 workspace 边界

源会话存在聊天图片附件时，系统 SHALL 将附件 bytes 从源 session 作用域目录复制到预分配的新 session 目录，并保持消息 `attachments_json` 与目标登记可用。文件缺失或复制失败 SHALL 发生在目标数据库提交之前；数据库确认回滚或并发转换失败 SHALL 清理本次新建的目标文件，源附件永不移动或删除。提交结果不确定时 SHALL 先回查目标与来源映射；确认已提交 SHALL 保留文件并返回该副本，回查失败 SHALL 保留文件而非冒险删除疑似已提交副本的附件。workspace 文件、最终 artifact 链接和 file_versions SHALL 继续按用户/workspace 共享，不创建会话级副本或改写链接。

#### Scenario: 附件登记和 bytes 一起可用

- **WHEN** 含图片附件的已停止任务会话转换成功
- **THEN** 新正式会话的附件内容端点能从新 session 目录读取原图片，消息附件引用与重映射后的登记一致，源附件仍可读取

#### Scenario: 附件复制失败不产生正式会话

- **WHEN** 任一源附件缺失或目标文件写入失败
- **THEN** 转换返回 500 `INTERNAL`，不提交普通 session 或其子行，源附件与 scheduled 内容不变

#### Scenario: 历史 artifact 链接无需复制

- **WHEN** 源最终回复包含 `blowball://workspace/<rel>` 且对应 workspace 文件和版本仍存在
- **THEN** 副本保留原链接文本并可通过同一用户 workspace 解析，file_versions 不增加重复记录

### Requirement: 不迁移瞬态运行状态或固定历史模型

转换 SHALL NOT 为目标创建 run claim、事件流、消息队列、runtime status 或 generating 标记，也 SHALL NOT 修改源的这些状态。副本的新 turn SHALL 使用普通会话的准入、模型/effort 解析和新 run/trace 身份；历史任务实际模型只保留在历史消息、usage 和 occurrence 快照中，不得成为会话级固定选择。

#### Scenario: 新副本转换后处于空闲状态

- **WHEN** 转换刚完成且尚未向副本发送消息
- **THEN** 普通会话详情显示无活动 run，queue 为空，没有为源历史 run 创建可恢复事件流或 claim

#### Scenario: 无模型参数的新 turn 使用当前默认模型

- **WHEN** 源任务使用模型 A，转换后当前部署默认模型为 B，用户向副本发送不带 model 参数的消息
- **THEN** 新 turn 按普通规则解析为 B，历史 A 的记录不被改写
