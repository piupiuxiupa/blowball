## 1. 分离配置内容读取与解析

- [x] 1.1 为 `pkg/config` 增加内容解析入口的单元测试，覆盖来源描述、`${ENV_VAR}` 展开、api/agent 角色校验、未知字段与现有 `Load` 文件兼容行为。
- [x] 1.2 将 `pkg/config.Load` 重构为“读取文件 + 调用内容解析入口”，保持现有调用方、默认值、校验规则和错误语义不变，并使 1.1 测试通过。
- [x] 1.3 为 Scheduler 私有配置包添加等价的内容解析测试并拆分 `Load`，验证现有文件模式、严格校验和默认值不变。
- [x] 1.4 补充 api/agent 环境展开、多行值与内嵌反引号，以及 Scheduler 和共享脱敏函数的类型错误回归，确保敏感值不进入错误或错误链。

## 2. 实现共享配置来源包

- [x] 2.1 在根模块加入 `github.com/nacos-group/nacos-sdk-go/v2` v2.3.6 依赖，并创建只负责配置内容获取的 `pkg/configsource` 包结构。
- [x] 2.2 先编写 bootstrap 环境变量与本地来源测试，覆盖启用开关、无效布尔值、必填 server、scheme/timeout 校验、各默认值、Data ID 覆盖，以及未启用 Nacos 时不创建远程客户端。
- [x] 2.3 实现 bootstrap 解析和本地文件来源，达到 2.2 测试要求，并提供不含凭据的来源描述。
- [x] 2.4 使用窄 ConfigClient fake 编写 Nacos 获取测试，覆盖一次 `GetConfig`、客户端关闭、空内容、SDK/认证/超时错误、禁止本地回退、无 `ListenConfig` 调用及敏感内容不进入错误。
- [x] 2.5 实现基于官方 SDK 的一次性 Nacos 获取和超时配置，达到 2.4 测试要求；SDK 类型不得泄漏到业务配置包。
  - 用户选择：维护 v2.3.6 本地生命周期补丁（根 go.mod 显式 replace），同步 shutdown/晚到连接安装，补 held-reconnect 回归与 SDK race 测试（见 design.md）。

## 3. 接入三个服务及 seed

- [x] 3.1 为 `pkg/boot.Setup` 添加来源选择测试，验证 api/agent 默认 Data ID、Nacos 内容与现有解析的衔接，以及获取或校验失败时不初始化 MySQL、Redis、监听器等业务依赖。
- [x] 3.2 将 `pkg/boot.Setup` 接入 `pkg/configsource`，保持未启用 Nacos 时的启动行为不变，并记录仅含安全来源描述的启动信息。
- [x] 3.3 为 `blowball-api seed` 添加共享来源行为测试并接入同一加载路径，验证 Nacos 模式使用 api Data ID，本地模式继续使用原有 `-f`。
- [x] 3.4 为 Scheduler 启动添加来源选择与失败路径测试并接入 `pkg/configsource`，验证默认 Data ID、现有 YAML 校验及失败时不启动 RPC/调度组件。
- [x] 3.5 检查 api、agent、scheduler 的所有生产配置加载入口，确认没有 Nacos 模式下静默读取本地业务配置的遗漏，且 `officevers` 未发生改动。

## 4. 文档与部署说明

- [x] 4.1 添加 Nacos 配置运行文档，列出全部 `BLOWBALL_NACOS_*` 环境变量、三个默认 Data ID、完整 YAML 示例、`${ENV_VAR}` 展开和用户名/密码及 HTTPS 配置方式。
- [x] 4.2 在相关服务配置示例或部署文档中说明本地文件兼容、修改后必须重启、无热监听、无本地快照、Nacos 失败不自动回退，以及 API/Agent 共享字段需协调发布和重启。
- [x] 4.3 记录上线与回滚步骤，确保示例不含真实地址、命名空间、账号、密码或业务密钥，并明确 `officevers` 不在本阶段范围内。

## 5. 完整验证

- [x] 5.1 对新增和修改的 Go 文件执行 `gofmt`，运行 `go mod tidy` 并检查依赖 diff，确认只有 Nacos SDK 及其必要传递依赖。
- [x] 5.2 运行配置来源、主服务配置、boot、apiserver 与 Scheduler 的聚焦测试和 race 检查，覆盖本地兼容、Nacos 成功、空内容、失败不回退、seed 一致性与敏感信息脱敏。
- [x] 5.3 运行 `make test`、`make lint` 与 `make build-all`，确认全量测试、vet 和三个服务构建通过，且未提交 `bin/`、真实配置或运行时产物。
- [x] 5.4 对照 `nacos-startup-config` 与 `per-service-config` 的每个场景核对实现和测试证据，确认未引入热更新、配置合并、HTTP/API/schema 变更或 `officevers` 行为变化。

## 6. 启动敏感信息边界修复

- [x] 6.1 在 `pkg/config/parse_error.go` 对 `invalid map key:` 的完整值表示脱敏；在 `pkg/config/parse_error_test.go` 和 `pkg/boot/boot_config_test.go` 覆盖未加引号的数值、布尔值和 Nacos 环境展开，保留错误类别并确认单次获取及客户端关闭。
- [x] 6.2 在 `pkg/configsource/authentication.go` 禁用启动认证 HTTP keep-alive；在 `pkg/configsource/authentication_test.go` 覆盖超出 `Content-Length` 的 token 字节，确认请求关闭连接、不输出原始 token，且仍只登录及获取一次。
- [x] 6.3 完成两项代码、回归测试及设计/规格/运行文档后，执行 `gofmt`、聚焦 race 测试、原边界复现、`make test`、`make lint` 和 OpenSpec 校验；创建限定范围的修复提交，保留已有 Makefile 修改。
  - 相关 change/spec 的严格校验通过；全量规格校验的 `agent-mcp-configuration`、`interrupted-turn-persistence`、`xizhi-list-files`、`xizhi-tree` 四项既有失败未修改。
