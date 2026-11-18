## Context

`blowball-api` 与 `blowball-agent` 通过 `pkg/boot.Setup` 调用 `pkg/config.Load`，Scheduler 通过其私有 `services/scheduler/internal/config.Load`，两者都从本地路径读取 YAML。现有加载器同时承担文件 I/O、`${ENV_VAR}` 展开、YAML 解码、默认值与校验。配置完成加载后，各服务立即初始化 logger、数据存储、RPC 和其他依赖。

本变更只替换启动时的配置内容来源，不改变运行时装配方式。Nacos 官方 Go SDK v2 已确认可用，设计以 `github.com/nacos-group/nacos-sdk-go/v2` v2.3.6 为基线。API 与 Agent 仍有双份共享字段必须一致，且单进程无法验证另一服务的配置。

## Goals / Non-Goals

**Goals:**

- 为 api、agent、scheduler 提供显式启用的 Nacos 启动配置来源。
- 本地 `-f/--config` 模式及现有 YAML 业务 schema 完全兼容。
- 文件与 Nacos 内容复用相同的展开、解析、默认值和校验路径。
- 启动时只获取一次远程配置，并通过进程重启取得后续版本。
- Nacos 或远程配置错误时快速失败，错误可定位且不泄漏敏感内容。
- `blowball-api seed` 与正常服务启动使用一致的配置来源。

**Non-Goals:**

- 不注册 `ListenConfig`，不做热更新、配置版本推送或运行时依赖重建。
- 不读取本地最近成功快照，不在 Nacos 失败时自动回退本地业务配置。
- 不引入公共 Data ID、跨 Data ID merge、共享字段事务发布或跨服务一致性检查。
- 不改变 `officevers` 的 flags/env 配置方式。
- 不增加 HTTP/OpenAPI、gRPC、数据库 schema 或配置管理 API。
- 不在第一阶段支持多个 Nacos Server 地址；集群寻址由 DNS、负载均衡或虚拟 IP 承担。

## Decisions

### 1. 使用显式环境变量选择配置来源

使用 `BLOWBALL_NACOS_ENABLED=true` 显式启用 Nacos。未设置或为 `false` 时保持本地文件模式；设置但无法解析为布尔值时启动失败，避免因拼写错误意外回退到本地文件。

Nacos 模式下 `-f/--config` 不参与业务配置读取，也不作为故障回退。这样默认参数 `config.yaml` 不会与 Nacos 形成含糊的优先级，运行中的配置来源始终唯一。

| 环境变量 | 语义 |
| --- | --- |
| `BLOWBALL_NACOS_ENABLED` | 是否启用 Nacos；默认 `false` |
| `BLOWBALL_NACOS_SERVER_ADDR` | 单个 Nacos `host:port`；启用时必填 |
| `BLOWBALL_NACOS_SCHEME` | `http`（默认）或 `https` |
| `BLOWBALL_NACOS_CONTEXT_PATH` | Nacos context path；默认 `/nacos` |
| `BLOWBALL_NACOS_NAMESPACE_ID` | namespace ID；空值表示 public |
| `BLOWBALL_NACOS_GROUP` | group；默认 `BLOWBALL` |
| `BLOWBALL_NACOS_DATA_ID` | 可选覆盖值；默认由服务角色决定 |
| `BLOWBALL_NACOS_USERNAME` / `BLOWBALL_NACOS_PASSWORD` | 可选 Nacos 用户名/密码认证 |
| `BLOWBALL_NACOS_TIMEOUT` | 启动获取超时；默认 `10s`，必须为正数 |

备选方案是向现有业务 YAML 增加 `nacos:` 段，但这会产生“先读取业务配置才能找到配置来源”的递归依赖，也会让三个配置 schema 携带 bootstrap 字段，因此不采用。

### 2. 共享来源包只负责取得字节，不负责业务解析

新增根级 `pkg/configsource`，供 api、agent、scheduler 共用，避免 Scheduler 导入其他服务的 `internal/`。该包负责：

