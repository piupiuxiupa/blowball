# Delta: api-server

## MODIFIED Requirements

### Requirement: Command-line interface

主服务 SHALL 以两个独立二进制提供 CLI：`blowball-api` 与 `blowball-agent`（角色钉死，无 `--role` flag，见 `service-roles`）。二者 SHALL 裸命令行运行——`-f/--config`（配置文件路径，默认 `config.yaml`）与 `-d/--data-dir`（运行时数据根目录，默认当前工作目录）为顶层 flag，无需 `serve` 子命令；对齐 `blowball-scheduler` 的裸跑先例。`blowball-api` SHALL 额外提供 `seed` 子命令（`--username`/`--password`/`--dry-run`）；两个二进制均 SHALL 支持 `version` 与 `help`。分发规则：首参为保留字（api 的 `seed`，两者的 `version`/`help`/`-h`）时走子命令，否则全部参数按 serve 路径的 flag 解析；未知裸词或未知 flag SHALL 以非零码退出且不启动服务。

#### Scenario: 裸运行启动 HTTP 服务
- **WHEN** 执行 `blowball-api -f api.yaml`（或 `blowball-agent -f agent.yaml`，可选附带 `-d`）
- **THEN** 系统按该服务的角色与配置启动 Gin HTTP 服务（含路由注册、graceful shutdown）

#### Scenario: seed 子命令创建用户
- **WHEN** 执行 `blowball-api seed --username alice`（可选附带 `--password`、`-f`、`-d` 等）
- **THEN** 系统以 api 配置创建 bcrypt 密码用户

#### Scenario: 指定配置文件路径
- **WHEN** 执行 `blowball-api -f /etc/blowball/api.yaml`
- **THEN** 系统从 `/etc/blowball/api.yaml` 加载配置并以 api 角色校验

#### Scenario: flag 默认值
- **WHEN** 未传入 `-f` 或 `-d`
- **THEN** 配置文件路径默认为当前工作目录下的 `config.yaml`，数据根目录默认为当前工作目录

#### Scenario: 未知子命令或未知标志以非零码退出
- **WHEN** 执行 `blowball-agent frobnicate`，或传入未定义的 flag
- **THEN** 系统打印用法并以非零状态码退出，不启动服务

#### Scenario: 传入 --role 被拒绝
- **WHEN** 执行 `blowball-api --role agent` 或 `blowball-agent --role all`
- **THEN** flag 解析失败，非零退出，不启动服务

### Requirement: Runtime data root
系统 SHALL 从 `-d/--data-dir` 指定的单一运行时根目录派生四类落盘位置：每用户数据 `{data-dir}/data`、日志文件 `{data-dir}/logs`、全局 skills `{data-dir}/skills`、操作员工具目录 `{data-dir}/tools`；若根目录或所需子目录不存在，则 SHALL 在启动时创建。`{data-dir}/tools` 用于存放操作者为沙箱内 `bash` 工具提供的 CLI 二进制（`python`/`pip_install` 专用执行器已移除），将在沙箱内以只读方式挂载到 `$HOME/.local/bin`。

#### Scenario: 默认根解析到当前工作目录
- **WHEN** 未指定 `-d`
- **THEN** 数据根为当前工作目录，四类路径分别解析为 `./data`、`./logs`、`./skills`、`./tools`（与历史布局一致，新增 `./logs` 与 `./tools`）

#### Scenario: 自定义根重新定位四类状态
- **WHEN** 以 `-d /var/lib/blowball` 运行任一主服务二进制
- **THEN** 每用户数据、日志、全局 skills、操作者工具分别写入 `/var/lib/blowball/data`、`/var/lib/blowball/logs`、`/var/lib/blowball/skills`、`/var/lib/blowball/tools`

#### Scenario: 自动创建缺失目录
- **WHEN** 指定的根目录或其子目录尚不存在
- **THEN** 系统在启动时创建这些目录（权限 0o755），包括 `{data-dir}/tools`

#### Scenario: 操作者工具目录始终被创建
- **WHEN** 服务启动且 `{data-dir}/tools` 尚不存在
- **THEN** 系统创建 `{data-dir}/tools`（即使其为空），以便 Landlock 规则与沙箱挂载始终可解析
