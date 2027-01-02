package i18n

// SettingsDemoMessages holds the settings rows' demos: the ▶ beside a setting
// whose effect shows only at some moment, the one-line caption under its
// scene, and the words the scenes themselves show.
type SettingsDemoMessages struct {
	Show string
	// NoKey stands for a shortcut that has no key bound, in the captions
	// that name one.
	NoKey string

	OutputAlertsOn, OutputAlertsOff            string
	LigaturesOn, LigaturesOff                  string
	ClickMoveOn, ClickMoveOff                  string
	RightPasteOn, RightPasteOff                string
	MiddlePaste, MiddleMenu, MiddleOff         string
	LinkOn, LinkOffFmt                         string // the modifier held
	CopyOn, CopyOffFmt                         string // the copy chord
	ClipboardAllow, ClipboardAsk               string
	ClipboardBlock                             string
	PasteConfirmOn, PasteConfirmOff            string
	PasteImageOn, PasteImageOff                string
	CompletionInlineFmt                        string // the accept key
	CompletionList, CompletionShortcutFmt      string // the completion chord
	TabCycleOn, TabCycleOff                    string
	PasswordHintOn, PasswordHintOff            string
	ShareOn, ShareOff                          string
	FollowOn, FollowOff                        string
	TerminalFollowOn, TerminalFollowOff        string
	CloseAlways, CloseClean, CloseKeep         string
	RestoreOff, RestoreActive, RestoreAll      string
	ReconnectOff, ReconnectThree, ReconnectAll string

	OutputWatching, OutputDeployed                     string
	OutputRunning, OutputDone, OutputFailed, OutputNot string
	LigaturesNoteOn, LigaturesNoteOff                  string
	LinkDocs, LinkOpened, Copied                       string
	ClipboardVim, ClipboardRequest                     string
	ClipboardUpdated, ClipboardBlocked                 string
	ClipboardAskFmt, ClipboardDeny                     string // the host
	PasteLinesFmt                                      string // the line count
	ImageClipboard, ImageNothingFmt                    string // the paste chord
	CompletionQuiet, CompletionAccept                  string
	PasswordNone                                       string
	PasswordPrompt                                     string // what sudo asks
	ShareSplitFmt, ShareReuse, ShareLogin              string // the split's number
	CloseEnded, CloseExit, CloseFailed                 string
	CloseAllGone, CloseAllKept, CloseCleanGone         string
	RestoreReopen                                      string
	ReconnectLost, ReconnectRetryFmt                   string // the attempt
	ReconnectForeverFmt, Reconnected                   string // the attempt
}

