# HTTP MCP Remote Authentication and Diagnostics Verification

Tests were run in the Windows worktree using the Viva dependency revision used
by repository CI, `3fcc9476fb545444c6b5dd4683cfc8b576fd13f8`.

## Passed

```text
go test -count=1 ./internal/workbench -run 'Test(MCP|AISettingsMCP|AIMCP|HTTPClient|ProbeMCPClient|AISettingsCatalogCoverage|AISettingsCoverage)'
ok   motty/internal/workbench 13.431s

go test -count=1 ./cmd/motty -run 'TestRunMCPServe|TestMCPReloadArgs'
ok   motty/cmd/motty 10.021s

go test -count=1 ./internal/ai/mcp ./internal/ai/store ./internal/i18n
ok   motty/internal/ai/mcp 7.980s
ok   motty/internal/ai/store 8.787s
ok   motty/internal/i18n 0.086s

git diff --check
passed

go build -tags dev -o motty-dev-mcp-ready.exe ./cmd/motty
passed
```

The MCP-focused workbench tests include an actual paint of the remote-IP
combobox and an actual paint of the named-client grant dialog. This catches
unsupported widget attributes such as applying a `Label` to a segmented Choice.

## Coverage

- Remote master-token access defaults off; remote master calls return 403 while
  disabled and 200 when enabled, and loopback access remains available.
- Named-client token issue, listing, replacement, revocation, verifier-only
  persistence, host scoping, and temporary-unavailability status behavior.
- Configuration templates use the selected remote endpoint and a named-token
  placeholder while remote master access is disabled; enabling the switch
  permits a master-token configuration.
- IPv4 and IPv6 interface candidates are de-duplicated and filtered. Changing
  the advertised address does not restart the HTTP MCP server.
- The remote-IP combobox and named-client dialog render without a panic.
- Read-only MCP connection diagnostics cover initialization, tool listing,
  authorized host listing, empty scope, and authentication failure.

The full `go test ./...` suite was not run. A full `./internal/workbench` package
run was also not run; verification used focused MCP and settings tests.
