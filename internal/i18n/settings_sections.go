package i18n

type SettingsSectionMessages struct {
	CatLayout              string
	LayoutModeGroup        string
	LayoutTabsGroup        string
	LayoutNavToolbarsGroup string
}

var englishSettingsSections = SettingsSectionMessages{
	CatLayout:              "Layout & tabs",
	LayoutModeGroup:        "Workspace mode",
	LayoutTabsGroup:        "Session tab layout",
	LayoutNavToolbarsGroup: "Navigation & toolbars",
}

var chineseSettingsSections = SettingsSectionMessages{
	CatLayout:              "布局与标签",
	LayoutModeGroup:        "工作区模式",
	LayoutTabsGroup:        "会话标签布局",
	LayoutNavToolbarsGroup: "导航栏与工具栏",
}
