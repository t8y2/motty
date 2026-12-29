package i18n

type MonitorMessages struct {
	DeviceConsole, DevicePrompt, DevicePaging                                           string
	DeviceOpenFailed, DeviceRefused, DeviceTimeout, DeviceEnded                         string
	DeviceOutputLimit, DeviceEmpty, DeviceUnrecognized                                  string
	AvailableMemory, LoadAverages, Uptime                                               string
	UnsupportedPlatform                                                                 string
	PrimaryDisk                                                                         string
	PartialCoresFmt                                                                     string
	Overview, CoresTitleFmt, CoresMoreFmt, DiskSection, NetworkSection                  string
	NoCores, Unavailable, LoadUnavailable, LoadShortFmt                                 string
	IntervalLabels                                                                      [4]string
	Title                                                                               string
	CPU, Memory, Disks, Network                                                         string
	LoadFmt, UptimeFmt, CPUCountFmt, CPUPhysicalCountFmt                                string
	MoreDisksFmt, AllNetworks, Hardware                                                 string
	HardwareSystem, HardwareSystemVersion, HardwareKernelVersion                        string
	HardwareLogicalProcessors, HardwarePhysicalMemory                                   string
	GPUMemory, Utilization, Power, Temperature, Processes, NoProcesses                  string
	NoDisks, WaitingDetails, DetailsUnavailable                                         string
	Pause, Resume, Paused, Updated, Interval, IntervalFmt, Retry, NotConnected          string
	GPU, GPUMetricsUnavailable                                                          string
	Collapse                                                                            string
	Logins, LoginsHint, NoLogins, LoginsUnavailable, LoginsTruncated, CurrentSSHLogin   string
	AddressCopied, AddressCopyFailed, AddressCopy                                       string
	ListenSection, NoListens                                                            string
	MemorySwap, ProcessEmpty, ProcessNoMatch                                            string
	ProcessSection, SortBy, SortCPU, SortMemory, SortPID, SortName                      string
	ProcessSearch, ProcessSearchPlaceholder, ProcessFullListHint                        string
	Receive, Send                                                                       string
	NetworkSearch, NetworkSearchPlaceholder, NetworkNoMatch                             string
	NetworkSortDefault, NetworkSortActivity, NetworkSortName, NetworkSortAddress        string
	NetworkSortReceive, NetworkSortSend, NetworkSortReceivedTotal, NetworkSortSentTotal string
	MemoryInfoSection                                                                   string
	MemoryTotal, MemoryFree, MemoryBuffers, MemoryCached, MemoryAvailable               string
	Read, Write                                                                         string
}

var chineseMonitor = MonitorMessages{
	DeviceConsole: "监控控制台", DevicePrompt: "设备提示符", DevicePaging: "关闭分页",
	DeviceOpenFailed: "无法打开会话", DeviceRefused: "设备拒绝会话", DeviceTimeout: "等待响应超时", DeviceEnded: "会话中断",
	DeviceOutputLimit: "输出超出限制", DeviceEmpty: "未返回数据", DeviceUnrecognized: "无法识别返回内容",
	AvailableMemory: "可用内存", LoadAverages: "负载（1 / 5 / 15 分钟）", Uptime: "运行时长",
	UnsupportedPlatform: "当前监控支持 Linux、macOS 和 Windows，此主机暂不支持。",
	PrimaryDisk:         "主磁盘",
	PartialCoresFmt:     "查看已采集的 %d / %d 核",
	Overview:            "概览", CoresTitleFmt: "CPU 核心分布（%d核）", CoresMoreFmt: "显示全部 %d 核", DiskSection: "磁盘挂载分区", NetworkSection: "网络接口",
	NoCores: "主机未提供核心读数", Unavailable: "不可用", LoadUnavailable: "负载不可用", LoadShortFmt: "负载 %.2f",
	IntervalLabels: [4]string{"1 秒", "2 秒", "5 秒", "10 秒"},
	Title:          "监控",
	CPU:            "CPU", Memory: "内存", Disks: "磁盘", Network: "网络",
	LoadFmt: "%.2f / %.2f / %.2f", UptimeFmt: "%d天%d小时", CPUCountFmt: "%d 逻辑核", CPUPhysicalCountFmt: "%d 物理核",
	MoreDisksFmt: "更多（%d）", AllNetworks: "总流量", Hardware: "硬件信息",
	HardwareSystem: "系统", HardwareSystemVersion: "系统版本", HardwareKernelVersion: "内核版本",
	HardwareLogicalProcessors: "逻辑处理器", HardwarePhysicalMemory: "物理内存",
	GPUMemory: "显存", Utilization: "负载", Power: "功耗", Temperature: "温度", Processes: "GPU 计算进程 / 显存", NoProcesses: "当前没有 GPU 计算进程",
	NoDisks: "没有可用的磁盘信息", WaitingDetails: "正在读取主机信息", DetailsUnavailable: "部分主机信息暂不可用，稍后自动重试",
	Pause: "暂停监控", Resume: "继续监控", Paused: "已暂停", Updated: "自动刷新，刚刚更新", Interval: "刷新间隔", IntervalFmt: "%d 秒", Retry: "重试", NotConnected: "连接到服务器后可查看监控。",
	GPU: "GPU", GPUMetricsUnavailable: "未获取到显卡指标",
	Collapse:      "收起",
	AddressCopied: "地址已复制", AddressCopyFailed: "复制地址失败", AddressCopy: "复制地址",
	Logins: "当前登录用户", LoginsHint: "当前通过终端或远程连接登录到主机的用户", NoLogins: "当前没有终端登录会话", LoginsUnavailable: "无法读取登录会话", LoginsTruncated: "仅显示前 32 条会话", CurrentSSHLogin: "当前 SSH 连接", ListenSection: "监听端口", NoListens: "没有监听端口", MemorySwap: "交换分区", ProcessEmpty: "当前没有进程",
	ProcessSection: "进程", SortBy: "排序方式", SortCPU: "CPU", SortMemory: "内存", SortPID: "PID", SortName: "名称",
	ProcessSearch: "搜索进程", ProcessSearchPlaceholder: "按名称或 PID 搜索", ProcessNoMatch: "没有匹配的进程",
	ProcessFullListHint: "完整进程请打开「容器和进程」查看",
	Receive:             "接收", Send: "发送",
	NetworkSearch: "搜索网络接口", NetworkSearchPlaceholder: "按接口名或 IP 搜索", NetworkNoMatch: "没有匹配的网络接口",
	NetworkSortDefault: "默认顺序", NetworkSortActivity: "按活动排序", NetworkSortName: "接口名", NetworkSortAddress: "IP 地址",
	NetworkSortReceive: "接收速率", NetworkSortSend: "发送速率", NetworkSortReceivedTotal: "累计接收", NetworkSortSentTotal: "累计发送",
	MemoryInfoSection: "内存信息",
	MemoryTotal:       "总内存", MemoryFree: "空闲", MemoryBuffers: "缓冲区", MemoryCached: "页面缓存", MemoryAvailable: "可用",
	Read: "读取", Write: "写入",
}

