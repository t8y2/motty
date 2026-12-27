# HTTP MCP 远程认证与诊断修复计划

## 目标

让用户可以直接在 Motty 设置页完成远程 HTTP MCP 的配置，并且能够区分认证失败与“客户端认证成功但授权范围内没有工具”的情况。桌面主令牌的远程访问必须由一个默认关闭的显式开关控制；关闭时只能从回环地址使用，开启后才允许从非回环地址使用。

## 证据与当前诊断

- `internal/ai/mcp/server.go:318-354` 将 `Authorization` 按 Bearer 凭据解析，通过 `ClientServer` 解析命名令牌，然后拒绝远程使用主令牌，并返回 HTTP 403。这是有意设计的安全策略，不是解析错误。
- `internal/workbench/ai_mcp_clients.go:48-124` 只有在同一 profile 上通过 `motty mcp-serve --http-client <name> --host ...` 或 `--all-hosts` 校验授权范围后，才会签发命名令牌。返回的令牌包含名称前缀和随机密钥；数据库只保存校验值。
- `internal/workbench/ai_mcp_clients.go:144-234` 会根据授权记录和当前主令牌校验命名令牌，并为该客户端创建隔离的 MCP 服务和工具目录。这里存在明确的诊断缺陷：第 163-171 行在校验授权记录之前检查应用是否锁定或是否还有打开的窗口，遇到这两种状态就返回 `nil`，HTTP 层随后统一映射为 401。因此，有效令牌在临时不可用状态下会与无效或已撤销令牌无法区分。现有 `TestHTTPAgentClients` 已把关闭最后一个窗口后的结果写死为 401（`internal/workbench/ai_mcp_clients_test.go:267-275`），状态语义修复后应更新该测试。
- `internal/workbench/ai_mcp_config.go:105-123` 生成的 OpenCode 配置使用 `headers.Authorization = "Bearer " + token`。用户提供的配置把令牌直接放进 `Authorization`，缺少必需的 `Bearer ` scheme，这个配置错误会导致 401。之后用正确的 scheme 重试另一个令牌仍得到 401。仅凭这个 401 不能判断令牌是格式错误、过期、profile 不一致、已撤销，还是运行中的 Motty 已锁定或没有窗口；当前代码会把这些情况都映射成 401。`Bearer ` 必须放在 header 值中，不能拼进令牌本身。
- 设置页目前只展示 desktop master token（`internal/workbench/ai_settings_paint.go:1253-1273`、`internal/workbench/ai_settings.go:720-747`）。页面没有命名客户端列表、创建操作、一次性令牌展示、授权范围编辑、撤销操作或远程 OpenCode 配置导出。当前唯一的命名令牌入口是 CLI `motty mcp-serve --http-client ...`，所以用户看到页面中的远程访问提示后，无法在 Motty 内获得所需凭据。
- 当前 `internal/workbench/ai_hub.go:315-323` 在监听地址暴露到非回环接口时始终设置 `MasterLoopbackOnly: true`，所以远程使用 desktop master token 永远得到 403。需要把它改为一个持久化设置控制的行为：默认仍为 `true`，只有用户明确打开“允许远程使用桌面主令牌”后才关闭该限制。
- MCP 端点测试覆盖了远程主令牌 403 和远程命名令牌成功（`internal/ai/mcp/server_test.go:998-1059`），workbench 集成测试覆盖了令牌签发、撤销和范围目录（`internal/workbench/ai_mcp_remote_test.go:110-180`、`internal/workbench/ai_mcp_clients_test.go`）。但现有测试没有覆盖真实 OpenCode 配置交接、profile 不一致、带或不带 `Bearer ` 的 `Authorization` 值，也没有覆盖“认证成功但 `tools/list` 为空”的诊断。
- SSH Agent 报告中的 `ssh-add -l/-L` 返回 “The agent has no identities”，说明 Agent 端点正常回答了列表请求，但当前没有可导出的身份。这与 HTTP MCP 认证是独立问题。`internal/workbench/vault_ssh_agent.go:118-173` 会有意跳过未存入保管库、已有错误、无法读取的加密密钥和安全密钥，并且在应用被锁定时返回空列表。MCP 修复不能把 SSH Agent socket 或其密钥列表混在一起处理。
- 已尝试初始化远程 MCP：第一个凭据收到 Motty 的主令牌仅允许回环访问的 403；后续凭据不带 Bearer scheme 时收到 401，带上正确的 `Bearer ` scheme 后仍收到 401。这个 401 不能确定凭据的授权状态：它可能是格式错误、过期、profile 不一致或已撤销，也可能是运行中的应用被锁定或没有窗口（当前代码同样映射为 401）。没有创建 MCP session，计划中不记录任何秘密值。

