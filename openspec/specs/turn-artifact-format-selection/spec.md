# turn-artifact-format-selection Specification

## Purpose

定义按消息请求选择条件性产物格式的契约：封闭枚举在准入阶段校验，立即/排队执行保持当轮选择，仅当前模型输入携带指令，不污染持久化用户原文或改变产物收集机制。

## Requirements

### Requirement: 消息请求接受当轮产物格式偏好

`POST /api/v1/sessions/{session_id}/messages` SHALL 接受可选 `output_format`，其封闭取值为 `auto | html | docx | pdf | xlsx | md`。字段缺省、空字符串或 `auto` SHALL 等价于自动选择；具体值 SHALL 分别对应 `.html`、`.docx`、`.pdf`、`.xlsx`、`.md`。系统 SHALL NOT 要求前端使用 `excel` 或 `markdown` 别名。

非法的非空取值 SHALL 在任何队列写入、附件 claim、turn 执行或 LLM 调用之前返回 HTTP 400 `INVALID_OUTPUT_FORMAT`，且不得改变会话消息或队列状态。`output_format` SHALL 按 turn 独立解析，不得从上一 turn 或会话级配置继承具体格式。

#### Scenario: 缺省与 auto 等价

- **WHEN** 两个请求分别省略 `output_format` 和携带 `output_format:"auto"`
- **THEN** 两者都得到自动格式选择语义
- **AND** 系统均不向模型用户消息追加具体格式偏好块

#### Scenario: 支持的格式映射到真实扩展名

- **WHEN** 请求分别携带 `html`、`docx`、`pdf`、`xlsx`、`md`
- **THEN** 当轮格式偏好分别指示主要最终产物使用 `.html`、`.docx`、`.pdf`、`.xlsx`、`.md`

#### Scenario: 非法格式在准入阶段拒绝

- **WHEN** 请求携带 `output_format:"exe"` 或其他集合外非空值
- **THEN** 系统返回 HTTP 400，错误码为 `INVALID_OUTPUT_FORMAT`
- **AND** 消息未入队、附件未被 claim、turn 未执行、未发生 LLM 调用

#### Scenario: 相邻 turn 使用不同格式

- **WHEN** 同一会话的第一条消息选择 `docx`，后续消息选择 `pdf`
- **THEN** 第一轮只携带 docx 偏好，第二轮只携带 pdf 偏好
- **AND** 第二轮不会继承第一轮的 docx 选择

### Requirement: 格式偏好只在既有产物生成条件成立时生效

系统 SHALL 继续依据 Document Output Strategy 判断当前回复是否需要生成产物。`output_format` 是条件性格式约束，SHALL NOT 单独触发文件生成，也 SHALL NOT 把普通问答、澄清、闲聊或简单计算转化为文档任务。

具体 UI 选择与同一请求内容中的其他格式暗示冲突时，主要最终产物 SHALL 以经过校验的当前 turn UI 选择为准；缺省或 `auto` 时 SHALL 允许模型结合用户自然语言要求和内容自主选择格式，不再固定为 HTML。

#### Scenario: 文档请求应用所选格式

- **WHEN** 用户请求生成一份报告且 `output_format:"docx"`
- **THEN** 既有 Document Output Strategy 判断需要产物
- **AND** 主要最终产物受到当轮 docx 偏好约束

#### Scenario: 普通问答不被格式选项强制转成文件

- **WHEN** 用户只询问“2+2 等于多少”且 `output_format:"pdf"`
- **THEN** 格式偏好仍被保留为条件性指令
- **AND** 系统提示词仍将其归类为不应生成文档的普通问答，而不是因为 pdf 选项强制生成文件

#### Scenario: 自动模式尊重内容中的明确格式

- **WHEN** 用户内容明确要求 Markdown 且请求省略 `output_format` 或选择 `auto`
- **THEN** 系统允许主要最终产物使用 `.md`
- **AND** 不再应用“只有显式 output_format 为 md 才能使用 Markdown”或“默认 HTML”的规则

### Requirement: 格式指令仅进入当前模型用户消息

对具体 `output_format`，系统 SHALL 在当前 turn 的模型可见用户消息末尾追加由服务端渲染的受控格式块，至少包含 `scope: current_turn`、canonical format 和 `apply_only_when_an_artifact_is_otherwise_needed: true`。存在 `LLMContextPrefix` 时，顺序 SHALL 为 prefix、原始 content、格式块。`auto` 或空值 SHALL NOT 追加该块。

MySQL 用户消息、Redis canonical history、标题生成、memory recall/capture、真实用户消息内容及后续历史重建 SHALL 继续使用未修改的原始 `content`。格式块 SHALL NOT 成为独立 synthetic 消息、runtime status 或真实用户消息的一部分。完整请求预算 SHALL 像其他当前用户内容一样覆盖实际追加的格式块。

#### Scenario: 模型输入与持久化原文分离

- **WHEN** 用户 content 为“生成季度报告”且选择 `docx`
- **THEN** 当前模型用户消息包含原始 content 和 current-turn docx 格式块
- **AND** MySQL/Redis 中的用户行只包含“生成季度报告”
- **AND** 标题与记忆路径只接收原始 content

#### Scenario: 格式块与 scheduled prefix 顺序稳定

- **WHEN** 一个 turn 同时具有 `LLMContextPrefix`、原始 content 和具体格式偏好
- **THEN** 模型消息按 prefix、content、格式块的顺序构造
- **AND** prefix 与 content 的既有语义不变

#### Scenario: 历史回放不重复旧格式偏好

- **WHEN** 带具体格式的 turn 完成，后续请求选择 `auto`
- **THEN** 后续模型消息不会从历史用户行重建上一份格式块
- **AND** 后续请求不追加上一轮的具体格式

#### Scenario: 格式块计入请求预算

- **WHEN** 当前 turn 追加了非空格式块并进行完整请求预算估算
- **THEN** 估算输入包含该格式块所在的真实模型用户消息

### Requirement: 格式偏好约束主要最终产物而非所有文件

具体格式偏好 SHALL 约束本轮由 Document Output Strategy 选择格式的主要最终产物，SHALL NOT 要求临时脚本、中间文件、数据文件或其他辅助文件改用同一扩展名。现有最终回复产物链接、turn 末检测、版本快照和下载行为 SHALL 保持不变。

系统提示词 SHALL 要求生成真实的所选格式，不得仅通过修改扩展名冒充目标格式；无法利用现有工具生成所选格式时 SHALL 说明限制而非静默改用另一格式。本能力 SHALL NOT 要求后端对最终产物执行确定性格式转换、扩展名验证或自动重试。

#### Scenario: 辅助脚本不受产物格式约束

- **WHEN** agent 为生成 xlsx 产物在 `tmp/` 中使用 Python 脚本
- **THEN** xlsx 偏好只约束主要最终产物
- **AND** 临时脚本仍遵循既有 `tmp/` 与清理约定

#### Scenario: 产物收集机制不变

- **WHEN** agent 生成所选格式文件并在最终回复中使用既有 workspace 产物链接
- **THEN** 系统沿用现有 artifact 检测和版本快照流程
- **AND** 不因新增 output_format 建立第二套产物记录
