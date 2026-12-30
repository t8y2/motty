package i18n

type DashboardMessages struct {
	Display, DisplayHint, DisplayViews, RestoreDisplay, NoDisplay, Fan, GPUUnavailable  string
	GPUAll, GPUSingle                                                                   string
	MountCount                                                                          string
	SelectMatches, SortBy                                                               string
	UnavailableHosts                                                                    string
	NamePlaceholder, NotePlaceholder                                                    string
	AllGroups, Ungrouped, GroupFilter, SelectedOnly, PickerCount                        string
	OrderTab, OrderHint                                                                 string
	AddHosts, AddHint, Sort, SortPanel                                                  string
	Selected, View, Metrics, Usage                                                      string
	Host, Mount, Interface, Address, Used, Total, Available, ReceivedTotal, SentTotal   string
	NetworkSearch, NetworkSearchPlaceholder, NetworkNoMatch, SortByActivity             string
	IPv4, IPv6, MAC, Gateway, Netmask, NetworkColumns, NetworkColumnsHint               string
	Title, New, Edit, Delete, Start, Stop, Simple, Detailed, Search                     string
	Name, Note, Hosts, HostSearch, Create, Save, Empty, EmptyHint                       string
	NameRequired, DuplicateName, HostsRequired, DeletePrompt                            string
	Sampling, Retention, Every, Minutes, Hours, Count, Collecting                       string
	Waiting, Connecting, Live, Stopped, Failed, Unsupported, Missing, Updated           string
	CPU, Memory, Disk, Network, Receive, Send, Read, Write, Terminal, Retry, PickerHint string
	ResizeColumn                                                                        string
}