## 范围

1. 在 **设置 > MCP** 增加“允许远程使用桌面主令牌”开关，并保持默认关闭。
2. 在 **设置 > MCP** 增加完整的命名 HTTP 客户端管理。
3. 改进命名 HTTP 客户端令牌的配置流程与认证诊断。
4. 验证导出的 OpenCode 配置严格符合 Motty 要求的 Authorization header 格式。
5. 增加安全的只读连接/身份诊断，区分服务不可达、凭据无效、远程使用主令牌被拒绝、命名客户端有效但没有授权主机/工具，以及命名客户端有效且存在可用主机/工具。
6. 本次修复不改本地 SSH Agent 协议。Agent 空身份是独立问题，不能从 HTTP MCP 响应推断出来。

## 非目标

- 在默认关闭开关、未确认风险的情况下允许远程使用 desktop master token。
- 在数据库或日志中保存原始命名客户端令牌。
- 通过 MCP 诊断暴露私钥、口令、签名或保管库内容。
- 修改 SSH Agent 协议，或自动加载 Motty 当前明确排除的密钥。

## 实施任务

### 1. 先建立失败回归测试

**文件：** `internal/ai/mcp/server_test.go`、`internal/workbench/ai_mcp_entry_test.go`、`internal/workbench/ai_mcp_clients_test.go`、`cmd/motty/mcp_serve_test.go`。

- [ ] 使用 OpenCode 导出的精确 header 测试 HTTP 认证：`Bearer <named token>` 可以远程成功；缺少前缀、错误令牌、已撤销令牌、其他 profile 签发的令牌，以及远程使用主令牌分别得到预期的 401/403。复现现场的结果：默认配置下主令牌 -> 403；未登记或过期的命名令牌 -> 401。
- [ ] 覆盖远程主令牌开关：开关关闭时，非回环来源使用 master token 必须返回 403；开关打开后，同一个有效 master token 必须远程返回 200；回环来源在两种状态下都保持可用。监听地址为回环时，开关不应扩大网络暴露范围。
- [ ] 断言 `aiMCPConfig(aiMCPOpenCode, ...)` 只序列化一个 `headers.Authorization` 字段，并且恰好包含一个 `Bearer ` 前缀和未修改的令牌。
- [ ] 断言令牌只打印一次、数据库不保存明文，并且在同一 profile 签发后可以被当前运行中的桌面服务接受。
- [ ] 分别覆盖 `--host`（建议的最小权限方式）和 `--all-hosts`，并覆盖没有任何对 Agent 开放的主机时的拒绝行为。
- [ ] 断言有效命名令牌但确实没有授权主机/工具时，与无效令牌的诊断结果不同；不能根据 `tools/list` 为空就判断认证失败。
- [ ] 分别覆盖应用锁定、最后一个窗口关闭，以及错误/撤销令牌。应先校验令牌，再报告临时不可用状态（建议 HTTP 503，并使用稳定的 MCP 错误文本），而不是返回 401；无效凭据保持 401，远程使用主令牌保持 403。

### 2. 改进设置流程和诊断

