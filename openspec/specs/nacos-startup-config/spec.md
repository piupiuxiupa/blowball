# nacos-startup-config Specification

## Purpose

定义 API、Agent、Scheduler 和 API seed 的可选 Nacos 启动配置来源、环境 bootstrap、单次获取与重启生效边界、严格 YAML 校验、失败不回退及敏感信息保护。

## Requirements

### Requirement: Explicit startup configuration source selection

`blowball-api`、`blowball-agent` 与 `blowball-scheduler` SHALL 支持本地文件和 Nacos 两种互斥的启动配置来源。仅当 `BLOWBALL_NACOS_ENABLED=true` 时 SHALL 使用 Nacos；未设置或为 `false` 时 SHALL 继续使用 `-f/--config` 指定的本地文件及现有默认路径。非空且无法解析为布尔值的启用参数 SHALL 导致启动失败，SHALL NOT 被当作本地模式忽略。

#### Scenario: 默认继续使用本地文件
- **WHEN** 未设置 `BLOWBALL_NACOS_ENABLED`，服务以 `-f /etc/blowball/api.yaml` 启动
- **THEN** 服务从该文件读取配置，不创建 Nacos 客户端，现有启动行为不变

#### Scenario: 显式启用 Nacos
- **WHEN** `BLOWBALL_NACOS_ENABLED=true` 且 bootstrap 参数有效
- **THEN** 服务仅从对应 Nacos Data ID 获取业务配置，不读取 `-f/--config` 指向的业务配置内容

#### Scenario: 启用参数拼写或取值错误
- **WHEN** `BLOWBALL_NACOS_ENABLED` 被设为非布尔值
- **THEN** 启动失败并指出该环境变量无效，不退回本地文件模式

### Requirement: Nacos bootstrap configuration

Nacos 模式 SHALL 通过本地环境变量接收 server 地址、scheme、context path、namespace、group、Data ID、可选用户名/密码和获取超时。启用时 server 地址 SHALL 必填，scheme SHALL 仅允许 `http` 或 `https`，超时 SHALL 为正数。group SHALL 默认 `BLOWBALL`，context path SHALL 默认 `/nacos`，namespace 空值 SHALL 表示 public，获取超时 SHALL 默认 `10s`。

未显式设置 `BLOWBALL_NACOS_DATA_ID` 时，api、agent、scheduler SHALL 分别使用 `blowball-api.yaml`、`blowball-agent.yaml`、`blowball-scheduler.yaml`；显式 Data ID SHALL 覆盖对应默认值。

#### Scenario: 使用服务默认 Data ID
- **WHEN** 三个服务分别在未覆盖 Data ID 的情况下以 Nacos 模式启动
- **THEN** api 获取 `blowball-api.yaml`，agent 获取 `blowball-agent.yaml`，scheduler 获取 `blowball-scheduler.yaml`，group 均为 `BLOWBALL`

#### Scenario: 缺少 server 地址
- **WHEN** Nacos 已启用但未配置 server 地址
- **THEN** 启动在创建业务依赖前失败，并指出缺少的 bootstrap 参数

#### Scenario: 覆盖 Data ID 和 namespace
- **WHEN** 操作员为 agent 显式配置 namespace、group 和 Data ID
- **THEN** agent 使用这些值获取配置，不使用默认 public namespace 或默认 Data ID

### Requirement: Single startup fetch with restart-only updates

每次服务启动 SHALL 对所选 Nacos Data ID 执行一次完整配置获取，成功后 SHALL NOT 注册 `ListenConfig` 或其他配置监听。运行中的进程 SHALL NOT 因 Nacos 后续发布而重新读取或应用配置；后续版本 SHALL 仅在下一次进程启动时获取并生效。

#### Scenario: 运行期间修改 Nacos 不影响当前进程
- **WHEN** 服务已从 Nacos 成功启动后，操作员修改同一 Data ID
- **THEN** 当前进程继续使用启动时加载的完整配置，不调用配置监听或运行时重建

#### Scenario: 重启后取得新版本
- **WHEN** 操作员修改 Data ID 后重启对应服务
- **THEN** 新进程重新获取该 Data ID，并在校验通过后使用新版本启动

### Requirement: Existing YAML semantics for Nacos content

Nacos 内容 SHALL 是与对应本地文件相同格式的完整角色专属 YAML。其加载 SHALL 复用现有的 `${ENV_VAR}` 展开、默认值、严格未知字段拒绝、角色归属校验、移除字段迁移提示和必填项校验；SHALL NOT 为 Nacos 建立另一套业务配置 schema 或绕过校验。

#### Scenario: 远程配置继续展开服务环境变量
- **WHEN** Nacos YAML 包含 `${JWT_SECRET}` 且服务环境提供该变量
- **THEN** 该值由读取配置的服务进程展开，并继续执行现有校验

