# 监控网络视图增强与镜像流式传输验证

Date: 2026-12-29

## 验证环境

- 分支：`feat/monitor-network-image-transfer`（基于 `origin/main` `b2738376`）。
- 本地 sibling `d:\project\viva` 停留在旧提交，缺少本次所依赖的 Viva API；验证时临时检出最新 Viva（commit `760137cd`）并以临时 `verify.mod` 替换 replace 路径，使用 Go 1.27.0 工具链运行。临时文件在提交前删除，不进入仓库。
- 完整验证命令（工作区根目录）：

| 命令 | 结果 |
| --- | --- |
| `go test -modfile=verify.mod ./internal/i18n -count=1` | 通过 |
| `go test -modfile=verify.mod ./internal/sshconn -count=1` | 通过 |
| `go test -modfile=verify.mod ./internal/remotetools -run 'Test(ReadImageInfo\|ReadEnginePlatform\|NormalizePlatform\|PlatformMatches\|SaveStreamCommand\|LoadCommand\|VerifyLoadedImage\|ImageTransfer\|ReadRepositoryTags\|ImageRepository\|ImageVersion)' -count=1` | 通过 |
| `go test -modfile=verify.mod ./internal/workbench -run 'Test(ImageTransfer\|StreamImage\|Network\|SortNetworks\|FilterNetworks\|DashboardNetwork\|MonitorRefilter\|MonitorColors\|DeviceMonitorOverview\|RemoteImage\|RemoteToolActions\|RemoteTools)' -count=1` | 通过 |
| `go test -modfile=verify.mod ./internal/workbench -count=1` | 除下文列出的本机既有/环境性失败外，其余测试全部通过 |
| `go build -modfile=verify.mod -buildvcs=false -trimpath -ldflags=-H=windowsgui -o build/motty.exe ./cmd/motty` | 通过（2026-12-29 评审修复后重建，106732544 字节） |
| `go vet -modfile=verify.mod ./...` 及 `go vet -modfile=verify.mod -tags dev ./internal/workbench` | 通过 |
| `go run -modfile=verify.mod github.com/vivaui/viva/tools/appaudit ./cmd/... ./internal/...` | 通过（定时器均带 `//appaudit:allow` 说明） |
| `gofmt -l cmd internal` | 无输出 |

2026-12-29 交互重做后复验：`internal/i18n` 全包测试、`internal/remotetools` 新增镜像传输/版本解析测试、`internal/workbench` 镜像传输与远程工具定向测试均通过；`go vet` 通过；`build/motty.exe` 已重新生成。

2026-12-29 批量与持久化扩展后复验：新增 `nerdctl/containerd`（非 CRI）运行时支持、多镜像与多目标串行任务队列、本机持久化传输记录（`image_transfer_history`，最多 100 条）；`internal/i18n`、`internal/remotetools` 定向测试、`internal/workbench` 镜像传输/远程工具定向测试（含重启恢复历史记录）、`go test -race` 定向测试、`go vet`、Viva appaudit 与 `go build` 均通过，`build/motty.exe` 重新生成。未在真实 nerdctl/containerd 主机上执行端到端传输，兼容性基于既有 nerdctl 命令与模板回退测试。

2026-12-29 提交前专家评审修复：镜像行内快捷传输按钮改为固定传输当前行镜像，避免存在勾选批量时误触发批量；缩短「已存在跳过」阶段文案，避免批量与历史紧凑行被长状态文本挤压；开始传输前区分「未选择目标」与「目标连接已断开」，不再把断开误报为架构不匹配；评审后重新运行 gofmt、定向测试、`go test -race`、`go vet`、appaudit 与构建，全部通过。

2026-12-29 pullfrog 审核修复：镜像页勾选批量后底栏补上传输动作并复用批量勾选集合；行上下文菜单与行菜单的传输动作改为只面向当前行（`allowBatch=false` 时不再优先取勾选集合），禁用提示同为行级判断；网络网关解析支持带接口 zone 的 IPv6 链路本地地址（如 `fe80::1%en0`），非 iproute2 的 netstat 回退同时解析 IPv6 默认路由；镜像传输目标卡片标题、批量任务行、进度行与历史记录的目标/来源在主机隐私开关隐藏名称或地址时统一遮蔽。修复后补了对应单元测试，并使用 CI 固定 Viva 提交（`bbfa26f8`）临时 go.work 运行 `gofmt`、`go vet`、`internal/remotestats` 与 `internal/workbench` 镜像传输/网络定向测试，全部通过。

