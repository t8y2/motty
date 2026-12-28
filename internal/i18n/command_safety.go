package i18n

func (m CommandSafetyMessages) RuleDetail(rule string) string {
	switch rule {
	case "rm":
		return m.DeleteDetail
	case "dd", "device":
		return m.DeviceDetail
	case "truncate":
		return m.TruncateDetail
	case "git-clean":
		return m.GitCleanDetail
	case "git-reset":
		return m.GitResetDetail
	case "nested-shell":
		return m.NestedShellDetail
	default:
		return m.Description
	}
}

var traditionalCommandSafety = CommandSafetyMessages{
	Title: "確認危險命令", Description: "Motty 已暫停送出這段輸入，請確認目標 SSH 工作階段。",
	DeleteDetail:      "這條命令可能刪除檔案或目錄，請核對目標並確認是否需要備份。",
	DeviceDetail:      "這條命令可能清除或覆寫磁碟或裝置，請確認目標正確。",
	TruncateDetail:    "這條命令可能截斷檔案，永久移除原有內容。",
	GitCleanDetail:    "這條命令可能刪除未追蹤的檔案，請先儲存需要保留的資料。",
	GitResetDetail:    "這條命令可能捨棄工作區和暫存區中尚未提交的變更。",
	NestedShellDetail: "這可能啟動另一個命令解譯器。",
	PhraseHintFmt:     "在下方輸入 %q 後即可送出。", PhraseField: "確認短語",
	TargetLabel: "遠端工作階段", OriginalLabel: "暫存的原始輸入（預覽）", ReviewUnavailable: "無法讀取完整草稿；取消後請在終端機核對輸入再決定是否送出。",
	Hint:   "其他輸入管道不一定會經過檢查；這項提示不能取代沙箱。",
	Cancel: "取消並繼續編輯", Confirm: "仍要送出", Send: "送出危險命令",
	Canceled: "未送出危險命令。", Disabled: "無法送出暫存的命令，請重新檢查終端機。",
	UnknownTarget: "沒有使用中的 SSH 工作階段",
}

type CommandSafetyMessages struct {
	Title, Description, DeviceDetail, PhraseHintFmt, PhraseField, UnknownTarget                    string
	DeleteDetail, TruncateDetail, GitCleanDetail, GitResetDetail, NestedShellDetail                string
	TargetLabel, OriginalLabel, Hint, Cancel, Confirm, Send, Canceled, Disabled, ReviewUnavailable string
}

var englishCommandSafety = CommandSafetyMessages{
	Title:             "Confirm a dangerous command",
	Description:       "Motty is pausing submission of this input on the selected SSH session.",
	DeleteDetail:      "This command can delete files or directories. Check the target and whether you have a backup before continuing.",
	DeviceDetail:      "This can erase or overwrite a disk or device. Make sure you selected the right target.",
	TruncateDetail:    "This can truncate a file and permanently remove its contents.",
	GitCleanDetail:    "This can remove untracked files. Save any work you need before continuing.",
	GitResetDetail:    "This can discard uncommitted changes from the working tree and index.",
	NestedShellDetail: "This may start another command interpreter. Submit it from the same shell to keep checking subsequent commands.",
	PhraseHintFmt:     "Type %q below to enable the send button.",
	PhraseField:       "Confirmation phrase",
	TargetLabel:       "Remote session",
	OriginalLabel:     "Exact input held for this session (preview)",
	Hint:              "Other input channels may not be checked. The remote session might have already run input from another program.",
	Cancel:            "Cancel and keep editing",
	Confirm:           "Send anyway",
	Send:              "Send risky command",
	ReviewUnavailable: "The complete draft could not be read. Cancel and check the terminal input before sending.",
	Canceled:          "Dangerous command was not sent.",
	Disabled:          "The held command could not be sent. Recheck the terminal after cancelling.",
	UnknownTarget:     "No active SSH session",
}

var chineseCommandSafety = CommandSafetyMessages{
	Title:             "确认危险命令",
	Description:       "Motty 正在发送前暂停此输入；下面标出的是选中的 SSH 会话。",
	DeleteDetail:      "这条命令可能删除文件或目录。请核对目标，并确认是否需要备份。",
	DeviceDetail:      "这条命令可能擦除或覆盖磁盘或设备，请确认目标正确。",
	TruncateDetail:    "这条命令可能截断文件，永久清除原有内容。",
	GitCleanDetail:    "这条命令可能删除未跟踪文件，请先保存需要保留的数据。",
	GitResetDetail:    "这条命令可能丢弃工作区和暂存区尚未提交的修改。",
	NestedShellDetail: "这可能启动另一个命令解释器。请在当前 Shell 中直接执行，以便继续检查后续命令。",
	PhraseHintFmt:     "在下方输入 %q 后启用发送按钮。",
	PhraseField:       "确认短语",
	TargetLabel:       "远程会话",
	OriginalLabel:     "暂存的原始输入（预览）",
	Hint:              "其他输入通道未必受检查，远端可能已从另一个程序收到输入。本提示不是沙箱。",
	Cancel:            "取消，继续编辑",
	Confirm:           "仍然发送",
	Send:              "发送危险命令",
	ReviewUnavailable: "无法读取完整草稿；取消后请在终端核对输入，再决定是否发送。",
	Canceled:          "危险命令未发送。",
	Disabled:          "暂存的命令无法发送，取消后请重新检查终端。",
	UnknownTarget:     "没有活动的 SSH 会话",
}
