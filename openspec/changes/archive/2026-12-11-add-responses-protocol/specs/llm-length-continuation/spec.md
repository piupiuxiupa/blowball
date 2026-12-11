## ADDED Requirements

### Requirement: Responses 输出截断与预算扩容映射

对 Responses 调用，现有 length continuation 的逻辑输出预算 SHALL 在每次尝试中映射为 `max_output_tokens`：基础值仍为该 turn 解析条目的 `max_completion_tokens`，第 N 次续写尝试仍为基础值加 N 个 expand_step。Responses 因 `max_output_tokens` 产生的 incomplete 终态 SHALL 在进入共享 continuation helper 前归一化为 `finish_reason=length`，使既有扩容、轮次、用量和工具分诊语义复用。

该映射 SHALL NOT 改变 Chat Completions 的现有 `max_tokens` / `max_completion_tokens` 规则。Responses 的实发请求 raw capture SHALL 能逐次观察到扩容后的 `max_output_tokens`，不得只在内部预算对象中增加而未应用于实发请求。

#### Scenario: Responses 续写按既有公式扩大 max_output_tokens

- **WHEN** Responses 条目 max_completion_tokens=8192、expand_step=8192，某轮连续发生两次 max_output_tokens 截断并进入第三次尝试
- **THEN** 三次实发请求的 max_output_tokens 分别为 8192、16384、24576，且该轮仍只计一个 agent round

#### Scenario: Responses 截断保留已有内容

- **WHEN** Responses 第一次尝试已有正文后因 max_output_tokens 变为 incomplete，下一次扩容尝试正常完成
- **THEN** 共享 continuation 路径保留并累计第一次正文，终态和用量语义与既有 length 续写一致

#### Scenario: Chat 映射保持不变

- **WHEN** 同一续写逻辑由 chat_completions 模型触发
- **THEN** 请求仍按既有 thinking/非 thinking 家族规则发送 max_completion_tokens 或 max_tokens，不新增 max_output_tokens