2026-12-29 第二轮 pullfrog 审核修复（非阻塞）：镜像传输的隐私遮蔽 helper 改为先通过 `imageTransferWorkbench(state)` 解析 owner，脱离主窗口的工具窗口也按 owner 的隐私开关遮蔽（补了 detached 窗口单测）；Linux 非 iproute2 回退改为分别执行 `netstat -rn`（IPv4，8 列）与 `netstat -rn -6`（IPv6，`::/0` 7 列），并用假 netstat 在 POSIX shell 中执行回退脚本验证 IPv4/IPv6 网关解析（Windows 本机跳过，CI Linux 执行）。重新运行 `gofmt`、`go vet`、`internal/remotestats` 与 `internal/workbench` 定向测试，全部通过。

2026-12-30 PR #4514 作者意见处理：批量目标卡片改为按每个就绪来源镜像展示各自结果（就绪/跳过/需确认覆盖/不兼容/版本提示），同名标签冲突为每个替换提供独立确认按钮并绑定确认时的目标镜像 ID；开始前校验所有已选目标的替换均已确认；流式加载前重新 `inspect` 目标引用，只有明确返回镜像不存在才视为无 tag，其余 inspect 失败中止，存在同名镜像时仅允许覆盖与用户确认 ID 一致的目标，标签出现或变化则拒绝并要求重新确认；目标标签变化失败后的重试会重新加载密钥身份、重新探测并回到目标选择重新确认。后台拨号凭证解析改为通过窗口线程投递调用既有登录凭证解析逻辑（`imageTransferResolveOnWindowThread`），与登录 `autofill` 共用 `reusablePasswordAnswer` 判定，password+TOTP/组合验证码走一次性 `SubmitPassword`，静态保存密码才走 `SubmitReusablePassword`。详细/简洁仪表盘网络视图共用 `components.BeginTable(...).SortableHeader` 的可聚焦 Viva 排序表头，移除 `SkipFocus: true`，`dashboardKey` 覆盖 Enter/Space。镜像传输入口图标统一为文件传输同款 `iconSFTPTransfer`。经过 3 轮专家评审并修复了格式串占位符、nerdctl 多行 not-found 识别、inspect 失败误当无 tag、主窗口关闭未取消传输、ReplaceChanged 重试路径与空 ID fail-safe 等问题。使用 CI 固定 Viva 提交临时 `verify.mod` 验证：`gofmt -l cmd internal` 无输出；`internal/i18n` 全包测试、`internal/remotetools` 镜像传输/inspect/version 定向测试、`internal/workbench` 镜像传输/仪表盘网络/认证定向测试、`go test -race` 镜像传输/表头焦点定向测试、`go vet`、Viva appaudit 与 `go build` 均通过。随后 rebase 到最新 `main`（`4ae004f4`），将四处 `connectedSessionForHost` 调用适配 `preferred *Session` 新签名（传 `nil`），并使用最新 CI 固定 Viva 提交（`b81a7405`）重新验证 `gofmt`、`go vet`、上述定向测试、`i18n` 与 `go build` 全部通过。

`internal/remotetools` 全包测试在本机 Windows 环境另有历史无关失败（真实 CIM 查询超时、缺少 `/bin/sh`），因此上述仅运行新增镜像传输相关测试。

`internal/workbench` 全包测试耗时约 484 秒，失败的 5 个用例均与本次改动无关：

- `TestAgentReadRangeUTF8Pages`、`TestAgentReadRangeSmallLimit`、`TestAgentSFTPBusinessErrorPreservesSharedChannel`：本机 Windows SFTP 把完整 Windows 临时路径拼进远端路径导致 `CreateFile` 失败。
- `TestAIHubListenZeroReplacesDisplayURLAndReconfigures`：本机 127.0.0.1 端口占用/鉴权环境导致本地 master-token 请求返回 401。
- `TestDownloadBatchRetention`：未改动 `transfer_download_batch.go`，单独重跑仍失败；该测试依赖两次 `time.Now()` 跨过 Windows 系统时钟粒度（约 15ms），同一时钟刻度内两次裁剪会把稳定排序中同时间戳的慢批次先淘汰，属已有测试的本机时钟粒度问题。