var englishSettingsDemos = SettingsDemoMessages{
	Show:            "Show a demo",
	NoKey:           "a shortcut (none set yet)",
	OutputAlertsOn:  "A background tab's title is colored by its output",
	OutputAlertsOff: "Output in a background tab shows nothing",
	LigaturesOn:     "A font with ligatures joins != and -> into one sign",
	LigaturesOff:    "Every character takes one cell",
	ClickMoveOn:     "Click the command line and the cursor jumps there",
	ClickMoveOff:    "A click does not move the cursor",
	RightPasteOn:    "A right click pastes",
	RightPasteOff:   "A right click opens the menu",
	MiddlePaste:     "A middle click pastes",
	MiddleMenu:      "A middle click opens the menu",
	MiddleOff:       "A middle click does nothing",
	LinkOn:          "A click opens the link",
	LinkOffFmt:      "Hold %s and click to open the link",
	CopyOn:          "Selecting copies",
	CopyOffFmt:      "Select, then press %s to copy",
	ClipboardAllow:  "The server writes your clipboard directly",
	ClipboardAsk:    "The server asks before writing your clipboard",
	ClipboardBlock:  "The server cannot write your clipboard",
	PasteConfirmOn:  "A multi-line paste is shown before it runs",
	PasteConfirmOff: "A multi-line paste goes in without a preview",
	PasteImageOn:    "A pasted screenshot is saved, or uploaded over SSH, and its path typed",
	PasteImageOff:   "Motty does not save a pasted screenshot; the program decides",

	CompletionInlineFmt:   "A gray suggestion; press %s to take it",
	CompletionList:        "A list opens as you type",
	CompletionShortcutFmt: "The list opens when you press %s",
	TabCycleOn:            "Tab moves between the candidates",
	TabCycleOff:           "Tab goes to the shell",
	PasswordHintOn:        "Saved passwords are offered at the prompt",
	PasswordHintOff:       "Passwords are typed by hand",
	ShareOn:               "Splits reuse one connection",
	ShareOff:              "Each split logs in again",
	FollowOn:              "cd in the terminal and the file panel follows",
	FollowOff:             "The file panel stays where it was",
	TerminalFollowOn:      "Open a folder in the file panel and the terminal follows",
	TerminalFollowOff:     "The terminal stays where it was",
	CloseAlways:           "A tab closes when its session ends",
	CloseClean:            "A tab whose session failed stays open",
	CloseKeep:             "Every tab stays open",
	RestoreOff:            "Tabs come back unconnected; press Enter in one to connect",
	RestoreActive:         "Only the tab you were on connects",
	RestoreAll:            "Every tab connects",
	ReconnectOff:          "After a drop, press Enter to reconnect",
	ReconnectThree:        "Retries 3 times by itself",
	ReconnectAll:          "Retries until it connects",

	OutputWatching: "Watching logs…", OutputDeployed: "✓ Deployed",
	OutputRunning: "Blue: prod is printing", OutputDone: "Green: prod has gone quiet",
	OutputFailed: "Yellow: a build command failed", OutputNot: "prod went quiet, build failed: no sign of it",
	LigaturesNoteOn: "↑ joined if the font has ligatures", LigaturesNoteOff: "↑ what you type is what you see",
	LinkDocs: "Docs:", LinkOpened: "Opened in the browser", Copied: "Copied",
	ClipboardVim: "vim on the server copies with \"+y", ClipboardRequest: "vim asks to write your clipboard…",
	ClipboardUpdated: "Your clipboard was updated", ClipboardBlocked: "Blocked; the clipboard is unchanged",
	ClipboardAskFmt: "%s wants to replace your clipboard", ClipboardDeny: "Deny",
	PasteLinesFmt:  "Paste %d lines?",
	ImageClipboard: "Clipboard: a screenshot", ImageNothingFmt: "Pressed %s; no path is typed",
	CompletionQuiet: "Out of the way while you type", CompletionAccept: "take the suggestion",
	PasswordNone: "No hint: type it from memory", PasswordPrompt: "Password:",
	ShareSplitFmt: "Split %d", ShareReuse: "Split 2 opens at once", ShareLogin: "Split 2 logs in again…",
	CloseEnded: "Two sessions just ended:", CloseExit: "exit", CloseFailed: "Dropped",
	CloseAllGone: "Both tabs closed", CloseAllKept: "Both tabs stay, with their last output", CloseCleanGone: "The exited tab closed; the dropped one stays",
	RestoreReopen: "Motty reopens with last time's 3 tabs",
	ReconnectLost: "Connection lost (network down)", ReconnectRetryFmt: "Retrying %d/3…",
	ReconnectForeverFmt: "Retrying, attempt %d…", Reconnected: "Reconnected",
}

