## ADDED Requirements

### Requirement: Unviewed state for durable successful task results

系统 SHALL 在任务会话列表与详情中显式返回 `result_viewed`。`null` 表示不显示查看标记，`false` 表示最终结果未查看，`true` 表示最终结果已查看。查看状态 SHALL 按每次 occurrence 对应的任务会话独立保存，SHALL NOT 扩展到普通会话或遗留 `legacy_interactive` 会话。仅由启用本功能的 Runtime 在最终批次持久化后写入匹配的权威成功回执时，才 SHALL 原子地产生 `false`；失败、取消、超时、跳过和结果未知 SHALL NOT 产生该标记。功能启用前已经结束的历史会话 SHALL 保留 `null`，不得回填为 `false` 或 `true`。

#### Scenario: Opening a running session does not consume its final result
- **WHEN** 用户在任务执行中读取列表、详情或消息，然后 Runtime 成功持久化结果和回执
- **THEN** 完成前列表与详情返回 `null`，完成后返回 `false`，即使 Scheduler 尚未更新运行历史

#### Scenario: A run without a durable successful result does not create a badge
- **WHEN** 运行失败、取消、超时、跳过、结果未知，或最终批次未可靠持久化
- **THEN** 即使存在任务会话也不产生未查看标记，原有运行状态展示不变

#### Scenario: Existing completed sessions stay outside result view tracking
- **WHEN** 功能启用后读取上线前已经结束的任务会话
- **THEN** 列表和详情仍返回 `null`，不从历史回执推断未查看或已查看

#### Scenario: Duplicate terminal processing cannot reset acknowledgement
- **WHEN** 同一 occurrence 结果已查看，迟到的工作者再次提交收尾，或旧回执被重新对账
- **THEN** 该会话保持 `true`，同一任务的其他会话的标记不受影响

### Requirement: Explicit owner-only acknowledgement of final results

API SHALL 提供无请求体的 `PUT /api/v1/scheduled-sessions/{session_id}/viewed`，由客户端在向用户展示最终结果后调用。系统 SHALL 仅允许认证用户确认自己仍存在的任务会话。`false` SHALL 原子转为 `true` 并返回 `204`；`true` SHALL 幂等地返回 `204`；`null` SHALL 返回 `409 RESULT_VIEW_NOT_APPLICABLE`，不得预先确认。未认证 SHALL 返回 `401`；不存在、已删除、普通或他人会话 SHALL 统一返回 `404`，不得跨表查找或更新。读取请求 SHALL NOT 确认结果。产生或确认标记 SHALL NOT 改变会话 `update_time`，也不改变列表排序、过滤、计数或分页语义。

#### Scenario: Owner acknowledges a displayed final result
- **WHEN** 所有者展示未查看的最终结果后确认，且同一确认因重试或多端操作再次提交
- **THEN** 每次确认均返回 `204`，后续列表与详情返回 `true`，会话更新时间不变

#### Scenario: Early acknowledgement does not consume a later result
- **WHEN** 所有者在会话的 `result_viewed` 仍为 `null` 时请求确认
- **THEN** API 返回 `409 RESULT_VIEW_NOT_APPLICABLE`，随后成功完成时仍可进入 `false`

#### Scenario: Background reads do not mark a result viewed
- **WHEN** 客户端预加载或在后台刷新尚未确认的任务会话列表、详情或消息
- **THEN** 该会话保持 `false`

#### Scenario: An unauthorized request does not mutate any session
- **WHEN** 请求没有有效认证，或者已认证用户确认他人、普通、不存在或已删除的会话
- **THEN** 前者返回 `401`，后者统一返回 `404`，没有会话状态被修改
