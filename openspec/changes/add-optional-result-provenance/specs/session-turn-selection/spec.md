## ADDED Requirements

### Requirement: 会话记录最近启动 turn 的溯源开关镜像

系统 SHALL 在普通 `sessions` 表保存最近一次启动的交互式 turn 的 `last_cite_sources` 布尔镜像，并在同一时刻与现有 `last_model`、`last_reasoning_effort`、`last_output_format` 一起覆盖写入。请求省略 `cite_sources` 或显式为 false 时 SHALL 记录 false，显式为 true 时 SHALL 记录 true。该镜像 SHALL 表示已解析的当前 turn 开关，不是跨请求默认值。

新建会话、本能力上线前的存量会话以及定时任务会话转换副本的镜像 SHALL 均为 false。`scheduled_sessions` SHALL NOT 增加或写入该镜像，scheduled turn 也不得改变普通会话的镜像。

HTTP 直接执行、队列 pump、重启 reconciler 接续和无互斥降级执行 SHALL 复用同一启动写入点；被拒绝或尚未启动的请求 SHALL NOT 改变镜像。写入 SHALL 尽力而为：失败只记录 WARN，不改变 turn 执行，也不刷新 `sessions.update_time`。删除普通会话时，系统 SHALL 在同一归档事务中把该值原样写入 `sessions_deleted.last_cite_sources`。

#### Scenario: 启动时记录开启与关闭

- **WHEN** 会话先启动一个携带 `cite_sources:true` 的 turn，再启动一个省略该字段的 turn
- **THEN** 第一轮启动后镜像为 true，第二轮启动后镜像覆盖为 false

#### Scenario: 排队条目启动后才覆盖镜像

- **WHEN** 当前 turn 的镜像为 false，一个 `cite_sources:true` 的请求进入队列，随后被 pump 或 reconciler 启动
- **THEN** 等待期间镜像保持 false，该条目实际启动后镜像才变为 true

#### Scenario: 新会话、存量会话和转换副本默认关闭

- **WHEN** 会话尚未启动任何 turn，或会话由定时任务会话转换而来
- **THEN** `last_cite_sources` 为 false，不从来源会话或任务定义继承溯源选择

#### Scenario: 被拒绝的请求与写入失败

- **WHEN** 请求因校验失败、会话繁忙或队列已满而未启动，或已启动 turn 的镜像写入失败
- **THEN** 未启动请求不改变镜像；写入失败只记录 WARN，turn 正常执行且 `sessions.update_time` 不被镜像写入刷新

#### Scenario: 删除时归档溯源镜像

- **WHEN** 所有者删除一个最近启动 turn 开启了溯源的普通会话
- **THEN** `sessions_deleted` 中该会话的 `last_cite_sources` 为 true，与删除前一致

### Requirement: 溯源镜像不参与请求解析

系统 SHALL NOT 在解析 `POST /api/v1/sessions/:session_id/messages` 时读取 `last_cite_sources` 来决定当前 turn 是否启用溯源。请求省略 `cite_sources` 时 SHALL 始终按 false 执行；前端恢复展示后 SHALL 通过新请求的显式字段表达用户选择。

#### Scenario: 省略开关不继承历史镜像

- **WHEN** 会话的 `last_cite_sources` 为 true，随后的请求省略 `cite_sources`
- **THEN** 该 turn 不启用溯源，且启动后镜像被覆盖为 false

#### Scenario: 前端显式发送恢复的选择

- **WHEN** 前端从详情恢复到 true，并在下一条消息中显式携带 `cite_sources:true`
- **THEN** 该 turn 启用溯源，镜像在启动后继续为 true
