package i18n

// HostsPanelMessages names the session manager docked beside the terminals.
type HostsPanelMessages struct {
	Toggle, Close, Resize, Manage string
	FloatRDP, FloatRDPDescription string
}

var hostsPanelEnglish = HostsPanelMessages{
	Toggle: "Session manager", Close: "Close session manager", Resize: "Resize session manager", Manage: "Manage hosts",
	FloatRDP: "Float the session manager in RDP", FloatRDPDescription: "Show the host list over the remote desktop so opening it does not resize the desktop.",
}

var chineseHostsPanel = HostsPanelMessages{
	Toggle: "会话管理", Close: "关闭会话管理", Resize: "调整会话管理宽度", Manage: "管理主机",
	FloatRDP: "在 RDP 中悬浮主机栏", FloatRDPDescription: "把主机栏显示在远程桌面上方，展开时不改变桌面尺寸。",
}