var chineseSettingsDemos = SettingsDemoMessages{
	Show:            "看演示",
	NoKey:           "快捷键（尚未设置）",
	OutputAlertsOn:  "后台标签的标题按输出状态变色",
	OutputAlertsOff: "后台有输出也不提示",
	LigaturesOn:     "支持连字的字体会把 != 、-> 画成一个符号",
	LigaturesOff:    "每个字符各占一格",
	ClickMoveOn:     "单击命令行，光标跳过去",
	ClickMoveOff:    "单击不移动光标",
	RightPasteOn:    "右键直接粘贴",
	RightPasteOff:   "右键打开菜单",
	MiddlePaste:     "中键直接粘贴",
	MiddleMenu:      "中键打开菜单",
	MiddleOff:       "中键不执行操作",
	LinkOn:          "单击就打开链接",
	LinkOffFmt:      "按住 %s 单击才打开链接",
	CopyOn:          "选中即复制",
	CopyOffFmt:      "选中后再按 %s 复制",
	ClipboardAllow:  "服务器可直接写入本机剪贴板",
	ClipboardAsk:    "服务器写剪贴板前先问你",
	ClipboardBlock:  "服务器不能写本机剪贴板",
	PasteConfirmOn:  "多行粘贴先预览",
	PasteConfirmOff: "多行粘贴直接送入，不先预览",
	PasteImageOn:    "粘贴截图：本机保存或经 SSH 上传，并填入路径",
	PasteImageOff:   "Motty 不保存截图，交给前台程序处理",

	CompletionInlineFmt:   "灰字建议，按 %s 接受",
	CompletionList:        "边打字边弹出列表",
	CompletionShortcutFmt: "按 %s 才弹出列表",
	TabCycleOn:            "Tab 在候选之间切换",
	TabCycleOff:           "Tab 交给 shell",
	PasswordHintOn:        "密码提示处列出已存的密码",
	PasswordHintOff:       "密码只能手动输入",
	ShareOn:               "分屏复用同一条连接",
	ShareOff:              "每个分屏重新登录",
	FollowOn:              "终端 cd，文件面板跟着走",
	FollowOff:             "文件面板不跟随",
	TerminalFollowOn:      "文件面板进目录，终端跟着 cd",
	TerminalFollowOff:     "终端不跟随",
	CloseAlways:           "结束就关闭标签",
	CloseClean:            "出错的标签保留",
	CloseKeep:             "结束后都保留",
	RestoreOff:            "标签还原但都没连上，在标签里按 Enter 才连接",
	RestoreActive:         "只自动连上你上次停留的标签",
	RestoreAll:            "所有标签都自动连上",
	ReconnectOff:          "断开后按 Enter 重连",
	ReconnectThree:        "自动重试 3 次",
	ReconnectAll:          "一直重试直到连上",

	OutputWatching: "你正在看 logs…", OutputDeployed: "✓ 部署完成",
	OutputRunning: "蓝：prod 正在输出", OutputDone: "绿：prod 的输出停了",
	OutputFailed: "黄：build 命令失败", OutputNot: "prod 停了、build 失败了，标签上看不出来",
	LigaturesNoteOn: "↑ 字体支持时连成一个符号", LigaturesNoteOff: "↑ 输入什么就显示什么",
	LinkDocs: "文档见", LinkOpened: "已在浏览器打开", Copied: "已复制",
	ClipboardVim: "在服务器的 vim 里执行 \"+y 复制", ClipboardRequest: "vim 请求写入你电脑的剪贴板…",
	ClipboardUpdated: "本机剪贴板已更新", ClipboardBlocked: "已阻止，剪贴板不变",
	ClipboardAskFmt: "%s 想替换你的剪贴板", ClipboardDeny: "拒绝",
	PasteLinesFmt:  "粘贴 %d 行？",
	ImageClipboard: "剪贴板：一张截图", ImageNothingFmt: "按了 %s，不会填入路径",
	CompletionQuiet: "输入时不打扰", CompletionAccept: "接受建议",
	PasswordNone: "没有任何提示，要自己记住密码再输入", PasswordPrompt: "[sudo] deploy 的密码：",
	ShareSplitFmt: "分屏 %d", ShareReuse: "分屏 2 复用连接，秒开", ShareLogin: "分屏 2 重新登录一次…",
	CloseEnded: "两个会话刚刚结束：", CloseExit: "exit 正常退出", CloseFailed: "断线 / 出错",
	CloseAllGone: "两个标签都关闭了", CloseAllKept: "两个标签都保留，可以看最后的输出", CloseCleanGone: "正常退出的关闭，出错的保留",
	RestoreReopen: "你重新打开 Motty，上次的 3 个标签都在",
	ReconnectLost: "连接已断开（网络中断）", ReconnectRetryFmt: "重试 %d/3…",
	ReconnectForeverFmt: "重试中，第 %d 次…", Reconnected: "已重新连接",
}
