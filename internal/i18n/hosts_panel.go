package i18n

// HostsPanelMessages names the session manager docked beside the terminals.
type HostsPanelMessages struct {
	Toggle, Close, Resize, Manage                                                             string
	FloatRDP, FloatRDPDescription                                                             string
	ConnectSelected                                                                           string
	OpenSelectedTabs, SelectDescendants, EditSelected, BatchResultFmt, UnsupportedField       string
	SavedPasswordName, SavedKeyName, ChooseOneAuthentication, ChooseFields, UnknownCredential string
}

var hostsPanelEnglish = HostsPanelMessages{
	Toggle: "Session manager", Close: "Close session manager", Resize: "Resize session manager", Manage: "Manage hosts",
	FloatRDP: "Float the session manager in RDP", FloatRDPDescription: "Show the host list over the remote desktop so opening it does not resize the desktop.",
	ConnectSelected:  "Open workspace",
	OpenSelectedTabs: "Open selected hosts in tabs", SelectDescendants: "Select all hosts in this group",
	EditSelected: "Edit selected hosts", BatchResultFmt: "%d succeeded, %d failed", UnsupportedField: "Field unavailable for this protocol",
	SavedPasswordName: "Name of saved password", SavedKeyName: "Name or fingerprint of saved key",
	ChooseOneAuthentication: "Choose a saved password or a key", ChooseFields: "Select at least one field to update",
	UnknownCredential: "Enter the unique name of an existing credential or key",
}

var chineseHostsPanel = HostsPanelMessages{
	Toggle: "会话管理", Close: "关闭会话管理", Resize: "调整会话管理宽度", Manage: "管理主机",
	FloatRDP: "在 RDP 中悬浮主机栏", FloatRDPDescription: "把主机栏显示在远程桌面上方，展开时不改变桌面尺寸。",
	ConnectSelected:  "打开工作区",
	OpenSelectedTabs: "在标签页打开选中的主机", SelectDescendants: "选中此分组下的全部主机",
	EditSelected: "编辑选中的主机", BatchResultFmt: "成功 %d 台，失败 %d 台", UnsupportedField: "该协议不支持这个设置",
	SavedPasswordName: "已保存密码的名称", SavedKeyName: "已保存密钥的名称或指纹",
	ChooseOneAuthentication: "请选择已保存的密码或密钥之一", ChooseFields: "至少选择一个要更新的字段",
	UnknownCredential: "请输入现有凭据或密钥的唯一名称",
}
