package i18n

// HostTagMessages are the texts of the Settings group that manages host tags:
// the tags added there, the built-in suggestions and every tag the hosts use,
// each added, renamed or deleted across all hosts at once.
type HostTagMessages struct {
	All              string
	Filter           string
	Group            string
	Empty            string
	UsedByFmt        string
	UsedByNone       string
	BuiltIn          string
	Add              string
	AddTitle         string
	ErrExists        string
	Rename           string
	Delete           string
	RenameTitle      string
	RenameFmt        string
	NameLabel        string
	Save             string
	DeleteTitle      string
	DeleteFmt        string
	DeleteInUseFmt   string
	StatusAddedFmt   string
	StatusRenamedFmt string
	StatusDeletedFmt string
}

var englishHostTags = HostTagMessages{
	All:              "All tags",
	Filter:           "Filter by tag",
	Group:            "Host tags",
	Empty:            "No tags",
	UsedByFmt:        "Used by %d hosts",
	UsedByNone:       "Not used by any host",
	BuiltIn:          "Built-in suggestion",
	Add:              "Add tag",
	AddTitle:         "Add tag",
	ErrExists:        "A tag with this name already exists.",
	Rename:           "Rename",
	Delete:           "Delete",
	RenameTitle:      "Rename tag",
	RenameFmt:        "Every host tagged “%s” gets the new name. A name another tag already has merges the two.",
	NameLabel:        "Name",
	Save:             "Save",
	DeleteTitle:      "Delete tag",
	DeleteFmt:        "Delete the tag “%s”? It is no longer suggested when you edit a host.",
	DeleteInUseFmt:   "It is taken off %d hosts; the hosts themselves are kept.",
	StatusAddedFmt:   "Added the tag “%s”",
	StatusRenamedFmt: "Renamed the tag to “%s” on %d hosts",
	StatusDeletedFmt: "Deleted the tag “%s”",
}

var chineseHostTags = HostTagMessages{
	All:              "全部标签",
	Filter:           "按标签筛选",
	Group:            "主机标签",
	Empty:            "暂无标签",
	UsedByFmt:        "%d 台主机在用",
	UsedByNone:       "没有主机使用",
	BuiltIn:          "内置建议",
	Add:              "添加标签",
	AddTitle:         "添加标签",
	ErrExists:        "已有同名标签。",
	Rename:           "重命名",
	Delete:           "删除",
	RenameTitle:      "重命名标签",
	RenameFmt:        "所有带“%s”标签的主机都会改用新名称。改成已有的标签名会把两个标签合并。",
	NameLabel:        "名称",
	Save:             "保存",
	DeleteTitle:      "删除标签",
	DeleteFmt:        "删除标签“%s”？编辑主机时不会再建议它。",
	DeleteInUseFmt:   "它会从 %d 台主机上移除，主机本身保留。",
	StatusAddedFmt:   "已添加标签“%s”",
	StatusRenamedFmt: "已将 %[2]d 台主机的标签改为“%[1]s”",
	StatusDeletedFmt: "已删除标签“%s”",
}

var traditionalHostTags = HostTagMessages{
	All:              "所有標籤",
	Filter:           "依標籤篩選",
	Group:            "主機標籤",
	Empty:            "暫無標籤",
	UsedByFmt:        "%d 台主機使用中",
	UsedByNone:       "沒有主機使用",
	BuiltIn:          "內建建議",
	Add:              "新增標籤",
	AddTitle:         "新增標籤",
	ErrExists:        "已有同名標籤。",
	Rename:           "重新命名",
	Delete:           "刪除",
	RenameTitle:      "重新命名標籤",
	RenameFmt:        "所有帶「%s」標籤的主機都會改用新名稱。改成已有的標籤名稱會把兩個標籤合併。",
	NameLabel:        "名稱",
	Save:             "儲存",
	DeleteTitle:      "刪除標籤",
	DeleteFmt:        "刪除標籤「%s」？編輯主機時不會再建議它。",
	DeleteInUseFmt:   "它會從 %d 台主機上移除，主機本身會保留。",
	StatusAddedFmt:   "已新增標籤「%s」",
	StatusRenamedFmt: "已將 %[2]d 台主機的標籤改為「%[1]s」",
	StatusDeletedFmt: "已刪除標籤「%s」",
}
