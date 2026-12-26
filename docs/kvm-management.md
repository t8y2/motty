# SSH 会话中的独立 KVM 管理窗口

## 使用方式

连接 SSH 后，在终端工具栏选择「KVM 管理」，也可以在命令面板搜索 KVM。窗口绑定打开它的 SSH 连接。重复点击会激活已有窗口，切换到其他主机不会改变操作目标。关闭管理窗口保留原终端，原连接断开时窗口随之关闭。

只有打开窗口、刷新和确认操作时才执行远程命令。无常驻轮询、额外 SSH 连接或自动 sudo。交互式专用会话、设备控制台和 Windows 主机不提供此入口。

## 发现和查看

- 列表展示名称、CPU、内存、网络、磁盘、状态和来源。可以按名称或标识搜索，按全部、运行中、已关机和已暂停筛选。底部显示匹配数量和总数。
- 网络列显示网卡接入的 libvirt 网络名或网桥名（Proxmox 为 `bridge=`），运行中实例尽力读取 IPv4 地址；取不到时仅显示来源。不展示 MAC 地址、虚拟机内部网卡名、宿主机接口名或 IPv6。
- libvirt 桥接网卡未通过 `virsh domifaddr` 获取 IPv4 时，按网桥名和 MAC 匹配宿主机的 `ip -4 neigh show` 结果。命令执行失败时改读 `/proc/net/arp`。每次刷新按需读取一次，不主动探测网络。邻居表中的 `STALE` 地址是缓存记录，不代表虚拟机当前可达。
- 磁盘列显示 `target` 与配置容量（Proxmox 读取配置中的 `size=`，libvirt 运行中通过 `virsh domblkinfo` 读取 Capacity，关机时容量显示「—」）。不展示宿主机实际占用或 guest 文件系统用量。
- 首选当前 SSH 账号默认 URI 下的 libvirt。通过 `virsh -q list --all --table --uuid` 读取包含关机实例的列表。旧版不支持组合参数时，通过 `list --all --uuid`、`domname` 和 `domstate` 读取。每次刷新只展示第一个有结果的管理器。
- 未找到 libvirt 实例或读取失败时尝试 `qm list`。Proxmox 列表按本机 VMID 定位，不聚合整个集群。
- 每次操作限时 20 秒，每条命令最多读取 1 MiB。刷新期间保留原列表，失败时提示原因。可重新刷新。

## 修改资源

- 列表中的 CPU 和内存可直接编辑，选中虚拟机后点击「保存配置」写入。保存前会重新读取定义并核对冲突。
- vCPU 不能超过当前配置允许的上限。内存以 MiB 为单位且必须为正数；保存时会同时更新目标内存与最大内存。
- 保存后回读检查并刷新列表。表单展示持久定义，不代表实时资源占用。不主动热插拔或自动重启。部分改动需完整关机再启动。
- libvirt 写回前读取带敏感属性的完整定义，仅用于本次写操作，不展示、不记录。通过 XML 解析器定位允许修改的字段，保留其余 XML 字节，使用 SSH 标准输入和受限临时文件执行 `virsh define --validate`，正常退出时清理。需要具有读取完整定义和重新定义域的权限。
- Proxmox 使用 `qm set` 和配置摘要检查并发修改。支持写入的连接必须提供 `RunCommandInput`。
- 不提供名称、CPU 拓扑/模式/型号、备注或 XML 的编辑入口。写入前检查无法消除 libvirt 外部并发修改的全部风险。

## 电源操作

| 状态 | 可用操作 |
| --- | --- |
| 已关机 | 启动 |
| 运行中 | 正常关机、重启 |

每次操作要求确认名称和标识。正常关机超时不会升级成强制操作。请求提交后重新读取列表，异步关机或重启需稍后刷新确认。超时或中断时先核对实际状态再决定是否重试。

## 诊断和测试

GoLand 控制台查找 `motty: KVM request failed`。命令失败记录阶段、退出码和预设诊断信息，例如 `virsh list (exit=1): permission denied`。不打印命令输入或完整远端响应。排查时使用相同账号、相同连接 URI 和非交互环境核对 PATH、libvirt 服务、权限及命令版本。

```sh
go test ./internal/kvm ./internal/i18n
go test ./internal/workbench -run 'TestKVM|TestToolbar'
go vet ./internal/kvm ./internal/i18n ./internal/workbench
```

提交前在可丢弃的测试虚拟机上逐项核对：

- 无管理器、空列表、没有权限、旧版 virsh、已关机实例和多词状态。
- 重复打开、切换 SSH 会话、筛选、内联修改资源并保存，以及刷新时断开连接。
- 对比保存前后的定义，核对仅目标字段变化和配置冲突。
- 分别验证 libvirt 和 Proxmox 的行内保存、列宽拖动和电源操作。

## 范围

独立模块位于 `internal/kvm` 和 `internal/workbench/kvm_*.go`。入口、生命周期和翻译接入工作台通用机制。暂不提供任意 XML 写入、删除、迁移、快照、磁盘管理、控制台或自动提权。

命令参考：[libvirt virsh](https://libvirt.org/manpages/virsh.html)、[Proxmox qm](https://pve.proxmox.com/pve-docs/qm.1.html)。