上述失败不涉及 `monitor*.go`、`remote_tools*.go`、`remote_image_transfer*.go`、`image_transfer_stream.go`、`sshconn` 或 `remotetools` 的新增代码；本次相关定向测试均通过。

## 覆盖点

- 镜像传输：平台归一化/匹配（含 arm variant 与未知 variant 规则）、镜像信息模板回退（含 `map has no entry for key` 变体缺失与 nerdctl inspect）、引擎平台读取（Docker info / Podman info / version / uname / Windows 跳过 uname）、`IsImageNotFound` 区分明确 not-found（含 nerdctl 多行错误）与传输/引擎/解析失败、命令构造与引用校验（Docker/Podman/nerdctl save/load，含 k8s 命名空间）、运行时白名单（允许 Docker/Podman/nerdctl/containerd 非 CRI，拒绝 CRI）、镜像引用仓库/标签解析、语义化版本解析与高低比较、目标同仓库标签读取与过滤、多来源镜像与多目标的任务规划（只生成兼容平台组合、取消勾选目标后任务减少）、目标逐镜像结果与版本提示（每个就绪来源镜像列出：不兼容跳过、同 ID 跳过、同名标签不同 ID 需确认覆盖、同仓库标签同 ID 仅标签不同、ID 不同比较升级/降级、同版本号不同 ID、目标不存在将加载）、逐项覆盖确认绑定目标 ID 且取消/过期确认被拒绝、加载前重查目标 ID 阻止未确认覆盖或变化标签、目标标签变化失败重试重新探测、加载后 ID/平台校验、流式管线成功/来源失败/目标失败/用户取消/停滞看门狗、目标资格判断（匹配、不匹配、探测中、源镜像未就绪）、目标搜索过滤、初始目标仅包含已打开会话主机、未连接主机通过可搜索下拉框添加、后台直连与内联登录状态机（主机密钥/密码或问答/私钥口令/安全密钥及取消）、窗口线程凭证解析与一次性 TOTP 响应不进入可复用缓存、已保存主机密码/共享凭证/私钥口令首次提问自动回答且被拒后不再重试、多因素问答留给用户、刷新时检测已借用会话断开与自有连接失效、批量取消后剩余任务标记取消且只记录已开始任务、历史记录追加/裁剪/清理校验及重启恢复、错误文案映射、工具窗口或主窗口关闭时取消探测与任务并释放自有连接、独立窗口从 owner 读取主机与选项。
- 监控网络：IPv4/IPv6 地址拆分与首个地址选择、完整浮窗提示（隐藏字段按行展示、不含收发数值）、列默认集合与不可取消的接口列、列宽布局不溢出、活动判定与速率/累计文本、名称/地址/元数据/速率/累计过滤与排序（缺失值始终最后、IP 数值序、IPv4 优先）、仪表盘过滤排序、详细与简洁视图共享可聚焦 Viva 可排序表头（Tab 可达、Enter/Space 切换排序方向）、仪表盘高度包含搜索行、经典面板 `refilterNetworks`、监控颜色测试包含 `netRX/netTX`；`remotestats` 解析测试覆盖 MAC/网关/掩码（IPv4 前缀/点分/十六进制、IPv6 前缀）及无效值丢弃。
- i18n：四种语言（简体中文、英文、繁体中文、俄文）全部新增键非空；英文/中文/俄文翻译检查通过。

## 限制

- 未在真实双向 SSH 主机上执行 `docker save | docker load` 端到端传输；流式管线用测试替身覆盖了成功、双端失败、取消与停滞场景，SSH 层 `PipeCommandResult` 有独立单测。
- 未在真实 nerdctl/containerd 或 Podman 主机上执行端到端传输；运行时命令构造与 inspect 模板回退由单元测试覆盖。
- 未对真实 GUI 窗口做截图级视觉验收；布局高度、点击命中与排序状态通过单元测试与代码复核验证。
- 详情采样约 5 秒一次，活动灯只表示最近采样窗口是否有流量。
- 仍不支持 sudo、Windows 主机与 CRI 运行时；多镜像/多目标为串行任务队列，非并发传输；不落临时 tar、不计算 tar 哈希、不支持断点续传；持久化仅保留已完成/失败/取消的任务结果，运行中的任务不会在重启后恢复。
