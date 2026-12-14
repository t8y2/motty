package i18n

type SettingsSectionMessages struct {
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
	CatLayout:              "布局与标签",
	NavBasics:              "基础与界面",
	NavWorkbench:           "核心工作台",
	NavIntelligence:        "智能与扩展",
	NavSystem:              "安全与系统",
	LayoutModeGroup:        "工作台模式",
	LayoutTabsGroup:        "会话标签布局",
	LayoutNavToolbarsGroup: "导航栏与工具栏",
}
