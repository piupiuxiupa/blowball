## Why

当前所有交互式主 Agent 都无条件获得 `cite_sources` 和引用提示词；本地真实调用中仍存在歧义、模型提交自拟内容和超额批次等失败，不需要引用的会话也承担额外上下文、工具轮次和失败成本。需要让用户按会话选择是否启用溯源，默认关闭，并把模型与工具的职责调整为“模型只提交原始值的候选 Markdown 链接，工具只验证格式和来源，模型收到确认后再组织回答”。

## What Changes

- `POST /api/v1/sessions/{session_id}/messages` 新增可选 `cite_sources: boolean`，缺省及旧客户端请求均为 `false`。仅当前 turn 生效；HTTP 直接执行、排队后 pump、重启后的 reconciler 和降级执行保持一致。
- 会话保存最近启动 turn 的溯源开关镜像，并在 `GET /api/v1/sessions/{session_id}` 返回 `cite_sources`，供前端在同一 Session 内保持选择、刷新后恢复。存量会话、新会话和定时任务转换副本均为关闭；删除会话时归档该镜像。
- 开启时，系统仅为交互式主 Agent 提供 `cite_sources`、当前 Run 来源台账和代码管理的溯源提示词。关闭时不注入提示词、不提供工具、不建立台账；伪造调用返回明确的“本回合未启用”错误。
- 动态子 Agent 与 scheduled turn 始终不提供溯源工具、不注入溯源提示词。开启溯源的主 Agent 只能引用自己直接执行成功的 MCP/webfetch 调用，不能引用子 Agent 内部结果。
- **BREAKING（模型工具契约）**：`cite_sources` 从“提交来源字段与 `values`，由工具生成 Markdown”改为“提交模型生成的候选 Markdown 链接，由工具解析并验证”。label 必须是来源中的原始值，不允许换算、舍入、翻译或改变数字、日期、名称和单位的表现形式。
- 工具严格校验候选链接的 Markdown 格式、来源目标和当前 Run 的逐字内容包含关系；保留可选 `tool_call_id` 消除重复来源歧义、单次调用原子性、失败重试退出规则及连续失败后的工具撤回。
- 校验成功后，模型再自行组织最终回答，并原样使用已验证 Markdown。工具不接收完整回答草稿，不做单位换算、标签语义判断、事实真实性判断或最终文本改写。
- 溯源提示词从配置文件迁入代码并按开关注入；删除配置示例中的 Source Citations 固定段落，部署侧的既有 root 提示词也需删除该旧段落。

## Capabilities

### New Capabilities

无。

### Modified Capabilities

- `result-provenance`: 将无条件提供改为按 turn 开关提供，重写候选 Markdown 参数契约、格式校验、原始值约束、主 Agent 可见性和确认后作答流程。
- `session-turn-selection`: 增加最近启动 turn 的 `cite_sources` 布尔镜像及其写入、默认值、转换副本和删除归档语义。
- `session-management`: 会话详情新增非空布尔字段 `cite_sources`，列表仍不携带选择字段。
- `session-message-queue`: 队列条目保存并在接续时恢复 `cite_sources`，旧条目缺省为关闭。
- `system-prompt-rendering`: 增加由代码管理、仅对启用溯源的交互式主 Agent 渲染的 Source Citations 段落，关闭时提示词保持不变。

## Impact

- 后端主要影响 `pkg/handler` 的消息准入与队列适配、`pkg/run` 队列条目、`pkg/turn` 请求与执行上下文、`pkg/agent` 的 root 工具/提示词/台账/合成工具分发，以及 `pkg/prompt` 的条件性提示词渲染。
- 更新 `api/openapi.yaml`、`pkg/model` 与 `pkg/store/mysql` 的会话镜像、删除归档和读取路径；新增一条 `sessions` / `sessions_deleted` 迁移，并同步手写测试 schema。
- 更新 `services/agent/config.example.yaml`、相关运维配置说明及 `docs/web-search.md` 中对旧引用流程的表述；本地 Nacos 等既有配置需要一次性删除旧 Source Citations 段落。
- 前端仓库 `blowball-frontend` 需要配套增加默认关闭的会话开关、发送 `cite_sources` 并从会话详情恢复；该仓库的代码修改不在此后端 repo-local change 的编辑范围内。
- 不改变引用事件的 internal 标记、历史重放、前端 `anchor_mcp:` 卡片解析方式，不新增 SSE 事件或引用副本表。上线前需先应用数据库迁移；后端默认关闭会使未发送新字段的旧客户端不再启用溯源。