- 解析并校验上述 bootstrap 环境变量。
- 本地模式下读取指定文件。
- Nacos 模式下构造 SDK `ConfigClient`，通过一次 `GetConfig` 获取内容，并在获取结束后关闭客户端。
- 返回配置字节及可安全记录的来源描述，例如文件路径或 `nacos:<namespace>/<group>/<data_id>`。
- 通过面向 SDK 的窄接口隔离外部客户端，以便单元测试伪造成功、空内容、超时与错误。

该包 SHALL NOT 导入 `pkg/config` 或 Scheduler 配置包，也不理解 YAML 字段。Nacos 调用使用 SDK client timeout 限定获取请求等待时间，不增加应用层后台重试或监听 goroutine；认证、初始 gRPC 建连和关闭使用 SDK 自身生命周期，client timeout 不是端到端墙钟时限。

SDK v2.3.6 的 `DisableUseSnapShot` 只阻止故障时读取快照，仍会尝试写入快照，并优先探测 failover 文件。因此同时关闭快照回退并把 cache/log 路径指向不可作为配置目录的 null device，阻断配置落盘和旧 failover 读取；SDK 原始日志使用 no-op logger，避免写缓存失败时打印完整内容。HTTPS 认证使用系统信任根并拒绝所有重定向，gRPC 显式启用 TLS 并保留证书验证；不使用无 CA 时跳过验证的 SDK HTTP TLS helper。SDK 的 SecurityProxy 会忽略 HTTP 登录错误，因此配置用户名后在创建客户端前用受控 HTTP agent 校验一次登录，初始 SDK 登录复用该成功响应；后续认证失败同样必须传播，不能因 gRPC 放行而继续。gRPC 使用 server port +1000，部署方须同时提供认证 HTTP 与配置 gRPC 端口的 TLS 和系统 CA 信任。

启动认证 HTTP Transport 禁用 keep-alive，防止异常 HTTP/1.1 响应在声明的 `Content-Length` 之后发送的 token 字节被标准库空闲连接读取循环记录。此边界不依赖 SDK no-op logger，不关闭或修改进程的全局日志输出。

### 3. 将现有 Load 拆为文件兼容包装与内容解析

`pkg/config` 增加面向字节内容的解析入口，参数包含内容、来源描述和 api/agent 角色。原 `Load(path, role)` 保留为“读文件 + 调用解析入口”的兼容包装，现有测试和文件模式调用不需要改变语义。

Scheduler 的私有配置包采用相同拆分。`pkg/boot.Setup`、api 的 seed 流程和 Scheduler 启动流程先通过 `pkg/configsource` 获取内容，再调用各自的解析入口。默认 Data ID 由调用方按角色提供：

- api：`blowball-api.yaml`
- agent：`blowball-agent.yaml`
- scheduler：`blowball-scheduler.yaml`

备选方案是把 Nacos 内容写入临时文件后调用原 `Load`，但这会引入敏感配置落盘、文件清理和来源错误信息不准确的问题，因此不采用。

### 4. 远程内容沿用现有 YAML 和环境展开

Nacos Data ID 中保存当前服务完整 YAML，而不是公共片段。`${ENV_VAR}` 仍在读取该配置的服务进程内展开，因此部署方可继续把数据库密码、JWT secret 等留在服务环境变量中，也可按自身 Nacos 权限策略直接存放远程值。

现有默认值、严格未知字段拒绝、角色独占段落检查和移除字段迁移提示都在同一解析路径执行。API/Agent 双份共享字段的一致性仍是部署契约；单独重启一个服务前，发布者必须确认另一方配置及重启计划。

### 5. 启动失败，不自动降级

以下情况均终止本次启动或 seed 命令，不继续初始化数据存储、监听器或任务执行组件：

- bootstrap 环境变量无效或缺少必填项；
- Nacos 连接、认证、获取超时或返回错误；
- 远程内容为空（包括 Data ID 不存在时 SDK 返回的空字符串）；
- 环境展开、YAML 解码或业务校验失败。

错误包含来源描述和可安全输出的底层错误原因，但不包含用户名、密码、完整 Data ID 内容或展开后的 YAML。SDK 原始响应和错误可能回显凭据或内容，因此将其归类为认证/授权失败、超时或 SDK 连接/获取失败，不保留不安全错误链；内容解析错误移除 YAML 类型错误和值引用片段，覆盖多行值与内嵌反引号，不能仅依赖引号扫描。启动日志可以记录非敏感来源和 Data ID，便于确认重启后实际取得的配置。

