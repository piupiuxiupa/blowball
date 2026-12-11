# Verification

验证日期：2026-12-11。范围仅限后端仓库；前端配套和真实供应商模型验证不在本次已执行项目内。

## Repository gates

- `gofmt`：已对全部改动的 Go 文件执行。
- `openspec validate --all --strict --no-interactive`：89 passed，0 failed。
- `git diff --check`：通过。
- `make test`：通过，exit code 0。
- `make lint`：通过（`go vet ./...` 及 patched dependency packages）。

## Real MySQL

使用一次性 `mysql:8.0` 容器 `blowball-test-mysql-040`，DSN 指向独立 `blowball_test` 库并启用 `multiStatements=true&loc=UTC`；未连接开发库。测试后已停止并自动删除容器。

- `go test -race ./pkg/store/mysql/`：通过（25.724s）。实际应用 038 + 040，验证非空 false 默认值、true/false 镜像覆盖、`update_time` 不变、删除归档和转换相关 schema。
- `go test -race ./test/integration/ -run MySQL`：通过（5.065s）。包含 scheduled-session conversion 的默认关闭验证。

## Scripted model replay

执行：

```bash
go test -race ./pkg/agent -run 'TestConfucius_ResultProvenanceEndToEnd|TestConfucius_CiteSourcesDisabledByDefault|TestCiteSourcesIncidentRegression|TestOrchestrator_CiteSourcesNamesOperatorMCPServers|TestOrchestrator_CiteSourcesDefaultDisabled|TestOrchestrator_SubagentPromptExcludesCiteSources'
go test -race ./pkg/prompt -run 'TestRenderSystemPrompt_SourceCitationsOptIn'
```

两者均通过。脚本化 LLM fake 回放验证了“来源工具 → 候选 Markdown → cite_sources 确认 → 模型最终回答”的消息序列、验证过程不重取来源、关闭时无工具/台账/提示词、operator server 名注入，以及子 Agent/scheduled 边界。合成回归 fixture 覆盖重复同名工具结果的歧义和 `123.46 亿元` 不得匹配 `12345678901.23 元`。

这不是实际模型供应商测试，因此不证明真实模型一定遵守提示词；最终正文是否使用已验证 Markdown 仍是提示词契约，不是后端终局硬保证。

## P2 identity-encoding follow-up

后续修复了候选身份与台账身份的两处往返问题：

- 含括号网页 URL：候选 `report%282026%29` 可与台账原始 `report(2026)` 匹配，显式 tool_call_id 路径同时覆盖；输出仍使用最终 URL 的安全编码。
- MCP 下划线：规范目标把 server/tool 的 `_` 编为 `%5F`，完整覆盖 server 内双下划线、server 尾下划线、tool 内双下划线及前导下划线的渲染→解析→台账往返；歧义未编码目标得到明确错误。前端现有 decodeURIComponent 可直接还原。

定向命令 `go test -race ./pkg/agent -run 'TestCiteSources_InternetTargetParenthesesRoundTrip|TestCiteSources_MCPUnderscoresRoundTrip|TestCiteSources_RejectsAmbiguousUnencodedMCPTarget'` 通过，prompt 定向测试通过。最终 `make test && make lint && openspec validate --all --strict --no-interactive && git diff --check` 整体 exit code 0。该修复不涉及 SQL，无需重复实库迁移测试。

## Deployment follow-ups

- 实际部署前先手动应用 `migrations/040_session_cite_sources.sql`。
- Nacos/自有 root `system_prompt` 中的旧 Source Citations 固定段落需一次性删除；本任务未修改运行中的 Nacos 配置。
- `blowball-frontend` 的默认关闭开关、Session 内保持、详情恢复和逐消息显式发送需在该仓库单独实现与验证。
