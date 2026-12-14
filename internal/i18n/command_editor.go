package i18n

type CommandEditorMessages struct {
	Title, History, EmptyHistory, New, Command, Placeholder string
	Name, NamePlaceholder, Save, Send, Close, Resize        string
	SaveFailed, SendFailed                                  string
}

var englishCommandEditor = CommandEditorMessages{
	Title: "Command editor", History: "Saved commands", EmptyHistory: "No saved commands",
	New: "New command", Command: "Command", Placeholder: "Enter a command…",
	Name: "Command title", NamePlaceholder: "Defaults to the first line",
	Save: "Save", Send: "Send", Close: "Close command editor", Resize: "Resize command editor",
	SaveFailed: "The command could not be saved. Try saving again.",
	SendFailed: "The terminal could not accept the command.",
}

var chineseCommandEditor = CommandEditorMessages{
	Title: "命令编辑器", History: "历史命令", EmptyHistory: "暂无已保存的命令",
	New: "新建命令", Command: "命令内容", Placeholder: "输入命令…",
	Name: "命令标题", NamePlaceholder: "默认使用第一行命令",
	Save: "保存", Send: "发送", Close: "关闭命令编辑器", Resize: "调整命令编辑器高度",
	SaveFailed: "命令保存失败，请重试。",
	SendFailed: "终端无法接收命令。",
}
