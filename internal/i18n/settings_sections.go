package i18n

type SettingsSectionMessages struct {
	ModifiedPillFmt        string
	ModifiedTitleFmt       string
	ModifiedGroup          string
	ModifiedEmpty          string
	ModifiedJump           string
	CatLayout              string
	NavBasics              string
	NavWorkbench           string
	NavIntelligence        string
	NavSystem              string
	LayoutModeGroup        string
	LayoutTabsGroup        string
	LayoutNavToolbarsGroup string
}

var englishSettingsSections = SettingsSectionMessages{
	ModifiedPillFmt:        "Modified %d",
	ModifiedTitleFmt:       "Modified settings (%d)",
	ModifiedGroup:          "Settings changed from their defaults",
	ModifiedEmpty:          "All settings match their defaults.",
	ModifiedJump:           "Locate",
	CatLayout:              "Layout & tabs",
	NavBasics:              "Basics & interface",
	NavWorkbench:           "Workbench",
	NavIntelligence:        "AI & extensions",
	NavSystem:              "Security & system",
	LayoutModeGroup:        "Workspace mode",
	LayoutTabsGroup:        "Session tab layout",
	LayoutNavToolbarsGroup: "Navigation & toolbars",
}

var chineseSettingsSections = SettingsSectionMessages{
	ModifiedPillFmt:        "已修改 %d",
	ModifiedTitleFmt:       "已修改的设置项 (%d)",
	ModifiedGroup:          "偏离初始默认值的配置",
	ModifiedEmpty:          "所有设置均为初始默认状态。",
	ModifiedJump:           "定位",
	CatLayout:              "布局与标签",
	NavBasics:              "基础与界面",
	NavWorkbench:           "核心工作台",
	NavIntelligence:        "智能与扩展",
	NavSystem:              "安全与系统",
	LayoutModeGroup:        "工作台模式",
	LayoutTabsGroup:        "会话标签布局",
	LayoutNavToolbarsGroup: "导航栏与工具栏",
}
