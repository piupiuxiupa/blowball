# Delta: monorepo-service-topology

## REMOVED Requirements

### Requirement: Development monolith retained
**Reason**: 开发单体 `cmd/blowball`（`serve --role all|api|agent` 与单体 `seed`）随 split-service-configs 退役；api 与 agent 以独立二进制 + 各自配置文件运行，不再需要并集产物。
**Migration**: 开发环境分别运行 `blowball-api` 与 `blowball-agent`（各自配置文件见 `per-service-config`）；建用户用 `blowball-api seed`。Makefile 的单体 `build`/`run` 目标移除。
