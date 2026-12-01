## MODIFIED Requirements

### Requirement: 续写配置

系统 SHALL 支持数据库模型目录逐条目配置续写参数 `length_continue_expand_step` 与 `length_continue_max_retries`，分别对应既有 `expand_step`（int，启用后缺省 8192）和 `max_retries`（int，启用后缺省 3）语义。条目两个字段全零 SHALL 对该条目禁用续写；任一字段非零即对该条目启用，零值兄弟字段在启用后取缺省。负值 SHALL 使对应服务的启动模型快照校验失败。配置文件中的 `openai.models[].length_continue` 不再接受，顶层全局块 `openai.length_continue` SHALL 继续被拒绝（见 per-request-model-selection 的残留拒绝需求）。运行中修改数据库续写参数 SHALL 遵循 database-backed-model-catalog 的重启生效规则。

#### Scenario: 缺省禁用

- **WHEN** 某数据库目录条目的两个续写参数均为 0
- **THEN** 该条目的续写能力禁用，`length` 行为与改动前一致

#### Scenario: 部分配置补默认

- **WHEN** 某条目 `length_continue_expand_step` 为 4096、`length_continue_max_retries` 为 0
- **THEN** 该条目续写启用且 `max_retries` 取缺省 3

#### Scenario: 非法值拒绝加载

- **WHEN** 某条目任一续写参数为负数
- **THEN** 对应 API 或 Agent 的启动模型快照校验失败，服务不就绪

#### Scenario: 条目间配置互不串扰

- **WHEN** 条目 A 配置步长 4096、最多 1 次续写，条目 B 配置步长 16384、续写次数为 0
- **THEN** 选择 A 的 turn 扩容步长 4096、最多 1 次续写；选择 B 的 turn 扩容步长 16384、最多 3 次续写（缺省）
