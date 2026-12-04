# turn-artifact-format-selection Specification

## Purpose

定义按消息请求选择条件性产物格式的契约：封闭枚举在准入阶段校验，立即/排队执行保持当轮选择；真实用户消息保持原文，最新 cache-only current_status 在其后携带条件性偏好，且不改变产物收集机制。

## Requirements

### Requirement: 消息请求接受当轮产物格式偏好

`POST /api/v1/sessions/{session_id}/messages` SHALL 接受可选 `output_format`，其封闭取值为 `auto | html | docx | pptx | pdf | xlsx | md`。字段缺省、空字符串或 `auto` SHALL 等价于自动选择；具体值 SHALL 分别对应 `.html`、`.docx`、`.pptx`、`.pdf`、`.xlsx`、`.md`。系统 SHALL NOT 要求前端使用 `excel`、`markdown`、`ppt` 或 `powerpoint` 别名；UI 的 PPT 选择 SHALL 使用 canonical 值 `pptx`。

非法的非空取值 SHALL 在任何队列写入、附件 claim、turn 执行或 LLM 调用之前返回 HTTP 400 `INVALID_OUTPUT_FORMAT`，且不得改变会话消息或队列状态。`output_format` SHALL 按 turn 独立解析，不得从上一 turn 或会话级配置继承具体格式。

#### Scenario: 缺省与 auto 等价

- **WHEN** 两个请求分别省略 `output_format` 和携带 `output_format:"auto"`
- **THEN** 两者都得到自动格式选择语义
- **AND** 两者的最新 current_status 均不包含具体格式偏好块

#### Scenario: 支持的格式映射到真实扩展名

- **WHEN** 请求分别携带 `html`、`docx`、`pptx`、`pdf`、`xlsx`、`md`
- **THEN** 当轮格式偏好分别指示主要最终产物使用 `.html`、`.docx`、`.pptx`、`.pdf`、`.xlsx`、`.md`

#### Scenario: 非法格式在准入阶段拒绝

- **WHEN** 请求携带 `exe`、`ppt`、`powerpoint` 或其他集合外非空值
- **THEN** 系统返回 HTTP 400，错误码为 `INVALID_OUTPUT_FORMAT`
- **AND** 消息未入队、附件未被 claim、turn 未执行、未发生 LLM 调用

#### Scenario: 相邻 turn 使用不同格式

- **WHEN** 同一会话的第一条消息选择 `docx`，后续消息选择 `pptx`
- **THEN** 第一轮的最新状态只携带 docx 偏好，第二轮的最新状态只携带 pptx 偏好
- **AND** 第二轮不会继承第一轮的 docx 选择

### Requirement: 格式偏好只在既有产物生成条件成立时生效

系统 SHALL 继续依据 Document Output Strategy 判断当前回复是否需要生成产物。`output_format` 是条件性格式约束，SHALL NOT 单独触发文件生成，也 SHALL NOT 把普通问答、澄清、闲聊或简单计算转化为文档任务。

具体 UI 选择与同一请求内容中的其他格式暗示冲突时，主要最终产物 SHALL 以经过校验的当前 turn UI 选择为准；缺省或 `auto` 时 SHALL 允许模型结合用户自然语言要求和内容自主选择格式，不再固定为 HTML。

#### Scenario: 文档请求应用所选格式

- **WHEN** 用户请求生成一份演示文稿且 `output_format:"pptx"`
- **THEN** 既有 Document Output Strategy 判断需要产物
- **AND** 主要最终产物受到最新 current_status 中 pptx 偏好的约束

#### Scenario: 普通问答不被格式选项强制转成文件

- **WHEN** 用户只询问“2+2 等于多少”且 `output_format:"pdf"`
- **THEN** 格式偏好仍被保留为最新状态中的条件性指令
- **AND** 系统提示词仍将其归类为不应生成文档的普通问答，而不是因为 pdf 选项强制生成文件

#### Scenario: 自动模式尊重内容中的明确格式

- **WHEN** 用户内容明确要求 Markdown 且请求省略 `output_format` 或选择 `auto`
- **THEN** 系统允许主要最终产物使用 `.md`
- **AND** 不再应用“只有显式 output_format 为 md 才能使用 Markdown”或“默认 HTML”的规则

### Requirement: 格式指令并入真实用户消息后的最新 current_status

对具体 `output_format`，系统 SHALL 在真实当前用户消息之后构造最新 cache-only `current_status` synthetic user 消息，并在同一消息的 `</current_status>` 之后追加服务端渲染的受控 `artifact_output_preference` 块。该块至少包含 `scope: current_turn`、canonical format、对应 extension 和 `apply_only_when_an_artifact_is_otherwise_needed: true`。格式块 SHALL NOT 成为独立 synthetic 消息，也 SHALL NOT 拼入真实用户消息的模型文本或 canonical content。

真实用户消息 SHALL 保持既有构造语义：存在 `LLMContextPrefix` 时为 prefix、原始 content，图片仍按当前 turn 规则内联；其后的 latest current_status 才携带运行时状态和具体格式块。`auto` 或空值 SHALL NOT 在最新状态中追加具体格式块。

