package i18n

type TriggerMessages struct {
	SendText, Notification, Alert, Bell, Title, HighlightText, HighlightLine, Hyperlink string
	Inject, RunCommand, Directory, Stop, Parameter, ErrorParameterFmt, CommandBusy      string
	SendHint, NotificationHint, AlertHint, BellHint, TitleHint, ColorHint, LinkHint     string
	InjectHint, CommandHint, DirectoryHint, StopHint                                    string
	Group, Description, Add, Edit, Action, Pattern, Text, TextHint, Escapes             string
	Instant, Once, Delay, ErrorPatternFmt, ErrorText, ErrorDelay                        string
	Import, Export, ImportInvalid, ImportReview, ImportResultFmt, ExportResultFmt       string
	SentFmt, FailedFmt                                                                  string
}

var englishTriggers = TriggerMessages{
	SendText: "Send Text", Notification: "Post Notification", Alert: "Show Alert", Bell: "Ring Bell", Title: "Set Title",
	HighlightText: "Highlight Text", HighlightLine: "Highlight Line", Hyperlink: "Make Hyperlink", Inject: "Inject Data",
	RunCommand: "Run Command (local)", Directory: "Report Directory", Stop: "Stop Processing Triggers",
	Parameter: "Parameter (encrypted in the vault)", ErrorParameterFmt: "Invalid action parameter. %s", CommandBusy: "Four local trigger commands are already running.",
	SendHint:         "Type into this session. Actual line breaks send Return.",
	NotificationHint: "Post a system notification containing the expanded parameter. The terminal notification preference and rate limit apply.", AlertHint: "Show an alert dialog with the expanded parameter.",
	BellHint:      "Play the system bell. No parameter is needed. The terminal bell preference and rate limit apply.",
	TitleHint:     "Set this session’s transient tab title. Manually named tabs keep their name.",
	ColorHint:     "Use #rrggbb or {foreground,background}, for example {#ffffff,#cc0000}. One color changes text for Highlight Text and the background for Highlight Line.",
	LinkHint:      "Associate the matched text with an absolute URL. Capture groups may be used in the URL.",
	InjectHint:    "Insert text or terminal control sequences into the display as received output. Data is not sent to the remote shell. Injected data does not fire triggers.",
	CommandHint:   "Run a command in a background shell on this computer, including for an SSH session. Output is discarded. Commands stop when the window closes.",
	DirectoryHint: "Report an absolute working directory to this session and its file panel. This does not execute cd.",
	StopHint:      "Skip subsequent rules for the current matching line. Drag rules in the manager to change their order. This action is immediate and needs no parameter.",
	Import:        "Import .it2triggers", Export: "Export selected triggers",
	ImportInvalid:   "Choose a JSON .it2triggers file. Event triggers, job filters, unsupported actions and invalid parameters or regular expressions are skipped.",
	ImportResultFmt: "Imported %d triggers. Skipped %d unsupported, invalid or excess entries.",
	ImportReview:    "Imported Run Command, Send Text and Inject Data rules are disabled. Review them before enabling.",
	ExportResultFmt: "Exported %d triggers including their text parameters.",
	Group:           "Output triggers",
	Description:     "Perform an action when terminal output matches a regular expression. Enabled triggers run automatically.",
	Add:             "Add trigger", Edit: "Edit trigger", Action: "Action",
	Pattern:  "Output regular expression (Go / RE2)",
	Text:     "Text to send (encrypted in the vault)",
	TextHint: "Leave empty to keep the saved text",
	Escapes:  `Multiple lines and escapes are supported. \0 is the match, \1–\9 are capture groups, \n sends LF, \r sends CR, \a sends BEL, \b sends Backspace, \t sends Tab, \e sends Escape, \xNN sends a hex byte, \\ sends a backslash.`,
	Instant:  "Match partial lines immediately (prompts without a newline)",
	Once:     "Only once per session", Delay: "Send delay (milliseconds, 0–60000)",
	ErrorPatternFmt: "Invalid output pattern or delay. %s",
	ErrorText:       "Enter text to send, up to 4096 bytes.",
	ErrorDelay:      "Enter a delay between 0 and 60000 milliseconds.",
	SentFmt:         "Trigger %q completed its action.", FailedFmt: "Trigger %q could not perform its action.",
}

