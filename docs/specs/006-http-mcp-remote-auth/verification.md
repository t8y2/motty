# HTTP MCP 远程认证与诊断验证

在 Windows 工作树中使用与仓库 CI 一致的 Viva 提交 `3fcc9476fb545444c6b5dd4683cfc8b576fd13f8` 作为本地 `../viva` 依赖。

## 通过

```text
go test -count=1 ./internal/workbench -run 'Test(ProbeMCPClient|MCP|AIHubListenZero|HTTPAgent|HTTPClient|AllowRemoteMaster|AIMCPConfig|AIMCPCopy|MCPEntry|VaultSSHAgent|AISettingsCatalogCoverage|AISettingsCoverage)'
ok   motty/internal/workbench 62.300s

go test -count=1 ./cmd/motty -run 'TestRunMCPServe|TestMCPReloadArgs'
ok   motty/cmd/motty 0.322s

go test -count=1 ./internal/ai/mcp ./internal/ai/store ./internal/i18n
ok   motty/internal/ai/mcp 31.340s
ok   motty/internal/ai/store 7.285s
ok   motty/internal/i18n 0.049s

git diff --check
passed
```

## 覆盖内容

- master token 远程开关默认关闭；关闭时远程 403、开启时远程 200；两种状态下回环访问都可用，切换不替换监听服务。
- 命名令牌签发/列出/替换/撤销、明文令牌不落库、无 Agent 主机时不签发。
- 有效命名令牌遇到 Motty 锁定或没有窗口时返回 503；未知、过期、重签前的旧令牌和撤销令牌返回 401。
- MCP 诊断只读执行 `initialize`、`tools/list` 和允许时的 `list_hosts`，覆盖成功、空工具范围和 401。
- 远程 OpenCode 配置使用远程 endpoint 与 `Authorization: Bearer <token>`。

未运行 `go test ./...`；本次仅运行 MCP、Workbench 和 CLI 的聚焦测试。
