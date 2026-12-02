## MODIFIED Requirements

### Requirement: Durable execution history and in-app results

系统 SHALL 保留 owner-only GET /api/v1/scheduled-tasks/:task_id/runs，返回触发状态、原因、时间、session/run ID、明确 session_source、历史配置/资源快照和实际执行模型。任务与运行列表 SHALL 保留默认 limit 20、最大 100、默认 offset 0 及未指定时间字段时的现有排序；响应 SHALL 新增精确 count，表示相同 owner、task、软删除和时间条件下分页前的总数。

GET /api/v1/scheduled-tasks SHALL 支持 `time_field=create_time|update_time`（默认 create_time），只统计未软删除的 owner 任务；time_field SHALL 同时决定过滤列和降序排序列，并以 task_id DESC 作为第二排序键。任务运行记录 SHALL 按 scheduled_for 支持时间筛选，排序保持 scheduled_for DESC、内部 id DESC。两类列表 SHALL 支持可选 RFC3339 start_time/end_time 半开区间 `[start_time,end_time)` 和单侧边界，空页 SHALL 保留真实 count。新消息/工具/产物/用量 SHALL 使用独立任务会话存储及接口；Scheduler 终态 SHALL 依据 Runtime 可靠持久化事实回写。

#### Scenario: Complete without an SSE client

- **WHEN** 任务无订阅者并完成
- **THEN** 任务表组保存内容/用量，receipt 和触发历史保存关联身份及终态

#### Scenario: Redis replay window expires

- **WHEN** Run 短期事件到期
- **THEN** MySQL 触发历史和未删除的任务会话仍可读，不以 TTL 删除事实

#### Scenario: Completion cannot be reliably confirmed

- **WHEN** 恢复时无法获得可靠终态证据
- **THEN** 记录结果未知/中断，不猜测成功或重新执行

#### Scenario: View historical configuration after editing the task

- **WHEN** 当前任务已被编辑，用户读取旧运行
- **THEN** 仍返回旧 snapshot 和实际模型；当前配置通过 Task GET 分开取得

#### Scenario: Default task and run pages include exact counts

- **WHEN** 用户读取任务列表或某任务的运行列表且存在多于一页的数据
- **THEN** 响应保留默认 limit=20、offset=0 和现有默认排序，并返回分页前精确 count
- **AND** 任务 count 不包含软删除任务或其他用户任务，运行 count 不包含其他 task 或其他 owner 的记录

#### Scenario: Filter tasks by creation or update time

- **WHEN** 用户分别使用 time_field=create_time 和 time_field=update_time 搭配单侧或双侧时间边界读取任务列表
- **THEN** 系统按所选字段过滤并以该字段 DESC、task_id DESC 排序，页面与 count 使用相同 owner、deleted_at IS NULL 和时间条件

#### Scenario: Filter runs by scheduled time with half-open bounds

- **WHEN** 用户按 start_time/end_time 读取某任务的运行记录，且记录位于开始边界、范围内和结束边界
- **THEN** 开始边界和范围内记录可见，结束边界记录不可见，排序保持 scheduled_for DESC、id DESC
- **AND** count 是该 owner/task 下全部匹配运行记录数而不是当前页长度

#### Scenario: Scheduler list page beyond count

- **WHEN** 任务或运行过滤条件存在匹配记录，但 offset 已到达或超过 count
- **THEN** 响应 tasks 或 runs 为空数组，仍返回真实 count、limit 和 offset

#### Scenario: Reject invalid scheduler list filters

- **WHEN** 任务列表收到未知 time_field，或任务/运行列表收到非法 RFC3339 时间、无效 protobuf 时间或 start_time 大于等于非空 end_time
- **THEN** 请求以 INVALID_TIME_FIELD 或 INVALID_TIME_RANGE 拒绝且不执行列表 SQL
- **AND** 运行记录仅允许省略 time_field 或传 scheduled_for，不接受 create_time/update_time 作为本变更的过滤字段
