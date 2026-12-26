package i18n

type KVMMessages struct {
	Title                string
	Name                 string
	Source               string
	Status               string
	All                  string
	Running              string
	Stopped              string
	Paused               string
	Search               string
	Details              string
	Empty                string
	Loading              string
	Missing              string
	Permission           string
	Timeout              string
	Failed               string
	Malformed            string
	Conflict             string
	Verify               string
	Partial              string
	Start                string
	Shutdown             string
	Force                string
	Reboot               string
	RebootDetail         string
	Pause                string
	Resume               string
	Risk                 string
	Requested            string
	Confirm              string
	Cancel               string
	Back                 string
	Edit                 string
	Save                 string
	Saving               string
	Saved                string
	NextBoot             string
	Rename               string
	Dirty                string
	Discard              string
	Resources            string
	Networks             string
	Disks                string
	MaxCPU               string
	Memory               string
	MemoryLabel          string
	Maximum              string
	Mode                 string
	Model                string
	Sockets              string
	Cores                string
	Threads              string
	Notes                string
	BadName              string
	BadCPU               string
	BadMemory            string
	BadNotes             string
	NoteTooLong          string
	Definition           string
	Inventory            string
	ReadOnly             string
	CPURequired          string
	CPUInteger           string
	CPURange             string
	CPUTopology          string
	MemoryRequired       string
	MemoryNumber         string
	MemoryRange          string
	InvalidConfiguration string
	SavedRestart         string
	DiscardEdits         string
}

var englishKVM = KVMMessages{
	Title:                "KVM management",
	Name:                 "Name",
	Source:               "Manager",
	Status:               "Status",
	All:                  "All",
	Running:              "Running",
	Stopped:              "Stopped",
	Paused:               "Paused",
	Search:               "Search name or ID",
	Details:              "View details",
	Empty:                "No virtual machines found",
	Loading:              "Reading host…",
	Missing:              "Neither virsh nor qm is installed or on PATH.",
	Permission:           "Check the SSH account’s libvirt or Proxmox permissions.",
	Timeout:              "Request timed out. Refresh to check the result.",
	Failed:               "Remote command failed. Check the connection and manager, then refresh.",
	Malformed:            "Unexpected manager output or unsupported configuration.",
	Conflict:             "The guest changed. Reload its details before retrying.",
	Verify:               "Changes could not be verified. Reload before retrying.",
	Partial:              "Renamed. Other changes are unconfirmed. Reload to check.",
	Start:                "Start",
	Shutdown:             "Shut down",
	Force:                "Force stop",
	Reboot:               "Reboot",
	RebootDetail:         "Reboot shuts down the guest fully, then starts it again. It does not run reboot inside the guest.",
	Pause:                "Pause",
	Resume:               "Resume",
	Risk:                 "Immediate power loss can destroy unsaved data.",
	Requested:            "Request sent. Refresh to check the guest state.",
	Confirm:              "Confirm",
	Cancel:               "Cancel",
	Back:                 "Back to list",
	Edit:                 "Edit configuration",
	Save:                 "Save configuration",
	Saving:               "Applying changes…",
	Saved:                "Saved and verified",
	NextBoot:             "Persistent settings. A full shutdown and start may be required.",
	Rename:               "Renaming does not rename disk files. Shut down libvirt guests to rename.",
	Dirty:                "Unsaved changes",
	Discard:              "Discard changes?",
	Resources:            "Compute resources",
	Networks:             "Network",
	Disks:                "Disks",
	MaxCPU:               "Maximum vCPUs",
	Memory:               "Memory (MiB)",
	MemoryLabel:          "Memory",
	Maximum:              "Maximum (MiB)",
	Mode:                 "CPU mode",
	Model:                "CPU model",
	Sockets:              "Sockets",
	Cores:                "Cores per socket",
	Threads:              "Threads per core",
	Notes:                "Notes",
	BadName:              "Invalid or unavailable name",
	BadCPU:               "Check vCPU count, maximum, topology and model.",
	BadMemory:            "Use positive MiB values within the maximum.",
	BadNotes:             "Invalid or oversized description",
	Definition:           "Persistent XML",
	Inventory:            "Virtual machines",
	ReadOnly:             "This connection does not support configuration writes.",
	CPURequired:          "Enter a CPU count.",
	CPUInteger:           "CPU count must be a whole number.",
	CPURange:             "CPU count must be between 1 and 65535.",
	CPUTopology:          "The current CPU topology cannot be adjusted to this count.",
	MemoryRequired:       "Enter a memory size in MiB.",
	MemoryNumber:         "Memory must be a valid number.",
	MemoryRange:          "Memory must be positive and no larger than the configured maximum.",
	InvalidConfiguration: "Invalid configuration. Check the values and try again.",
	SavedRestart:         "Saved and verified. Shut down and start the guest to apply.",
	DiscardEdits:         "Discard edits",
	NoteTooLong:          "Notes can be at most 30 characters.",
}