只有最新 `current_status` 中的具体格式块 SHALL 作为当前有效选择。旧状态及其格式块 MAY 随 cache-only 状态日志逐 byte 回放，但 SHALL NOT 被继承为当前选择；最新状态没有格式块 SHALL 明确表示 `auto`，即使旧状态包含具体格式。compaction 重建最新状态时 SHALL 保留当前 turn 的已解析具体格式，不得从被压缩的旧状态或用户文本反解析。

MySQL 用户消息、Redis canonical history、标题生成、memory recall/capture、真实用户消息内容及 durable 历史重建 SHALL 继续使用未修改的原始 `content`。格式块只存在于 cache-only runtime-status 内容和实际 LLM 请求捕获中。完整请求预算、current-status 保守测量和 compaction 状态开销预留 SHALL 覆盖实际格式块，并使用与最终请求一致的消息顺序。

#### Scenario: 真实用户输入与运行时状态分离

- **WHEN** 用户 content 为“生成季度报告”且选择 `docx`
- **THEN** 第一条真实用户模型消息不包含格式块
- **AND** 紧随其后的最新 current_status 用户消息同时包含状态与 current-turn docx 格式块
- **AND** MySQL/Redis canonical 用户行、标题与记忆路径只接收“生成季度报告”

#### Scenario: scheduled prefix 保持在真实用户消息中

- **WHEN** 一个 turn 同时具有 `LLMContextPrefix`、原始 content 和具体格式偏好
- **THEN** 真实用户消息按 prefix、content 的既有顺序构造，图片语义不变
- **AND** 最新 current_status 位于该真实用户消息之后并携带格式块
- **AND** prefix 不被移入状态或持久化用户原文

#### Scenario: 历史状态中的偏好不会覆盖最新 auto

- **WHEN** 带 docx 偏好的 turn 完成，其状态随 Redis 命中回放，后续请求选择 `auto`
- **THEN** 旧 current_status 可按原字节保留 docx 块作为历史状态
- **AND** 后续最新 current_status 不包含具体格式块并表示 auto
- **AND** 系统不继承旧 docx 选择，Redis miss 时也得到相同的当前格式语义

#### Scenario: compaction 后保留当轮选择

- **WHEN** 携带具体 pptx 偏好的 turn 发生 mid-turn 或 preflight compaction
- **THEN** 旧状态按既有规则清理，压缩输入不包含 synthetic 状态
- **AND** 重建的最新 current_status 仍携带同一个 pptx 偏好
- **AND** 真实用户消息与格式块均不重复、不交换位置

#### Scenario: 格式块计入保守请求预算

- **WHEN** 最新 current_status 携带非空格式块并进行完整请求预算估算或 compaction 候选规划
- **THEN** 测量消息和状态开销包含该格式块
- **AND** 最终估算使用真实用户消息在前、最新状态在后的实际请求顺序

### Requirement: 格式偏好约束主要最终产物而非所有文件

具体格式偏好 SHALL 约束本轮由 Document Output Strategy 选择格式的主要最终产物，SHALL NOT 要求临时脚本、中间文件、数据文件或其他辅助文件改用同一扩展名。现有最终回复产物链接、版本快照、预览和下载行为 SHALL 保持不变；turn 末检测 SHALL 增加 `artifact-format-enforcement` 定义的先校验/必要纠正、后最终化步骤。

系统提示词 SHALL 要求生成真实的所选格式，不得仅通过修改扩展名冒充目标格式；无法利用现有工具生成所选格式时 SHALL 说明限制而非静默改用另一格式。对具体格式且 Document Output Strategy 判定需要产物的 turn，后端 SHALL 至少校验有效 workspace 链接、常规非空文件和目标扩展名，并最多执行一次受控纠正；普通问答、澄清和闲聊仍不得仅因格式选项被强制生成文件。后端校验 SHALL NOT 被解释为内容真实性验证或确定性格式转换。

#### Scenario: 辅助脚本不受产物格式约束

- **WHEN** agent 为生成 pptx 产物在 `tmp/` 中使用 Python 脚本
- **THEN** pptx 偏好只约束主要最终产物
- **AND** 临时脚本仍遵循既有 `tmp/` 与清理约定

#### Scenario: 产物收集机制复用现有链接归因

- **WHEN** agent 生成所选格式文件并在最终回复中使用既有 workspace 产物链接
- **THEN** 系统沿用现有 artifact 检测和版本快照流程
- **AND** 不因新增 output_format 建立第二套产物记录

#### Scenario: 文档任务缺失所选格式时工程兜底

- **WHEN** Document Output Strategy 判定当前 turn 需要产物，用户选择 docx，但最终候选没有有效 .docx 文件
- **THEN** 系统按 artifact-format-enforcement 进入一次受控纠正；纠正后仍缺失时以 artifact_format_mismatch 明确失败

#### Scenario: 普通问答仍不强制生成文件

- **WHEN** 用户只询问“2+2 等于多少”并选择 pdf，最终回复没有产物链接，按需意图判定为 needs_artifact=false
- **THEN** turn 正常完成，不生成 PDF，也不因 output_format 单独触发文件生成
