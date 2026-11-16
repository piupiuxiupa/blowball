## Why

当前 `blowball-api`、`blowball-agent` 与 `blowball-scheduler` 只能从本地文件读取配置，配置分发和更新依赖各部署节点上的文件管理。需要支持将现有服务配置集中存放到 Nacos，并通过重启服务获取最新版本，同时避免在第一阶段引入热更新带来的运行时一致性和连接生命周期复杂度。

## What Changes

- 为 `blowball-api`、`blowball-agent` 与 `blowball-scheduler` 增加可选的 Nacos 启动配置来源；每个服务读取自己的角色专属 YAML Data ID。
- 保留现有 `-f/--config` 本地文件模式及默认行为；未启用 Nacos 时，服务配置加载与启动方式不变。
- Nacos 提供的 YAML 沿用现有 `${ENV_VAR}` 展开、默认值、严格未知字段校验、角色归属校验和必填项校验，不引入新的业务配置格式。
- 使用本地环境变量提供 Nacos 地址、namespace、group、Data ID 与认证信息等 bootstrap 配置；应用配置仍由现有配置结构承载。
- 服务启动时仅获取一次 Nacos 配置；修改 Nacos 后通过重启对应服务生效，不注册配置监听，不做热更新或运行时客户端重建。
- Nacos 不可用、远程内容为空或配置校验失败时启动失败；第一阶段不读取本地最近成功快照，也不静默回退到 `-f` 指向的业务配置文件。
- API 与 Agent 现有双份共享字段的一致性契约保持不变，不在本变更中引入公共 Data ID、配置合并或跨服务事务性发布。
- `blowball-api seed` 等需要加载主服务配置的入口使用相同的配置来源选择规则，避免 Nacos 模式下意外读取另一份本地业务配置。
- `officevers` 不在本变更范围内，继续使用现有 flags/env 配置方式。

## Capabilities

### New Capabilities

- `nacos-startup-config`: 定义 api、agent 与 scheduler 从 Nacos 获取一次启动配置的 bootstrap、来源选择、失败语义、重启生效边界及本地文件兼容性。

### Modified Capabilities

- `per-service-config`: 扩展角色专属配置的来源说明，使现有 YAML 解析、角色隔离和严格校验要求同时适用于本地文件与 Nacos 内容，并保持本地 `-f/--config` 契约。

## Impact

- 新增共享的 Nacos 配置读取能力，位于根 `pkg/`，供三个服务复用；引入官方 `github.com/nacos-group/nacos-sdk-go/v2` 依赖及传递依赖。
- 调整 `pkg/config`、`pkg/boot`、api/agent 启动入口与 `services/apiserver/seed.go`，将“读取配置内容”与“解析、展开及校验配置”分离。
- 调整 `services/scheduler/internal/config` 与 Scheduler 启动入口，接入相同的一次性 Nacos 来源。
- 更新相关配置示例、部署/运行文档与测试；如提供 Nacos 环境变量示例，只使用占位符，不提交真实地址或凭据。
- 不改变现有 HTTP/OpenAPI、gRPC、数据库 schema、配置 YAML 业务字段或 `officevers`。
- Nacos 故障将成为 Nacos 模式下的启动阻断条件；本地文件模式的可用性与行为保持不变。
