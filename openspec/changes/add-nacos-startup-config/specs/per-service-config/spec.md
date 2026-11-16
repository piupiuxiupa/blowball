## MODIFIED Requirements

### Requirement: Per-service configuration files

`blowball-api` 与 `blowball-agent` SHALL 各自加载**仅属于本服务**的配置内容。本地文件模式继续使用各自的 `-f/--config` 配置文件（默认 `config.yaml`）；按 `nacos-startup-config` 显式启用 Nacos 时，配置内容 SHALL 来自本服务对应的角色专属 Data ID，且两种来源使用相同的角色校验和业务配置 schema。仓库 SHALL 在 `services/apiserver/config.example.yaml` 与 `services/agent/config.example.yaml` 提供两个服务的配置模板（对齐 `services/scheduler/config.example.yaml` 先例），SHALL NOT 再提供根级统一 `config.example.yaml`。每份模板 SHALL 只含该服务真正用到的段落，并在双份必一致字段处显式标注。

#### Scenario: api 服务加载自身配置文件
- **WHEN** `blowball-api -f /etc/blowball/api.yaml` 启动且未启用 Nacos
- **THEN** 系统以 api 角色校验并加载该文件，不读取 agent 配置

#### Scenario: agent 服务加载自身配置文件
- **WHEN** `blowball-agent -f /etc/blowball/agent.yaml` 启动且未启用 Nacos
- **THEN** 系统以 agent 角色校验并加载该文件，不读取 api 配置

#### Scenario: api 服务从 Nacos 加载自身配置
- **WHEN** api 按 `nacos-startup-config` 启用 Nacos 并获取其角色专属 Data ID
- **THEN** 系统以 api 角色解析和校验该远程 YAML，不读取 agent Data ID 或本地业务配置作为补充

#### Scenario: agent 服务从 Nacos 加载自身配置
- **WHEN** agent 按 `nacos-startup-config` 启用 Nacos 并获取其角色专属 Data ID
- **THEN** 系统以 agent 角色解析和校验该远程 YAML，不读取 api Data ID 或本地业务配置作为补充

#### Scenario: 仓库不再提供根级统一 example
- **WHEN** 检查仓库根目录
- **THEN** 不存在 `config.example.yaml`；两个服务的模板分别位于 `services/apiserver/` 与 `services/agent/`