#### Scenario: 远程配置包含其他角色独占段落
- **WHEN** api 的 Nacos YAML 包含 agent 独占的 `agents:` 段
- **THEN** api 启动失败，错误与本地文件模式一样指出该段属于 agent

#### Scenario: 远程配置包含未知字段
- **WHEN** scheduler 的 Nacos YAML 包含 schema 之外的 key
- **THEN** scheduler 启动失败并指出未知 key，不静默忽略

### Requirement: Fail-fast Nacos acquisition and validation

Nacos 模式下，bootstrap 错误、连接或认证失败、获取超时、SDK 错误、空远程内容以及任何解析或校验错误 SHALL 使本次服务启动或配置加载命令失败。系统 SHALL NOT 自动读取最近成功快照，SHALL NOT 回退到 `-f/--config` 的业务配置，也 SHALL NOT 在取得一份完整有效配置前继续初始化数据存储、监听器或任务执行组件。

#### Scenario: Nacos 不可用时不回退本地配置
- **WHEN** Nacos 已启用但连接失败，同时 `-f` 路径存在一份可用 YAML
- **THEN** 启动失败，不读取该本地 YAML 作为替代配置

#### Scenario: Data ID 返回空内容
- **WHEN** Nacos 对目标 Data ID 返回空字符串且没有可用配置内容
- **THEN** 启动失败并标识远程来源，不以空配置继续启动

#### Scenario: 远程配置校验失败
- **WHEN** Nacos 成功返回 YAML 但业务校验失败
- **THEN** 启动失败，旧本地文件或任何缓存均不参与本次配置选择

### Requirement: Consistent configuration loading entry points

正常服务启动与需要加载主服务配置的 `blowball-api seed` SHALL 使用相同的来源选择、bootstrap、Nacos 获取和解析规则。任何入口 SHALL NOT 在 Nacos 模式下静默改用另一份本地业务配置。

#### Scenario: seed 使用 api 的 Nacos 配置
- **WHEN** 操作员在 `BLOWBALL_NACOS_ENABLED=true` 的环境执行 `blowball-api seed`
- **THEN** seed 使用 api 对应的 Nacos Data ID 和 api 角色校验，与正常 api 启动使用同一配置来源

#### Scenario: seed 保持本地兼容
- **WHEN** 未启用 Nacos 并执行带 `-f` 的 seed 命令
- **THEN** seed 按现有本地文件规则加载配置

### Requirement: Configuration source errors and logs protect secrets

系统 SHALL 在错误或可安全记录的启动信息中提供足以定位来源的描述，包括本地路径或 Nacos namespace/group/Data ID；SHALL NOT 输出 Nacos 密码、原始远程 YAML、环境展开后的 YAML 或配置中的密钥值。

#### Scenario: 远程校验错误不包含敏感内容
- **WHEN** 含数据库密码或 JWT secret 的 Nacos YAML 校验失败
- **THEN** 返回错误包含远程来源和具体校验原因，但不包含密码、secret 或完整配置内容

#### Scenario: 多行类型错误不泄漏展开后的密钥
- **WHEN** api、agent 或 scheduler 解析含内嵌反引号的多行 YAML 值时发生类型错误
- **THEN** 返回错误保留来源和类型错误原因，但不包含原始值、环境展开后的密钥或未脱敏的错误链

#### Scenario: Nacos 认证失败不泄漏凭据
- **WHEN** Nacos 用户名或密码错误导致获取失败
- **THEN** 错误指出获取或认证失败及目标来源，但不记录密码

#### Scenario: 复合映射键错误不泄漏未加引号的值
- **WHEN** Nacos YAML 的复合映射键包含环境展开后的数值或布尔值并导致 `invalid map key` 错误
- **THEN** 返回错误保留来源及错误类别，但不包含复合键的原始值表示或未脱敏的错误链

#### Scenario: 认证响应的额外 token 字节不进入标准日志
- **WHEN** HTTP/1.1 认证服务端或代理在声明的 `Content-Length` 之外发送含 token 的额外字节
- **THEN** 启动认证连接不进入空闲复用状态，额外字节不通过标准库日志输出，且不改变进程全局日志设置

### Requirement: Scope limited to YAML-configured services

本能力 SHALL 仅覆盖 `blowball-api`、`blowball-agent` 与 `blowball-scheduler`。`officevers` SHALL 保持现有 flags/env 配置方式，本变更 SHALL NOT 为其增加 Nacos 启动依赖。

#### Scenario: officevers 不启用 Nacos 配置加载
- **WHEN** officevers 按现有 flags/env 启动
- **THEN** 其配置解析和启动行为不变，不创建 Nacos 客户端