var chineseTriggers = TriggerMessages{
	SendText: "发送文本", Notification: "发送系统通知", Alert: "显示弹窗", Bell: "响铃", Title: "设置标题",
	HighlightText: "高亮匹配文本", HighlightLine: "高亮整行", Hyperlink: "创建超链接", Inject: "注入终端数据",
	RunCommand: "运行本机命令", Directory: "报告当前目录", Stop: "停止处理后续触发器",
	Parameter: "动作参数（加密保存在保险库）", ErrorParameterFmt: "动作参数无效。%s", CommandBusy: "已有 4 个本机触发器命令正在运行。",
	SendHint:         "向当前会话键入文本。实际换行会发送回车。",
	NotificationHint: "将替换捕获组后的参数显示为系统通知。遵循终端通知开关和频率限制。", AlertHint: "在提示弹窗中显示替换捕获组后的参数。",
	BellHint:      "播放系统提示音，无需参数。遵循终端响铃开关和频率限制。",
	TitleHint:     "设置当前会话的临时标签标题。手动命名的标签保留其名称。",
	ColorHint:     "填写 #rrggbb 或 {前景色,背景色}，例如 {#ffffff,#cc0000}。单个颜色用于匹配文本的前景色，或整行的背景色。",
	LinkHint:      "为匹配文本关联完整 URL，可在 URL 中使用捕获组。",
	InjectHint:    "将文本或控制序列作为收到的输出注入终端显示，不会发送到远程 shell。注入的数据不会再次触发规则。",
	CommandHint:   "在本机后台 shell 中运行命令（SSH 会话同样在本机运行），忽略输出，关闭窗口时停止。",
	DirectoryHint: "向当前会话及文件面板报告绝对工作目录，不会执行 cd 命令。",
	StopHint:      "当前行匹配后，不再处理列表中后面的规则。可在管理器中拖动规则排序。此动作立即生效，无需参数。",
	Import:        "导入 .it2triggers", Export: "导出所选触发器",
	ImportInvalid:   "请选择 JSON .it2triggers 文件。事件触发器、Job 筛选、不支持的动作及无效参数或正则会被跳过。",
	ImportResultFmt: "已导入 %d 个触发器，跳过 %d 个不支持、无效或超出数量限制的条目。",
	ImportReview:    "导入的运行本机命令、发送文本和注入终端数据规则已禁用。请先检查内容，再手动启用。",
	ExportResultFmt: "已导出 %d 个触发器，文件包含发送文本参数。",
	Group:           "输出触发器",
	Description:     "终端输出匹配正则时自动执行指定动作。",
	Add:             "添加触发器", Edit: "编辑触发器", Action: "动作",
	Pattern:  "输出正则表达式（Go / RE2）",
	Text:     "发送文本（加密保存在保险库）",
	TextHint: "留空则保留已存的文本",
	Escapes:  `支持多行文本和转义。\0 为完整匹配，\1–\9 为捕获组，\n 为 LF，\r 为 CR，\a 为响铃，\b 为退格，\t 为 Tab，\e 为 Escape，\xNN 为十六进制字节，\\ 为反斜杠。`,
	Instant:  "立即匹配未换行的输出（如交互提示）",
	Once:     "每个会话仅触发一次", Delay: "发送延迟（毫秒，0–60000）",
	ErrorPatternFmt: "输出正则或延迟无效。%s",
	ErrorText:       "请填写发送文本，最多 4096 字节。",
	ErrorDelay:      "请填写 0 到 60000 之间的毫秒数。",
	SentFmt:         "触发器 %q 已执行动作。", FailedFmt: "触发器 %q 无法执行动作。",
}
