## Context

SchedulerControl 位于 API，任务执行 Runtime 位于 Agent。两者调用相同的 `modelselect.Resolve`，但配置拆分使 API 无法再从私有 `agents` 段得知 structured-output 冲突。

## Decisions

使用共享 `openai.any_output_schema`，而不是给 API 复制 schema JSON 或增加 Agent 查询 RPC。它仅传递冲突校验所需的布尔信息；API 仍拒绝 `agents`、LLM 凭据和其他执行配置。

Agent 加载时将标志与 `agents.confucius`/`agents.subagent` 的非空 schema 比较，空白字符串按未配置处理。先保留现有 schema JSON、默认 effort 等校验，再拒绝镜像不匹配。API 不能读取其他文件/Data ID，双份标志一致性仍遵守共享配置发布契约。

`modelselect.NewConfig` 使用共享标志或实际 Agent schema；实际值的回退保留手工构造配置的既有语义。标志为 true 时，两侧均拒绝非 none effort；API 的非 none 默认 effort 也在配置加载时拒绝。现有错误码、任务持久化顺序与 Agent 准入流程不变。

## Migration

默认 false 保持未启用 schema 的配置兼容。启用 schema 的旧部署必须在 API/Agent 配置同步设置 true，保持默认 effort 为 none，并协调重启；Agent 不允许带错误镜像启动。切换是否启用 schema 时同步更改标志，schema 内容变更但仍非空时仅需重启 Agent。回滚到旧二进制前移除未知的新 key。

## Verification

- 本地与 Nacos 相同的角色/布尔类型/镜像校验，仍拒绝 API 私有 schema。
- root、generic SubAgent、无 schema 三种配置下，任务保存与 Agent 解析对 none/high/缺省 effort 给出一致结果。
- 配置、调度控制、handler、服务装配及全量 race 回归；不修改第三方 SDK 或构建产物。
