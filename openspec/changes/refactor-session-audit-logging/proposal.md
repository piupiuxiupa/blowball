## Why

现有日志分散在 zap 调试日志、MySQL `llm_raw_log`、业务消息表和工具表中，无法在一次会话视图中完整还原上下文注入、模型轮次、工具执行与性能指标。现有 raw capture 也只有整次调用耗时，缺少 TTFT、生成耗时、吞吐量和缓存读取 token，并且 Redis 记录弹出后写库失败会直接丢失，不适合作为长期审计与回放日志。

## What Changes

- 新增独立的会话审计日志能力，以统一、带版本的 JSONL 事件模型记录 turn、round、step、上下文注入、用户提问、模型回答、工具调用和内部 LLM 调用。
- 记录每次 turn 与 LLM 请求的状态、非敏感有效配置、工具调用次数和 token 用量；记录 LLM 请求开始时间、总时长、首 token 延迟、生成耗时、吞吐量及缓存读取 token。
- 工具参数、工具结果、内部 LLM 调用请求与响应保存全文；不逐 token 或逐 SSE chunk 写日志。
- 新增 `session_logging.backend = local | doris` 配置。省略时默认 `local`，保持日志常开且不要求已有部署立即配置 Doris。
- `local` 后端将每次 turn 写入 `logs/sessions/<user_id>/<session_id>/<trace_id>.jsonl`，不滚动删除正式日志。
- `doris` 后端面向 Doris 4.1.0，以 Redis Streams 作为待写缓冲，由后台 flusher 通过 Stream Load 批量写入一张 append-only 事件宽表。
- **BREAKING**：新产生的 raw LLM 记录不再默认写入 MySQL `llm_raw_log`，而由所选会话日志后端接管；历史表与历史数据保留，不做自动删除或强制回填。
- 明确可靠性合同：日志不得阻塞或失败主 turn；成功进入 Redis Streams 后在 Doris 故障期间保留并重试，按至少一次投递处理；入队前故障、Redis 持久化故障及永久拒绝等剩余丢失窗口必须可观测。
- 保留 `messages`、`tool_calls` 和 `turn_usage` 的业务、安全及生命周期语义，不把它们迁移到本地文件或 Doris。

## Capabilities

### New Capabilities

- `session-audit-logging`: 定义统一会话事件模型、全文采集范围、时间与 token 指标口径、本地/Doris 后端、目录布局、Doris 4.1.0 表结构、批写可靠性、安全边界及正式日志不自动清理的保留策略。

### Modified Capabilities

- `llm-raw-capture`: 保留实发请求、缝合响应与错误的保真捕获要求；将默认写 MySQL、Redis LIST/LPOP 和固定批处理要求迁移到可配置的会话审计日志链路，并将 `llm_raw_log` 定义为保留历史数据的旧存储。

## Impact

- 影响 agent turn 执行、根/子 Agent 循环、Chat Completions 与 Responses 客户端、工具统一派发、上下文/记忆/compaction 注入点及服务启动/关闭 wiring。
- 新增会话日志模型、recorder、本地 JSONL writer、Redis Streams 缓冲与 Doris Stream Load writer；复用现有后台 flush 生命周期，但不复用 LPOP 后丢批次的消费语义。
- 更新 agent 配置示例、Nacos 配置发布说明、Doris 4.1.0 DDL 和运维 runbook；不需要修改 HTTP/gRPC API。
- 新增 Doris 4.1.0、Redis Streams 与本地永久日志的容量、权限、积压和故障监控责任；不引入 Kafka。
