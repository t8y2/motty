package i18n

// MuxMessages names the terminal multiplexer panel: the sessions tmux, Zellij
// and Herdr keep on a host, listed beside the terminals.
type MuxMessages struct {
	Title, New, Refresh, Close, Resize, Search string
	Open, Rename, End, Remove                  string
	Name, NamePlaceholder, Create              string
	RenameTitle, RenameSubmit                  string
	EndTitle, EndFmt, EndSubmit                string
	RemoveTitle, RemoveFmt                     string
	NotInstalledFmt, Empty, Unavailable        string
	ErrorFmt, ActionFailed, Loading            string
	// GoneFmt is a session the list still showed that the host no longer has.
	GoneFmt string
	// ReattachGoneFmt is said in a tab whose session was gone when it was to
	// attach again.
	ReattachGoneFmt string
	// Incomplete is why a list could not be read when the program said nothing:
	// the listing was cut short.
	Incomplete                               string
	NameInvalid, NameInvalidTmux, NameExists string
	WindowOne, WindowsFmt, AgeFmt            string
	Attached, Ended                          string
}

var muxEnglish = MuxMessages{
	Title: "Terminal multiplexer", New: "New session", Refresh: "Refresh", Close: "Close terminal multiplexer",
	Resize: "Resize terminal multiplexer", Search: "Search sessions",
	Open: "Open session", Rename: "Rename session", End: "End session", Remove: "Remove session",
	Name: "Name", NamePlaceholder: "Optional", Create: "Create",
	RenameTitle: "Rename session", RenameSubmit: "Rename",
	EndTitle: "End session?", EndFmt: "“%s” and the programs running in it will be stopped.", EndSubmit: "End session",
	RemoveTitle: "Remove session?", RemoveFmt: "The saved layout of “%s” will be deleted.",
	NotInstalledFmt: "%s is not installed on this host.", Empty: "No sessions.", Unavailable: "Not available for this terminal.",
	ErrorFmt: "Could not list sessions: %s", ActionFailed: "The session command failed", Loading: "Loading sessions…",
	GoneFmt:         "“%s” no longer exists on this host. The list has been refreshed.",
	ReattachGoneFmt: "Session “%s” no longer exists on this host.",
	Incomplete:      "the list was cut short",
	NameInvalid:     "Use a name without control characters or a leading “-”.",
	NameInvalidTmux: "tmux names cannot contain “:” or “.”.",
	NameExists:      "A session with this name already exists.",
	WindowOne:       "1 window", WindowsFmt: "%d windows", AgeFmt: "%s ago",
	Attached: "Attached", Ended: "Ended",
}

var chineseMux = MuxMessages{
	Title: "终端复用器", New: "新建会话", Refresh: "刷新", Close: "关闭终端复用器",
	Resize: "调整终端复用器宽度", Search: "搜索会话",
	Open: "打开会话", Rename: "重命名会话", End: "结束会话", Remove: "移除会话",
	Name: "名称", NamePlaceholder: "可选", Create: "创建",
	RenameTitle: "重命名会话", RenameSubmit: "重命名",
	EndTitle: "结束会话？", EndFmt: "“%s”及其中运行的程序将被终止。", EndSubmit: "结束会话",
	RemoveTitle: "移除会话？", RemoveFmt: "“%s”保存的布局将被删除。",
	NotInstalledFmt: "此主机未安装 %s。", Empty: "没有会话。", Unavailable: "此终端不可用。",
	ErrorFmt: "无法列出会话：%s", ActionFailed: "会话命令执行失败", Loading: "正在读取会话…",
	GoneFmt:         "会话“%s”在此主机上已不存在，列表已刷新。",
	ReattachGoneFmt: "会话“%s”在此主机上已不存在。",
	Incomplete:      "列表读取不完整",
	NameInvalid:     "名称不能含控制字符，也不能以“-”开头。",
	NameInvalidTmux: "tmux 的会话名不能包含“:”或“.”。",
	NameExists:      "已有同名会话。",
	WindowOne:       "1 个窗口", WindowsFmt: "%d 个窗口", AgeFmt: "%s前",
	Attached: "已连接", Ended: "已结束",
}
