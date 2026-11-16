# Delta: service-deployment

## MODIFIED Requirements

### Requirement: All-in-one compose

`deploy/compose/all-in-one.yaml` SHALL 一键拉起 apiserver、agent、scheduler、officevers、mysql、redis 全部组件:apiserver 暴露 server.port、agent 暴露 server.agent_port、officevers 暴露 :8088;apiserver 与 agent SHALL 挂载同一共享数据卷(工作区文件双向可见);mysql 初始化 SHALL 继续挂载根 migrations/。apiserver 与 agent SHALL 分别挂载各自服务的配置模板(`services/apiserver/config.example.yaml` 与 `services/agent/config.example.yaml`),且二者的 command SHALL 为裸运行形态(无 `serve` 子命令)。

#### Scenario: 全家桶一键拉起
- **WHEN** docker compose -f deploy/compose/all-in-one.yaml up -d
- **THEN** 全部组件就绪,四服务健康检查通过,apiserver 与 agent 在各自端口响应

#### Scenario: 共享数据卷贯通 api 与 agent
- **WHEN** 经 apiserver 上传工作区文件,随后由 agent 的 turn 通过 xizhi 工具读取该文件
- **THEN** agent 可见该文件;反向由 agent 写入的文件经 apiserver 的 workspace 文件接口可读

#### Scenario: per-service 配置分别挂载
- **WHEN** 检查 compose 中 apiserver 与 agent 服务的挂载与 command
- **THEN** apiserver 挂载 `services/apiserver/config.example.yaml`、agent 挂载 `services/agent/config.example.yaml`,command 均为 `["-f", <各自配置路径>, "-d", ...]` 形态,不含 `serve`