var chineseKVM = KVMMessages{
	Title:                "KVM 管理",
	Name:                 "虚拟机名称",
	Source:               "管理器",
	Status:               "状态",
	All:                  "全部",
	Running:              "运行中",
	Stopped:              "已关机",
	Paused:               "已暂停",
	Search:               "搜索名称或 ID",
	Details:              "查看详情",
	Empty:                "未发现虚拟机",
	Loading:              "正在读取主机信息…",
	Missing:              "未找到 virsh 或 qm，请检查安装和 PATH。",
	Permission:           "请检查 SSH 用户的 libvirt 或 Proxmox 权限。",
	Timeout:              "请求超时，请刷新核对结果。",
	Failed:               "远程操作失败，请检查连接和管理服务并刷新核对。",
	Malformed:            "无法识别管理器输出或配置格式。",
	Conflict:             "虚拟机已变更，请重新读取详情后再操作。",
	Verify:               "无法确认变更结果，请重新读取后再操作。",
	Partial:              "名称已修改，其他配置尚未确认，请重新读取。",
	Start:                "启动",
	Shutdown:             "正常关机",
	Force:                "强制关机",
	Reboot:               "重启",
	RebootDetail:         "重启会先正常关机，等待虚拟机完全关闭后再启动，不是执行虚拟机内的 reboot。",
	Pause:                "暂停",
	Resume:               "恢复",
	Risk:                 "将立即断电，可能丢失未保存的数据。",
	Requested:            "请求已发送，请刷新核对虚拟机状态。",
	Confirm:              "确认",
	Cancel:               "取消",
	Back:                 "返回列表",
	Edit:                 "编辑配置",
	Save:                 "保存配置",
	Saving:               "正在提交变更…",
	Saved:                "已保存并验证",
	NextBoot:             "持久配置可能需要完整关机后再启动才生效。",
	Rename:               "重命名不会修改磁盘文件名。libvirt 虚拟机需先关机才能改名。",
	Dirty:                "有未保存的修改",
	Discard:              "放弃未保存的修改？",
	Resources:            "计算资源",
	Networks:             "网络",
	Disks:                "磁盘",
	MaxCPU:               "最大 vCPU",
	Memory:               "内存 (MiB)",
	MemoryLabel:          "内存",
	Maximum:              "最大内存 (MiB)",
	Mode:                 "CPU 模式",
	Model:                "CPU 型号",
	Sockets:              "插槽",
	Cores:                "每插槽核心数",
	Threads:              "每核线程数",
	Notes:                "备注",
	BadName:              "名称无效或不可修改",
	BadCPU:               "请检查 vCPU 数量、上限、拓扑和型号。",
	BadMemory:            "内存必须为正数且不超过上限。",
	BadNotes:             "备注包含无效字符或过长",
	Definition:           "持久配置 XML",
	Inventory:            "虚拟机列表",
	ReadOnly:             "当前连接不支持写入配置。",
	CPURequired:          "请输入 CPU 核心数。",
	CPUInteger:           "CPU 核心数必须是整数。",
	CPURange:             "CPU 核心数必须在 1–65535 之间。",
	CPUTopology:          "当前 CPU 拓扑无法调整为该核心数。",
	MemoryRequired:       "请输入内存容量（MiB）。",
	MemoryNumber:         "内存容量必须是有效数字。",
	MemoryRange:          "内存容量必须为正数，且不超过当前最大内存。",
	InvalidConfiguration: "配置无效，请检查输入后重试。",
	SavedRestart:         "已保存并验证，完整关机并重新启动后生效。",
	DiscardEdits:         "放弃修改",
	NoteTooLong:          "备注最多 30 个字符。",
}
