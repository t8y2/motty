package i18n

type KVMMessages struct {
	Title       string
	Name        string
	Source      string
	Status      string
	All         string
	Running     string
	Stopped     string
	Paused      string
	Search      string
	Details     string
	Empty       string
	Loading     string
	Missing     string
	Permission  string
	Timeout     string
	Failed      string
	Malformed   string
	Conflict    string
	Verify      string
	Partial     string
	Start       string
	Shutdown    string
	Force       string
	Reboot      string
	Pause       string
	Resume      string
	Risk        string
	Requested   string
	Confirm     string
	Cancel      string
	Back        string
	Edit        string
	Save        string
	Saving      string
	Saved       string
	NextBoot    string
	Rename      string
	Dirty       string
	Discard     string
	Resources   string
	Networks    string
	Disks       string
	MaxCPU      string
	Memory      string
	MemoryLabel string
	Maximum     string
	Mode        string
	Model       string
	Sockets     string
	Cores       string
	Threads     string
	Notes       string
	BadName     string
	BadCPU      string
	BadMemory   string
	BadNotes    string
	Definition  string
	Inventory   string
	ReadOnly    string
}

var englishKVM = KVMMessages{
	Title:       "KVM management",
	Name:        "Name",
	Source:      "Manager",
	Status:      "Status",
	All:         "All",
	Running:     "Running",
	Stopped:     "Stopped",
	Paused:      "Paused",
	Search:      "Search name or ID",
	Details:     "View details",
	Empty:       "No virtual machines found",
	Loading:     "Reading host…",
	Missing:     "Neither virsh nor qm is installed or on PATH.",
	Permission:  "Check the SSH account’s libvirt or Proxmox permissions.",
	Timeout:     "Request timed out. Refresh to check the result.",
	Failed:      "Remote command failed. Check the connection and manager, then refresh.",
	Malformed:   "Unexpected manager output or unsupported configuration.",
	Conflict:    "The guest changed. Reload its details before retrying.",
	Verify:      "Changes could not be verified. Reload before retrying.",
	Partial:     "Renamed. Other changes are unconfirmed. Reload to check.",
	Start:       "Start",
	Shutdown:    "Shut down",
	Force:       "Force stop",
	Reboot:      "Reboot",
	Pause:       "Pause",
	Resume:      "Resume",
	Risk:        "Immediate power loss can destroy unsaved data.",
	Requested:   "Request sent. Refresh to check the guest state.",
	Confirm:     "Confirm",
	Cancel:      "Cancel",
	Back:        "Back to list",
	Edit:        "Edit configuration",
	Save:        "Save configuration",
	Saving:      "Applying changes…",
	Saved:       "Saved and verified",
	NextBoot:    "Persistent settings. A full shutdown and start may be required.",
	Rename:      "Renaming does not rename disk files. Shut down libvirt guests to rename.",
	Dirty:       "Unsaved changes",
	Discard:     "Discard changes?",
	Resources:   "Compute resources",
	Networks:    "Network",
	Disks:       "Disks",
	MaxCPU:      "Maximum vCPUs",
	Memory:      "Memory (MiB)",
	MemoryLabel: "Memory",
	Maximum:     "Maximum (MiB)",
	Mode:        "CPU mode",
	Model:       "CPU model",
	Sockets:     "Sockets",
	Cores:       "Cores per socket",
	Threads:     "Threads per core",
	Notes:       "Description",
	BadName:     "Invalid or unavailable name",
	BadCPU:      "Check vCPU count, maximum, topology and model.",
	BadMemory:   "Use positive MiB values within the maximum.",
	BadNotes:    "Invalid or oversized description",
	Definition:  "Persistent XML",
	Inventory:   "Virtual machines",
	ReadOnly:    "This connection does not support configuration writes.",
}

var chineseKVM = KVMMessages{
	Title:       "KVM 管理",
	Name:        "虚拟机名称",
	Source:      "管理器",
	Status:      "状态",
	All:         "全部",
	Running:     "运行中",
	Stopped:     "已关机",
	Paused:      "已暂停",
	Search:      "搜索名称或 ID",
	Details:     "查看详情",
	Empty:       "未发现虚拟机",
	Loading:     "正在读取主机信息…",
	Missing:     "未找到 virsh 或 qm，请检查安装和 PATH。",
	Permission:  "请检查 SSH 用户的 libvirt 或 Proxmox 权限。",
	Timeout:     "请求超时，请刷新核对结果。",
	Failed:      "远程操作失败，请检查连接和管理服务并刷新核对。",
	Malformed:   "无法识别管理器输出或配置格式。",
	Conflict:    "虚拟机已变更，请重新读取详情后再操作。",
	Verify:      "无法确认变更结果，请重新读取后再操作。",
	Partial:     "名称已修改，其他配置尚未确认，请重新读取。",
	Start:       "启动",
	Shutdown:    "正常关机",
	Force:       "强制关机",
	Reboot:      "重启",
	Pause:       "暂停",
	Resume:      "恢复",
	Risk:        "将立即断电，可能丢失未保存的数据。",
	Requested:   "请求已发送，请刷新核对虚拟机状态。",
	Confirm:     "确认",
	Cancel:      "取消",
	Back:        "返回列表",
	Edit:        "编辑配置",
	Save:        "保存配置",
	Saving:      "正在提交变更…",
	Saved:       "已保存并验证",
	NextBoot:    "持久配置可能需要完整关机后再启动才生效。",
	Rename:      "重命名不会修改磁盘文件名。libvirt 虚拟机需先关机才能改名。",
	Dirty:       "有未保存的修改",
	Discard:     "放弃未保存的修改？",
	Resources:   "计算资源",
	Networks:    "网络",
	Disks:       "磁盘",
	MaxCPU:      "最大 vCPU",
	Memory:      "内存 (MiB)",
	MemoryLabel: "内存",
	Maximum:     "最大内存 (MiB)",
	Mode:        "CPU 模式",
	Model:       "CPU 型号",
	Sockets:     "插槽",
	Cores:       "每插槽核心数",
	Threads:     "每核线程数",
	Notes:       "备注",
	BadName:     "名称无效或不可修改",
	BadCPU:      "请检查 vCPU 数量、上限、拓扑和型号。",
	BadMemory:   "内存必须为正数且不超过上限。",
	BadNotes:    "备注包含无效字符或过长",
	Definition:  "持久配置 XML",
	Inventory:   "虚拟机列表",
	ReadOnly:    "当前连接不支持写入配置。",
}