var chineseDashboard = DashboardMessages{
	MountCount: "%d 个挂载点",
	Display:    "显示信息", DisplayHint: "隐藏后停止对应采集", DisplayViews: "简洁与详细视图共用", RestoreDisplay: "恢复默认", NoDisplay: "尚未选择显示信息", Fan: "风扇", GPUUnavailable: "主机尚未报告 GPU",
	GPUAll: "纵向排列多卡数据", GPUSingle: "单卡视图",
	SelectMatches: "全选匹配主机", SortBy: "排序方式",
	UnavailableHosts: "不可用主机",
	NamePlaceholder:  "例如：生产环境、个人实验室", NotePlaceholder: "例如：Web、API 与数据库主机",
	AllGroups: "全部分组", Ungrouped: "未分组", GroupFilter: "分组筛选", SelectedOnly: "仅已选", PickerCount: "已选 %d，显示 %d / %d",
	AddHosts: "添加到监控面板", AddHint: "添加已选的 %d 台 SSH 主机", Sort: "主机排序", OrderTab: "排列顺序", OrderHint: "拖动手柄调整顺序，或聚焦手柄后用上下方向键移动；顺序同时应用于简洁和详细视图，保存后生效。", SortPanel: "调整 %s 的位置",
	Selected: "已选 %d 台", View: "视图", Metrics: "资源指标", Usage: "使用率",
	Host: "主机", Mount: "挂载路径", Interface: "网络接口", Address: "IP 地址", Used: "已用", Total: "总容量", Available: "可用", ReceivedTotal: "累计接收", SentTotal: "累计发送",
	NetworkSearch: "搜索网络接口", NetworkSearchPlaceholder: "按接口名或 IP 搜索", NetworkNoMatch: "没有匹配的网络接口", SortByActivity: "按活动排序",
	IPv4: "IPv4", IPv6: "IPv6", MAC: "MAC", Gateway: "网关", Netmask: "掩码", NetworkColumns: "选择显示列", NetworkColumnsHint: "勾选网络表显示的数据列；网络接口始终显示",
	Title: "监控", New: "新建面板", Edit: "编辑当前面板", Delete: "删除当前面板", Start: "开始监控", Stop: "停止监控", Simple: "简洁", Detailed: "详细", Search: "搜索主机、地址或标签",
	Name: "面板名称", Note: "备注（可选）", Hosts: "选择主机", HostSearch: "搜索名称、地址或分组", Create: "创建面板", Save: "保存更改", Empty: "把主机状态汇成一屏", EmptyHint: "按环境或用途建立面板，集中查看多台主机的资源变化。",
	NameRequired: "请输入面板名称（最多 40 字）", DuplicateName: "已存在同名面板", HostsRequired: "请至少选择一台 SSH 主机", DeletePrompt: "删除此监控面板？采集将停止并清除面板历史。",
	Sampling: "采集", Retention: "保留", Every: "每 %d 秒", Minutes: "%d 分钟", Hours: "%d 小时", Count: "共 %d 台主机", Collecting: "%d / %d 主机采集中",
	Waiting: "未开始", Connecting: "连接中", Live: "监控中", Stopped: "已停止", Failed: "采集失败", Unsupported: "暂不支持采集", Missing: "主机已移除", Updated: "最近更新",
	CPU: "CPU", Memory: "内存", Disk: "磁盘", Network: "网络收发", Receive: "接收", Send: "发送", Read: "读取", Write: "写入", Terminal: "打开终端", Retry: "重试", PickerHint: "可跨分组选择 SSH 主机。创建后点击“开始监控”才会连接并采集。", ResizeColumn: "调整列宽",
}
var englishDashboard = DashboardMessages{
	MountCount: "%d mounts",
	Display:    "Display information", DisplayHint: "Only selected metrics are collected", DisplayViews: "Shared by both views", RestoreDisplay: "Restore defaults", NoDisplay: "No information selected", Fan: "Fan", GPUUnavailable: "No GPU reported by this host",
	GPUAll: "Show every GPU in a vertical column", GPUSingle: "Single GPU view",
	SelectMatches: "Select all matches", SortBy: "Sort hosts by",
	UnavailableHosts: "Unavailable hosts",
	NamePlaceholder:  "e.g. Production or Home lab", NotePlaceholder: "e.g. Web, API and database hosts",
	AllGroups: "All groups", Ungrouped: "Ungrouped", GroupFilter: "Filter by group", SelectedOnly: "Selected", PickerCount: "%d selected · %d / %d shown",
	AddHosts: "Add to monitoring panel", AddHint: "Add %d selected SSH hosts", Sort: "Host order", OrderTab: "Arrange hosts", OrderHint: "Drag a handle to reorder, or focus it and use the arrow keys. The order applies to both views after saving.", SortPanel: "Reorder %s",
	Selected: "%d selected", View: "View", Metrics: "Resource metrics", Usage: "Usage",
	Host: "Host", Mount: "Mount", Interface: "Interface", Address: "IP address", Used: "Used", Total: "Total", Available: "Available", ReceivedTotal: "Total received", SentTotal: "Total sent",
	NetworkSearch: "Search network interfaces", NetworkSearchPlaceholder: "Search by interface or IP", NetworkNoMatch: "No interfaces match", SortByActivity: "Sort by activity",
	IPv4: "IPv4", IPv6: "IPv6", MAC: "MAC", Gateway: "Gateway", Netmask: "Netmask", NetworkColumns: "Columns", NetworkColumnsHint: "Choose the network table columns. Interface is always shown.",
	Title: "Monitor", New: "New panel", Edit: "Edit current panel", Delete: "Delete current panel", Start: "Start monitoring", Stop: "Stop monitoring", Simple: "Simple", Detailed: "Detailed", Search: "Search hosts, addresses or tags",
	Name: "Panel name", Note: "Note (optional)", Hosts: "Select hosts", HostSearch: "Search name, address or group", Create: "Create panel", Save: "Save changes", Empty: "Your hosts, at a glance", EmptyHint: "Group hosts by environment or purpose and follow their resource usage together.",
	NameRequired: "Enter a panel name (up to 40 characters)", DuplicateName: "A panel with this name already exists", HostsRequired: "Select at least one SSH host", DeletePrompt: "Delete this monitoring panel? Collection will stop and its history will be cleared.",
	Sampling: "Sample", Retention: "Retain", Every: "Every %ds", Minutes: "%d min", Hours: "%d h", Count: "%d hosts", Collecting: "%d / %d hosts collecting",
	Waiting: "Not started", Connecting: "Connecting", Live: "Monitoring", Stopped: "Stopped", Failed: "Collection failed", Unsupported: "Unsupported", Missing: "Host removed", Updated: "Updated",
	CPU: "CPU", Memory: "Memory", Disk: "Disk", Network: "Network", Receive: "Receive", Send: "Send", Read: "Read", Write: "Write", Terminal: "Open terminal", Retry: "Retry", PickerHint: "Select SSH hosts across groups. Creating a panel does not connect; use Start monitoring.", ResizeColumn: "Resize host column",
}
