package i18n

// SettingsSectionMessages holds the category, section, group, summary and
// progressive-disclosure strings of the redesigned Settings workspace.
type SettingsSectionMessages struct {
	CatLayout string

	NavBasics       string
	NavWorkbench    string
	NavIntelligence string
	NavSystem       string

	AdvancedExpand   string
	AdvancedCollapse string

	ModifiedPillFmt  string
	ModifiedTitleFmt string
	ModifiedBackFmt  string
	ModifiedGroup    string
	ModifiedEmpty    string
	ModifiedJump     string
	ModifiedReset    string
	ModifiedResetAll string

	GeneralLanguageGroup  string
	GeneralLifecycleGroup string
	GeneralAdvancedGroup  string

	LayoutModeGroup        string
	LayoutFullSub          string
	LayoutTerminalOnlySub  string
	LayoutTabsGroup        string
	LayoutNavToolbarsGroup string
	LayoutAdvancedGroup    string

	AppearanceThemeGroup string
	AppearanceStyleGroup string

	TerminalLookGroup      string
	TerminalTypeInputGroup string
	TerminalShellGroup     string
	TerminalAdvancedGroup  string
	FindSummaryRow         string
	FindCustomize          string

	ConnDefaultsGroup         string
	ConnLifecycleGroup        string
	ConnRoutingGroup          string
	ConnAdvancedGroup         string
	HostTagsSummaryFmt        string
	HostTagsManage            string
	HostTagsInlinePlaceholder string

	FilesEditTransferGroup string
	FilesAdvancedGroup     string

	AIDefaultModelGroup    string
	AIDefaultModelRow      string
	AIDefaultModelDesc     string
	AIDefaultModelNone     string
	AIDefaultModelSearchPH string
	AIWorkbenchGroup       string
	AIProviderActiveFmt    string
	AIProviderOff          string
	AIAdvancedGroup        string

	SyncServiceSwitch       string
	SyncScopeSummaryAllFmt  string
	SyncScopeSummaryPartFmt string
	SyncScopeManage         string
	SyncScopeEnableAll      string

	ShortcutsGlobalGroup    string
	ShortcutsTabsGroup      string
	ShortcutsTerminalGroup  string
	ShortcutsToolsGroup     string
	ShortcutsOnlyModified   string
	ShortcutsShowAll        string
	ShortcutsModifiedEmpty  string
	ShortcutsCompletionHelp string
}

var englishSettingsSections = SettingsSectionMessages{
	CatLayout: "Layout & tabs",

	NavBasics:       "Basics & interface",
	NavWorkbench:    "Workbench",
	NavIntelligence: "AI & extensions",
	NavSystem:       "Security & system",

	AdvancedExpand:   "Show",
	AdvancedCollapse: "Hide",

	ModifiedPillFmt:  "Modified %d",
	ModifiedTitleFmt: "Modified settings (%d)",
	ModifiedBackFmt:  "Back to %s",
	ModifiedGroup:    "Settings changed from their defaults",
	ModifiedEmpty:    "All settings match their defaults.",
	ModifiedJump:     "Locate",
	ModifiedReset:    "Reset",
	ModifiedResetAll: "Reset all",

	GeneralLanguageGroup:  "Language",
	GeneralLifecycleGroup: "Startup & window closing",
	GeneralAdvancedGroup:  "Advanced system options",

	LayoutModeGroup:        "Workspace mode",
	LayoutFullSub:          "Hosts, SFTP, monitor, keychain, port forwarding and AI",
	LayoutTerminalOnlySub:  "Hides remote panels for a focused local terminal",
	LayoutTabsGroup:        "Session tab layout",
	LayoutNavToolbarsGroup: "Navigation & toolbars",
	LayoutAdvancedGroup:    "Tab shortcuts, split limit & notifications",

	AppearanceThemeGroup: "Appearance theme",
	AppearanceStyleGroup: "Style & interface typography",

	TerminalLookGroup:      "Terminal colors & background",
	TerminalTypeInputGroup: "Typography, cursor & input",
	TerminalShellGroup:     "Local shell & smart assist",
	TerminalAdvancedGroup:  "Advanced rendering, protocols & compatibility",
	FindSummaryRow:         "Find highlight style",
	FindCustomize:          "Customize…",

	ConnDefaultsGroup:         "SSH defaults & keepalive",
	ConnLifecycleGroup:        "Session lifecycle & startup",
	ConnRoutingGroup:          "Agent, proxy & host sync",
	ConnAdvancedGroup:         "Connection sharing & tunnel browser",
	HostTagsSummaryFmt:        "%d tags",
	HostTagsManage:            "Manage tags…",
	HostTagsInlinePlaceholder: "Type a tag name and press Enter…",

	FilesEditTransferGroup: "Editing, downloads & concurrency",
	FilesAdvancedGroup:     "Columns, preview limit & archiving",

	AIDefaultModelGroup:    "Default reply model",
	AIDefaultModelRow:      "Default model for new chats",
	AIDefaultModelDesc:     "Multiple providers can stay enabled below; their enabled models appear in the chat composer's quick model switcher.",
	AIDefaultModelNone:     "No enabled models",
	AIDefaultModelSearchPH: "Search enabled models…",
	AIWorkbenchGroup:       "Providers & models",
	AIProviderActiveFmt:    "%d models enabled",
	AIProviderOff:          "Disabled",
	AIAdvancedGroup:        "Agent steps, terminal context & redaction",

	SyncServiceSwitch:       "Switch service…",
	SyncScopeSummaryAllFmt:  "All enabled (%d/%d)",
	SyncScopeSummaryPartFmt: "%d of %d enabled",
	SyncScopeManage:         "Choose content…",
	SyncScopeEnableAll:      "Enable all",

	ShortcutsGlobalGroup:    "Global & window",
	ShortcutsTabsGroup:      "Tabs & split panes",
	ShortcutsTerminalGroup:  "Terminal, find & completion",
	ShortcutsToolsGroup:     "Files, AI assistant & broadcast",
	ShortcutsOnlyModified:   "Modified only",
	ShortcutsShowAll:        "Show all",
	ShortcutsModifiedEmpty:  "No customized keyboard shortcuts.",
	ShortcutsCompletionHelp: "Completion list navigation keys",
}

