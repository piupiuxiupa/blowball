## MODIFIED Requirements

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