YAML 的 `invalid map key:` 诊断包含复合键的完整值表示，其中数字和布尔值没有引号；共享脱敏函数移除该诊断后的完整值表示，只保留错误类别和外层来源描述。

显式 fail-fast 比最近成功快照更简单，也避免操作员修改 Nacos 后，服务因回退而静默使用旧版本。需要回滚时由操作员显式关闭 Nacos 并重启到受控的本地文件版本。

### 6. 只获取一次，重启生效

一次服务启动或一次 seed 执行只解析一份完整配置。获取成功后不调用 `ListenConfig`，没有配置回调、原子快照或运行时应用阶段。Nacos 中后续修改不会影响已运行进程，只有下一次进程启动或命令执行才会重新获取。

### 7. 固定 SDK 版本并限制依赖边界

直接依赖 `github.com/nacos-group/nacos-sdk-go/v2` v2.3.6，由根 `go.mod`/`go.sum` 管理。独立审查发现的关闭/在途重连竞态经实际二进制及 RED→GREEN 回归验证；经用户选择，根模块显式 `replace` 到 `third_party/nacos-sdk-go` 的 v2.3.6 本地生命周期补丁。补丁仅同步 shutdown/连接安装、取消并等待在途 transport/worker、修复取消后的通知阻塞与 abandonment 标记竞态；来源与业务行为仍由 `pkg/configsource` 实现，详见本地模块的 `README.blowball.md`。只有 `pkg/configsource` 导入 Nacos SDK；业务配置、服务装配和领域代码不接触 SDK 类型。所有 Docker builder 依赖层需复制此本地模块，`officevers` 仅为解析共享 go.mod 而复制，运行时不导入或启用 Nacos。

## Risks / Trade-offs

- [Nacos 成为启动依赖，故障会阻止服务或 seed 启动] → 明确记录 fail-fast 语义；保留通过显式关闭 Nacos、使用本地文件重启的人工回滚路径。
- [操作员误以为保存 Nacos 后运行中服务已生效] → 文档明确“重启生效”，启动日志记录来源；本变更不注册监听，避免部分字段偶然变化。
- [API 与 Agent 分别发布和重启导致共享字段短期漂移] → 保留现有显式失败契约，在部署文档要求协调共享字段发布与重启，不声称 Nacos 提供跨 Data ID 原子性。
- [远程配置包含密钥，日志或错误可能泄漏] → 默认建议保留 `${ENV_VAR}` 占位符；日志禁止输出原始/展开配置与认证字段，并建议 Nacos 开启 RBAC 和 HTTPS。
- [SDK 引入较多传递依赖] → 将 SDK 限制在 `pkg/configsource`，执行 `go mod tidy`、依赖审查及完整测试，不在业务包扩散 SDK 类型。
- [单次获取没有本地缓存会降低灾难恢复能力] → 这是第一阶段有意接受的可用性取舍；如后续提出明确需求，再以独立变更设计安全快照和版本可见性。

## Migration Plan

1. 将当前 api、agent、scheduler 的生产 YAML 原样发布到各自 Data ID，保留需要由进程环境展开的 `${ENV_VAR}` 占位符。
2. 为各服务配置 Nacos bootstrap 环境变量，先保留受控的本地文件作为人工回滚材料，但不把它当作自动 fallback。
3. 分批重启服务并核对启动日志中的来源；涉及 API/Agent 共享字段时协调双方配置和重启顺序。
4. 验证登录、模型目录、数据访问、Scheduler RPC 与 seed 等关键路径。
5. 回滚时修正 Nacos 内容并重启，或移除/关闭 `BLOWBALL_NACOS_ENABLED` 后使用原 `-f/--config` 文件重启。
6. 无需数据库或业务 YAML 字段迁移；本地文件模式用户可以完全不启用本能力。

## Open Questions

无。用户已选择维护显式 v2.3.6 本地 SDK 生命周期补丁，保持一次 GetConfig、无监听、无快照/回退及既有角色业务配置契约；用 held-reconnect 和 goroutine 清理回归验证 shutdown 后不复活连接。
