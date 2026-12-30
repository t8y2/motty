package i18n

// HostsPanelMessages names the session manager docked beside the terminals.
type HostsPanelMessages struct {
	Toggle, Close, Resize, Manage                                                       string
	FloatRDP, FloatRDPDescription                                                       string
	ConnectSelected                                                                     string
	ShowDetails, ShowCompact, CopyAll, Copied                                           string
	OnlyConnected, ShowAll, NoConnected                                                 string
	OpenSelectedTabs, SelectDescendants, EditSelected, BatchResultFmt, UnsupportedField string
	ChooseKey, ChooseOneAuthentication, ChooseFields                                    string
	On, Off, IdleInputProtocolDefault                                                   string
}

var hostsPanelEnglish = HostsPanelMessages{
	Toggle: "Session manager", Close: "Close session manager", Resize: "Resize session manager", Manage: "Manage hosts",
	FloatRDP: "Float the session manager in RDP", FloatRDPDescription: "Show the host list over the remote desktop so opening it does not resize the desktop.",
	ConnectSelected: "Open workspace",
	Copied:          "Copied to clipboard", CopyAll: "Copy all",
	ShowDetails: "Show full details", ShowCompact: "Back to compact list",
	OnlyConnected: "Show connected sessions only", ShowAll: "Show all sessions", NoConnected: "No connected sessions",
	OpenSelectedTabs: "Open selected hosts in tabs", SelectDescendants: "Select all hosts in this group",
	EditSelected: "Edit selected hosts", BatchResultFmt: "%d succeeded, %d failed", UnsupportedField: "Field unavailable for this protocol",
	ChooseKey: "Choose a key", ChooseOneAuthentication: "Choose a saved password or a key", ChooseFields: "Select at least one field to update",
	On: "On", Off: "Off", IdleInputProtocolDefault: "Protocol default",
}

var chineseHostsPanel = HostsPanelMessages{
	Toggle: "会话管理", Close: "关闭会话管理", Resize: "调整会话管理宽度", Manage: "管理主机",
	FloatRDP: "在 RDP 中悬浮主机栏", FloatRDPDescription: "把主机栏显示在远程桌面上方，展开时不改变桌面尺寸。",
	ConnectSelected: "打开工作区",
	Copied:          "已复制到剪贴板", CopyAll: "复制全部",
	ShowDetails: "显示完整信息", ShowCompact: "切回简洁列表",
	OnlyConnected: "仅显示已连接会话", ShowAll: "显示全部会话", NoConnected: "没有已连接的会话",
	OpenSelectedTabs: "在标签页打开选中的主机", SelectDescendants: "选中此分组下的全部主机",
	EditSelected: "编辑选中的主机", BatchResultFmt: "成功 %d 台，失败 %d 台", UnsupportedField: "该协议不支持这个设置",
	ChooseKey: "请选择密钥", ChooseOneAuthentication: "请选择已保存的密码或密钥之一", ChooseFields: "至少选择一个要更新的字段",
	On: "开启", Off: "关闭", IdleInputProtocolDefault: "协议默认",
}