**可能涉及的文件：** `internal/workbench/ai_mcp_config.go`、`internal/workbench/ai_mcp_config_paint.go`、`internal/workbench/ai_settings_paint.go`、`internal/workbench/ai_settings.go`、`internal/workbench/ai_hub.go`、MCP 设置页/i18n、`cmd/motty/mcp_serve.go`、`internal/workbench/ai_mcp_clients.go`。

- [ ] 增加持久化设置 `ai.mcp.allow_remote_master`，默认关闭。只有在 HTTP MCP 监听地址是非回环地址时它才有实际效果；回环监听下打开该值也不能让服务接受远程连接。
- [ ] 在 HTTP MCP 设置的网络/安全区域增加“允许远程使用桌面主令牌”开关。打开时显示高风险确认框，明确说明 master token 可以访问当前 HTTP MCP 权限级别下的全部能力；取消不改变设置。打开后持续显示红色警告，并说明优先使用范围更小的 named client token。
- [ ] 将 `AIHub.start` 中的 `MasterLoopbackOnly` 设置改为 `exposed && !allowRemoteMaster`。保留 `AllowRemote` 的 Host 校验、非回环 Origin 拒绝和 Bearer 认证，不因为开关而绕过 DNS rebinding 防护。
- [ ] 让 `readSettings`、设置状态同步、重载和设置页测试覆盖该开关。改变开关时可以重载认证策略，但不应无故改变监听端口或 endpoint；应保持现有 MCP session 行为约束并重新验证权限。
- [ ] 当开关打开且存在远程 endpoint 时，页面的 HTTP 配置导出可以使用 desktop master token 和远程 URL；当开关关闭时，远程配置仍必须提示使用 named client token，不能把 master token 配置复制给远程客户端。
- [ ] 在 **设置 > MCP** 增加 **远程 HTTP 客户端** 区域。按名称显示现有命名授权、选中的主机范围或全部主机、权限上限、工具限制、Shell/Sudo 能力和活动/撤销状态。绝不显示已有令牌或校验值。
- [ ] 增加创建客户端对话框，包含已校验的客户端名称、主机选择器（指定已授权主机或全部已授权主机）、权限上限、允许的工具，以及可选的 Shell/Sudo 能力。复用 `ConfigureHTTPClient` 的校验和稳定主机 ID 解析，不在 UI 中复制一套授权规则。
- [ ] 创建或替换后，在受保护的结果对话框中完整显示命名令牌一次，并提供“复制令牌”和“复制 OpenCode 配置”。生成的配置必须使用远程 endpoint 和 `Authorization: Bearer <token>`。关闭对话框后令牌不可恢复；再次签发同名客户端会使旧令牌失效。
- [ ] 增加每个客户端的“撤销”和“替换”操作。撤销删除持久化的校验值/授权记录；替换明确提示旧令牌会停止工作。重置 desktop master token 仍然必须使所有命名令牌失效。
- [ ] 保留 CLI 的 `--http-client`、`--revoke-http-client`、`--host` 和 `--all-hosts` 作为可脚本化的高级入口，并让它们与 UI 共用同一套签发、列表、撤销服务。不能维护两套授权格式或权限校验。
- [ ] 远程使用 OpenCode 时，生成可访问的远程 endpoint 和准确的 `Bearer <token>` header。开关关闭时不能把仅允许回环访问的 desktop master token 用于远程配置；开关打开时允许用户明确选择 master token 配置，但必须显示其完整权限风险。
- [ ] 让签发错误可操作：区分 desktop HTTP MCP 未启用/没有主令牌、`--data-dir` 或 profile 错误、缺少 `--host`/`--all-hosts`、未知或未授权主机、无效授权选项。当前 `ConfigureHTTPClient` 只检查主令牌长度，没有检查 desktop HTTP MCP 是否启用（`internal/workbench/ai_mcp_clients.go:78-84`）；应在未启用时拒绝签发，或明确说明该命令只是准备授权记录，服务仍需启用。增加本地验证命令/状态，证明新令牌已登记在同一个运行实例后再复制到远程客户端。
- [ ] 增加只读健康/状态操作，使用配置的 endpoint 和凭据报告 HTTP/认证状态，并在权限允许时报告 `tools/list` 数量和 `list_hosts` 数量。令牌必须脱敏，不能记录 Authorization header。
- [ ] 将“认证成功，但主机/工具为零”显示为授权范围或配置问题，与 401/403 分开。
- [ ] 将“令牌有效，但应用锁定/没有打开的 Motty 窗口”显示为临时服务不可用，与凭据无效分开；不能泄露未登记令牌名称是否存在。
- [ ] 保持远程主令牌拒绝逻辑明确，并让回环限制由默认关闭的开关控制。