var chineseSettingsSections = SettingsSectionMessages{
	CatLayout: "布局与标签",

	NavBasics:       "基础与界面",
	NavWorkbench:    "核心工作台",
	NavIntelligence: "智能与扩展",
	NavSystem:       "安全与系统",

	AdvancedExpand:   "展开",
	AdvancedCollapse: "收起",

	ModifiedPillFmt:  "已修改 %d",
	ModifiedTitleFmt: "已修改的设置项 (%d)",
	ModifiedBackFmt:  "返回「%s」",
	ModifiedGroup:    "偏离初始默认值的配置",
	ModifiedEmpty:    "所有设置均为初始默认状态。",
	ModifiedJump:     "定位",
	ModifiedReset:    "重置",
	ModifiedResetAll: "全部恢复默认",

	GeneralLanguageGroup:  "语言",
	GeneralLifecycleGroup: "启动与窗口关闭",
	GeneralAdvancedGroup:  "高级系统选项",

	LayoutModeGroup:        "工作台模式",
	LayoutFullSub:          "包含主机、SFTP、监控、密钥链、端口转发与 AI 助手",
	LayoutTerminalOnlySub:  "隐藏远程管理导航，专注极简本地命令行与 AI 问答",
	LayoutTabsGroup:        "会话标签布局",
	LayoutNavToolbarsGroup: "导航栏与工具栏",
	LayoutAdvancedGroup:    "标签快捷键、分屏上限与通知位置",

	AppearanceThemeGroup: "外观主题",
	AppearanceStyleGroup: "风格与界面排版",

	TerminalLookGroup:      "终端配色与背景",
	TerminalTypeInputGroup: "字体、光标与交互",
	TerminalShellGroup:     "本地 Shell 与智能辅助",
	TerminalAdvancedGroup:  "高级渲染、协议与兼容性",
	FindSummaryRow:         "查找高亮样式",
	FindCustomize:          "自定义…",

	ConnDefaultsGroup:         "SSH 默认参数与重连保活",
	ConnLifecycleGroup:        "会话生命周期与启动",
	ConnRoutingGroup:          "密钥代理、网络路由与资产同步",
	ConnAdvancedGroup:         "高级连接复用与隧道浏览器",
	HostTagsSummaryFmt:        "共 %d 个标签",
	HostTagsManage:            "管理标签…",
	HostTagsInlinePlaceholder: "输入新标签名，按回车直接添加…",

	FilesEditTransferGroup: "编辑、下载与并发传输",
	FilesAdvancedGroup:     "列表列配置、预览上限与归档策略",

	AIDefaultModelGroup:    "默认回答模型",
	AIDefaultModelRow:      "新对话默认使用的模型",
	AIDefaultModelDesc:     "下方可同时启用多个服务商，其已开启的模型都会出现在聊天输入框的模型快速切换菜单中。",
	AIDefaultModelNone:     "尚无已启用的模型",
	AIDefaultModelSearchPH: "搜索已启用的模型…",
	AIWorkbenchGroup:       "服务商与模型库",
	AIProviderActiveFmt:    "已启用 %d 个模型",
	AIProviderOff:          "已停用",
	AIAdvancedGroup:        "代理步数、上下文行数与脱敏限制",

	SyncServiceSwitch:       "切换或配置服务…",
	SyncScopeSummaryAllFmt:  "全部开启 (%d/%d)",
	SyncScopeSummaryPartFmt: "已开启 %d / %d 类",
	SyncScopeManage:         "选择内容…",
	SyncScopeEnableAll:      "全部开启",

	ShortcutsGlobalGroup:    "全局与窗口",
	ShortcutsTabsGroup:      "标签页与分屏窗格",
	ShortcutsTerminalGroup:  "终端编辑、查找与补全",
	ShortcutsToolsGroup:     "文件、AI 助手与广播输入",
	ShortcutsOnlyModified:   "仅看已修改",
	ShortcutsShowAll:        "显示全部",
	ShortcutsModifiedEmpty:  "当前没有已自定义的快捷键。",
	ShortcutsCompletionHelp: "命令补全列表固定导航键",
}
