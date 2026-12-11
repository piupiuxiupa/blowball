# session-turn-selection Specification

## Purpose

定义普通会话最近启动 turn 的原始模型、思考等级与产物格式选择的持久化、请求隔离、详情读取和删除归档语义。

## Requirements

### Requirement: 会话记录最近启动 turn 的原始请求选择

系统 SHALL 在 `sessions` 表为每个普通会话保存最近一次启动的 turn 所携带的原始请求选择：`last_model`、`last_reasoning_effort`、`last_output_format`，三列均可空。

记录的取值 SHALL 是请求参数的原始值，而不是解析结果：`model` 与 `reasoning_effort` 去除首尾空白后记录，省略、空字符串或 `auto` SHALL 记为 `NULL`。系统 SHALL NOT 把省略的参数替换为部署默认模型、默认思考等级或 `auto` 后再记录。

会话尚未启动过 turn 时，三列 SHALL 均为 `NULL`，包括新建会话、本能力上线前的存量会话，以及由定时任务会话转换得到的副本。

#### Scenario: 记录显式选择

- **WHEN** 会话启动的 turn 请求携带 `model: "glm-5.3"`、`reasoning_effort: "high"`、`output_format: "docx"`
- **THEN** 该会话的 `last_model`、`last_reasoning_effort`、`last_output_format` 分别为 `glm-5.3`、`high`、`docx`

#### Scenario: 省略的参数记为未指定

- **WHEN** turn 请求省略 `model` 与 `reasoning_effort`，且 `output_format` 省略、为空字符串或为 `auto`
- **THEN** 对应的三列均为 `NULL`

#### Scenario: 新会话与存量会话均为未指定

- **WHEN** 会话已创建但尚未启动任何 turn，或该会话在本能力上线前创建且之后未启动 turn
- **THEN** 会话详情的 `model`、`reasoning_effort`、`output_format` 均为 `null`

#### Scenario: 转换副本初始为未指定

- **WHEN** 一个定时任务会话被转换为普通会话
- **THEN** 副本的三列为 `NULL`
- **AND** 副本的选择不从来源会话或任务定义推断

### Requirement: 镜像在 turn 启动时写入且只反映已启动的 turn

交互 turn 启动成功后，系统 SHALL 用该 turn 的原始请求选择整组覆盖会话的三列。HTTP 直接执行、队列 pump 启动和无互斥降级执行 SHALL 使用同一写入点。镜像写入 SHALL 在后台 turn 启动前完成，使旧 turn 不能先释放 claim、再迟于新 turn 回写旧选择。

在准入前被拒绝的请求（参数校验失败、会话不存在、队列已满、会话繁忙）以及启动被拒绝的 turn SHALL NOT 改变镜像。定时任务的 turn SHALL NOT 写入普通会话或 `scheduled_sessions` 的任何选择。

写入 SHALL 尽力而为：失败只记录 WARN 日志，不重试，不改变该 turn 的执行、结果与持久化。写入 SHALL NOT 改变 `sessions.update_time`。

#### Scenario: 排队条目在启动后记录其自身选择

- **WHEN** 会话正在执行使用模型 A 的 turn，另一个携带模型 B 与 `output_format: "pptx"` 的请求被排队，随后被 pump 启动
- **THEN** 该条目启动之前镜像仍为模型 A
- **AND** 该条目启动之后镜像为模型 B 与 `pptx`

#### Scenario: 被拒绝的请求不改变镜像

- **WHEN** 请求因 `INVALID_MODEL`、`INVALID_OUTPUT_FORMAT`、队列已满或会话繁忙被拒绝
- **THEN** 会话的三列保持不变

#### Scenario: 写入失败不影响 turn

- **WHEN** 镜像写入返回错误
- **THEN** 服务端记录 WARN 日志
- **AND** 该 turn 正常执行并按既有规则持久化

#### Scenario: 镜像写入不刷新会话排序时间

- **WHEN** 一个模型选择与上一轮不同的 turn 启动并写入镜像
- **THEN** 该写入本身不改变 `sessions.update_time`
- **AND** 会话排序时间仍由既有的消息落库路径刷新

#### Scenario: 定时任务 turn 不写入

- **WHEN** 一个定时任务的 turn 被执行
- **THEN** 普通会话与 `scheduled_sessions` 的选择列均不发生变化

### Requirement: 镜像不参与请求解析

系统 SHALL NOT 在解析 `POST /api/v1/sessions/:session_id/messages` 时读取会话的选择镜像。请求省略 `model` 或 `reasoning_effort` 时 SHALL 继续按 `per-request-model-selection` 使用部署默认，省略 `output_format` 时 SHALL 继续按 `turn-artifact-format-selection` 视为 `auto`，无论会话镜像是否非空。

#### Scenario: 省略模型不继承镜像

- **WHEN** 会话的 `last_model` 为 `glm-5.3`，随后的请求省略 `model`
- **THEN** 该 turn 使用部署默认模型
- **AND** 该 turn 启动后 `last_model` 变为 `NULL`

#### Scenario: 省略产物格式不继承镜像

- **WHEN** 会话的 `last_output_format` 为 `docx`，随后的请求省略 `output_format`
- **THEN** 该 turn 的格式偏好为 `auto`

### Requirement: 会话详情返回原始选择且不按目录改写

`GET /api/v1/sessions/:session_id` SHALL 为会话所有者返回顶层 `model`、`reasoning_effort`、`output_format`，取值为会话镜像的原始记录；未指定时 SHALL 为 JSON `null`，不得省略字段。响应形状由 `session-management` 的 Session detail 需求定义。

系统 SHALL NOT 用当前模型目录校验或改写这些值。存储的模型已不在目录中，或所选模型已不再支持思考时，读取 SHALL 仍返回原始记录且不失败。会话列表条目 SHALL NOT 携带这些字段。

#### Scenario: 返回最近启动 turn 的选择

- **WHEN** 会话最近启动的 turn 携带 `model: "glm-5.3"` 与 `reasoning_effort: "high"`，并省略 `output_format`
- **THEN** 详情返回 `"model": "glm-5.3"`、`"reasoning_effort": "high"`、`"output_format": null`

#### Scenario: 存储的模型已不在目录中

- **WHEN** 会话镜像记录的模型已不在当前模型目录中
- **THEN** 详情仍返回该模型名
- **AND** 响应不包含替代模型，读取不返回错误

#### Scenario: 列表条目不携带选择

- **WHEN** 用户发送 `GET /api/v1/sessions`
- **THEN** 列表项不包含 `model`、`reasoning_effort` 或 `output_format`

### Requirement: 选择镜像随会话删除归档

删除会话时，系统 SHALL 在同一归档事务中把三列的值原样写入 `sessions_deleted` 的对应列。

#### Scenario: 删除时归档选择

- **WHEN** 所有者删除一个 `last_output_format` 为 `pdf` 的会话
- **THEN** `sessions_deleted` 中该会话归档行的三个选择列与删除前的 `sessions` 行一致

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