### 3. 端到端验证

- [ ] 只运行聚焦测试：`go test -count=1 ./internal/ai/mcp ./internal/workbench -run 'Test(AllowRemote|MasterLoopbackOnly|HTTPAgentClient|HTTPAgentClients|.*MCPConfig|.*MCPClient|.*VaultSSHAgent)'`，以及 `go test -count=1 ./cmd/motty -run 'TestRunMCPServe|TestMCPReloadArgs'`。
- [ ] 使用测试存储验证设置页的创建/撤销/替换流程：授权元数据显示正确，完整令牌只在创建结果中可用，替换会撤销旧令牌，撤销后没有可用凭据；同时验证 CLI 路径可以使用相同的持久化记录。
- [ ] 使用本地 HTTP MCP 服务和完整生成的 OpenCode 配置验证 initialize、`tools/list` 和 `list_hosts`；通过 httptest 的远程地址覆盖命名令牌路径、开关关闭时的主令牌 403，以及开关打开时的主令牌 200。确认令牌是用与 GUI 服务相同的 profile/data directory 签发的；令牌字符串格式正确不代表授权记录已经登记。
- [ ] 验证 HTTP MCP 认证不需要改变 SSH Agent 行为。未来的 vault-agent 空身份诊断应另立问题和计划。
- [ ] 在 `verification.md` 记录实际测试命令和结果；只有在令牌通过同一 profile 签发且真实客户端请求成功时，才能声称远程访问成功。

## 安全与兼容性约束

- 只要监听器暴露到回环地址之外，默认必须保持 `MasterLoopbackOnly` 开启；只有用户明确打开远程主令牌开关后才能关闭它。
- 保留每客户端的范围、权限上限、工具限制、撤销、重置失效，以及应用锁定/最后窗口关闭时的断开行为。
- 远程主令牌开关默认关闭，不得因为升级、修改监听地址或重新启动服务而隐式打开。
- 打开远程主令牌后必须显示持续风险警告；HTTP 为明文传输时，只能建议在可信 LAN、VPN/tunnel 或 TLS reverse proxy 后使用。
- 必须先完成认证，再创建 MCP session 或后端状态。
- 不接受裸令牌作为便利别名；修复生成配置并明确要求使用 `Bearer ` header。
- 令牌仍然只在签发后显示一次；持久化内容只能是 HMAC 校验值和非敏感授权元数据。
- 不能把 HTTP MCP 凭据和 `SSH_AUTH_SOCK` 混为一谈：MCP 授权工具调用，SSH Agent socket 独立负责枚举和签名可用的保管库密钥。

## 评审重点

- 远程主令牌开关关闭时仍返回 403；打开后远程主令牌成功；命名令牌的范围限制和成功路径不受影响。
- 缺少前缀/前缀错误返回 401；撤销/重置立即使令牌失效；profile 不一致时给出可操作诊断但不泄露秘密。
- 应用锁定或没有窗口时，有效命名令牌不再被误报为 401，而是返回文档定义的临时不可用状态。
- 生成的 OpenCode 配置可以原样被 Motty 接受，并且只包含一个 `Bearer` 前缀。
- 有效但授权范围为空的情况可以与认证失败区分。
- 新增 endpoint 或 UI 文案不泄露原始令牌、profile 路径、密钥材料或签名请求。
- 测试使用指定的 profile/data directory，不要求在 Windows 上运行宽泛的 `go test ./...`。