var englishMonitor = MonitorMessages{
	DeviceConsole: "Monitor console", DevicePrompt: "Device prompt", DevicePaging: "Disable paging",
	DeviceOpenFailed: "Could not open session", DeviceRefused: "Session refused", DeviceTimeout: "Timed out", DeviceEnded: "Session ended",
	DeviceOutputLimit: "Output limit exceeded", DeviceEmpty: "No data returned", DeviceUnrecognized: "Unrecognized output",
	AvailableMemory: "Available memory", LoadAverages: "Load · 1 / 5 / 15 min", Uptime: "Uptime",
	UnsupportedPlatform: "Monitoring supports Linux, macOS and Windows. This host is not supported yet.",
	PrimaryDisk:         "System disk",
	PartialCoresFmt:     "Show %d / %d available cores",
	Overview:            "Overview", CoresTitleFmt: "CPU cores (%d)", CoresMoreFmt: "Show all %d cores", DiskSection: "Disk volumes", NetworkSection: "Network interfaces",
	NoCores: "Per-core readings unavailable", Unavailable: "Unavailable", LoadUnavailable: "Load unavailable", LoadShortFmt: "Load %.2f",
	IntervalLabels: [4]string{"1s", "2s", "5s", "10s"},
	Title:          "Monitor",
	CPU:            "CPU", Memory: "Memory", Disks: "Disks", Network: "Network",
	LoadFmt: "%.2f / %.2f / %.2f", UptimeFmt: "%dd %dh", CPUCountFmt: "%d logical", CPUPhysicalCountFmt: "%d physical",
	MoreDisksFmt: "More (%d)", AllNetworks: "Total traffic", Hardware: "Hardware",
	HardwareSystem: "System", HardwareSystemVersion: "System version", HardwareKernelVersion: "Kernel version",
	HardwareLogicalProcessors: "Logical processors", HardwarePhysicalMemory: "Physical memory",
	GPUMemory: "VRAM", Utilization: "Load", Power: "Power", Temperature: "Temp", Processes: "GPU compute processes / VRAM", NoProcesses: "No GPU compute processes are running",
	NoDisks: "No disk information available", WaitingDetails: "Reading host information", DetailsUnavailable: "Some host information is unavailable. Retrying automatically.",
	Pause: "Pause monitoring", Resume: "Resume monitoring", Paused: "Paused", Updated: "Auto refresh · just updated", Interval: "Refresh interval", IntervalFmt: "%ds", Retry: "Retry", NotConnected: "Connect to a server to view monitoring.",
	GPU: "GPU", GPUMetricsUnavailable: "No graphics adapter metrics available",
	Collapse:      "Collapse",
	AddressCopied: "Address copied", AddressCopyFailed: "Could not copy address", AddressCopy: "Copy address",
	Logins: "Active login sessions", LoginsHint: "Users currently signed in through a terminal or remote connection", NoLogins: "No active terminal login sessions", LoginsUnavailable: "Login sessions unavailable", LoginsTruncated: "Showing the first 32 sessions", CurrentSSHLogin: "Current SSH connection", ListenSection: "Listening ports", NoListens: "No listening sockets", MemorySwap: "Swap", ProcessEmpty: "No processes",
	ProcessSection: "Processes", SortBy: "Sort by", SortCPU: "CPU", SortMemory: "Memory", SortPID: "PID", SortName: "Name",
	ProcessSearch: "Search processes", ProcessSearchPlaceholder: "Search by name or PID", ProcessNoMatch: "No processes match",
	ProcessFullListHint: "Open Containers & processes for the full list",
	Receive:             "Receive", Send: "Send",
	NetworkSearch: "Search network interfaces", NetworkSearchPlaceholder: "Search by interface or IP", NetworkNoMatch: "No interfaces match",
	NetworkSortDefault: "Default order", NetworkSortActivity: "Sort by activity", NetworkSortName: "Interface", NetworkSortAddress: "IP address",
	NetworkSortReceive: "Receive rate", NetworkSortSend: "Send rate", NetworkSortReceivedTotal: "Total received", NetworkSortSentTotal: "Total sent",
	MemoryInfoSection: "Memory",
	MemoryTotal:       "Total", MemoryFree: "Free", MemoryBuffers: "Buffers", MemoryCached: "Cached", MemoryAvailable: "Available",
	Read: "Read", Write: "Write",
}
