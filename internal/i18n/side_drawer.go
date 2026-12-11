package i18n

// SideDrawerMessages names the unified terminal side drawer and its settings.
type SideDrawerMessages struct {
	Group, Toggle, Close, Resize, MoreTabs string
	DockPosition, DockPositionDesc         string
	DockLeft, DockRight, DockBottom        string
	Enable, EnableDesc                     string
	TabsRow, TabsHint, TabsSummaryFmt      string
	TabsReset                              string
	AutoOpenRemote, AutoOpenRemoteDesc     string
	AutoOpenLocal, AutoOpenLocalDesc       string
	DefaultTab, DefaultTabDesc             string
	TabMonitor, TabFiles, TabCommands      string
	TabAssistant, TabNotes                 string
	EmptyCommands, Unavailable             string
}

var sideDrawerEnglish = SideDrawerMessages{
	Group:              "Side drawer",
	Toggle:             "Side drawer",
	Close:              "Close side drawer",
	Resize:             "Resize side drawer",
	MoreTabs:           "More drawer tools",
	DockPosition:       "Drawer position",
	DockPositionDesc:   "Choose which edge of the terminal the unified drawer docks to.",
	DockLeft:           "Left",
	DockRight:          "Right",
	DockBottom:         "Bottom",
	Enable:             "Unified side drawer",
	EnableDesc:         "Combine monitor, file transfer, scripts, AI assistant, and notes into one tabbed terminal drawer.",
	TabsRow:            "Drawer tabs",
	TabsHint:           "Drag to reorder or toggle which tools appear in the terminal side drawer.",
	TabsSummaryFmt:     "%d of %d enabled",
	TabsReset:          "Reset defaults",
	AutoOpenRemote:     "Auto-open for remote sessions",
	AutoOpenRemoteDesc: "Automatically open the unified side drawer when a remote terminal session opens.",
	AutoOpenLocal:      "Auto-open for local shells",
	AutoOpenLocalDesc:  "Automatically open the unified side drawer when a local shell tab opens.",
	DefaultTab:         "Default drawer tab",
	DefaultTabDesc:     "The tool tab shown first when the unified side drawer opens automatically.",
	TabMonitor:         "System monitor",
	TabFiles:           "File transfer",
	TabCommands:        "Scripts",
	TabAssistant:       "AI assistant",
	TabNotes:           "Notes",
	EmptyCommands:      "No scripts yet. Click + to add one.",
	Unavailable:        "Unavailable for this session.",
}

var chineseSideDrawer = SideDrawerMessages{
	Group:              "侧边抽屉",
	Toggle:             "侧边抽屉",
	Close:              "关闭侧边抽屉",
	Resize:             "调整侧边抽屉尺寸",
	MoreTabs:           "更多抽屉工具",
	DockPosition:       "抽屉停靠位置",
	DockPositionDesc:   "选择统一侧边抽屉停靠在终端的哪一侧。",
	DockLeft:           "左侧",
	DockRight:          "右侧",
	DockBottom:         "底部",
	Enable:             "统一侧边抽屉",
	EnableDesc:         "将系统监控、文件传输、脚本、AI 助手与笔记整合到同一个多标签终端抽屉中。",
	TabsRow:            "抽屉标签页",
	TabsHint:           "拖动可调整顺序，或勾选要在终端侧边抽屉中显示的工具。",
	TabsSummaryFmt:     "已启用 %d / %d 项",
	TabsReset:          "恢复默认",
	AutoOpenRemote:     "连接远程会话时自动打开",
	AutoOpenRemoteDesc: "打开远程终端会话时自动展开统一侧边抽屉。",
	AutoOpenLocal:      "打开本地终端时自动打开",
	AutoOpenLocalDesc:  "打开本地终端标签页时自动展开统一侧边抽屉。",
	DefaultTab:         "默认抽屉标签页",
	DefaultTabDesc:     "统一侧边抽屉自动打开时默认显示的工具标签页。",
	TabMonitor:         "系统监控",
	TabFiles:           "文件传输",
	TabCommands:        "脚本",
	TabAssistant:       "AI 助手",
	TabNotes:           "笔记",
	EmptyCommands:      "暂无脚本，点击 + 新建。",
	Unavailable:        "当前会话不支持此工具。",
}
