package i18n

type RemoteLogMessages struct {
	Title, Paths, Add, Edit, Remove, RemovePrompt, Name, Path                         string
	Search, AutoScroll, Live, Connecting, Stopped, Retry, ResizePaths, PathActionsFmt string
	Expand, Restore, Close, NoPaths, SelectPath, NoMatches, Disconnected              string
	InvalidPath, DuplicatePath, PathLimit, PathChanged                                string
	Unavailable                                                                       string

	LogcatTitle, LogcatBuffer, LogcatBufferDefault, LogcatLevel                  string
	LogcatTag, LogcatTagPlaceholder                                              string
	LogcatProcess, LogcatProcessPlaceholder, LogcatProcessApply                  string
	LogcatProcessPick, LogcatProcessLoading, LogcatProcessEmpty                  string
	LogcatProcessClear, LogcatProcessRefresh, LogcatWaitingProcessFmt            string
	LogcatPause, LogcatResume, LogcatClear, LogcatRetryClear, LogcatCopySelected string
	LogcatClearDescriptionFmt                                                    string
	LogcatExport, LogcatExportedFmt, LogcatExportFailedFmt                       string
	LogcatStarting, LogcatWaiting, LogcatStopped, LogcatDisconnected             string
	LogcatPaused, LogcatPausedSkippedFmt, LogcatClearing                         string
	LogcatClearFailedFmt, LogcatResolvingPIDFmt, LogcatProcessNotFoundFmt        string
	LogcatInvalidProcess, LogcatUnsupported                                      string
}

var remoteLogsEnglish = RemoteLogMessages{
	Title: "Server logs", Paths: "Saved paths", Add: "Add path", Edit: "Edit path", Remove: "Remove path",
	RemovePrompt: "Remove the saved path %s?", Name: "Name", Path: "Remote absolute path",
	Search: "Find in log", AutoScroll: "Auto-scroll", Live: "Live",
	ResizePaths: "Resize saved paths", PathActionsFmt: "Actions for %s",
	Connecting: "Opening log", Stopped: "Log stream ended", Retry: "Retry", Expand: "Expand", Restore: "Restore size", Close: "Close logs",
	NoPaths: "Save a path to get started.", SelectPath: "Select a saved path to read its log.",
	NoMatches: "No matches in the retained log.", Disconnected: "SSH disconnected",
	InvalidPath:   "Enter a name and an absolute path without control characters.",
	DuplicatePath: "This path is already saved.", PathLimit: "Up to 64 paths can be saved.",
	PathChanged: "The saved path changed. Reopen it and try again.",
	Unavailable: "This server only accepts an interactive terminal session (such as a bastion), so its logs cannot be read from here. Connect to the target directly, or configure a jump host or shell relay for this host.",

	LogcatTitle: "Logcat", LogcatBuffer: "Buffer", LogcatBufferDefault: "Default", LogcatLevel: "Level",
	LogcatTag: "Tag filter", LogcatTagPlaceholder: "Tag (e.g. ActivityManager:W)",
	LogcatProcess: "PID or package", LogcatProcessPlaceholder: "PID / package name", LogcatProcessApply: "Apply PID or package filter",
	LogcatProcessPick: "Choose running process", LogcatProcessLoading: "Loading processes…", LogcatProcessEmpty: "No running processes",
	LogcatProcessClear: "Clear process filter", LogcatProcessRefresh: "Refresh process list", LogcatWaitingProcessFmt: "Waiting for %s to start or restart…",
	LogcatPause: "Pause capture", LogcatResume: "Resume capture", LogcatRetryClear: "Retry clear", LogcatClear: "Clear device logs", LogcatCopySelected: "Copy selected lines",
	LogcatClearDescriptionFmt: "This permanently clears the selected logcat buffers (%[2]s) on device %[1]s, including entries hidden by filters.",
	LogcatExport:              "Export logcat", LogcatExportedFmt: "Logcat exported to %s", LogcatExportFailedFmt: "Could not export logcat: %v",
	LogcatStarting: "Starting logcat", LogcatWaiting: "Waiting for logcat output…", LogcatStopped: "Logcat stream ended", LogcatDisconnected: "ADB disconnected",
	LogcatPaused: "Capture paused", LogcatPausedSkippedFmt: "Capture paused · %d new lines skipped", LogcatClearing: "Clearing logcat buffer…",
	LogcatClearFailedFmt: "Could not clear logcat buffer: %v", LogcatResolvingPIDFmt: "Resolving PID for %s…", LogcatProcessNotFoundFmt: "Process not running: %s",
	LogcatInvalidProcess: "Enter a positive PID or a valid Android package name.", LogcatUnsupported: "This connection does not support ADB logcat.",
}

var chineseRemoteLogs = RemoteLogMessages{
	Title: "服务器日志", Paths: "已保存路径", Add: "添加路径", Edit: "编辑路径", Remove: "移除路径",
	RemovePrompt: "移除已保存的路径 %s？", Name: "名称", Path: "远端绝对路径",
	Search: "搜索日志", AutoScroll: "自动滚动", Live: "实时",
	ResizePaths: "调整路径列表宽度", PathActionsFmt: "%s 的路径操作",
	Connecting: "正在打开日志", Stopped: "日志流已结束", Retry: "重试", Expand: "展开", Restore: "还原大小", Close: "关闭日志",
	NoPaths: "添加一个路径即可开始。", SelectPath: "选择已保存的路径以读取日志。",
	NoMatches: "当前缓冲区中没有匹配项。", Disconnected: "SSH 已断开",
	InvalidPath:   "请输入名称和绝对路径，且不能包含控制字符。",
	DuplicatePath: "此路径已保存。", PathLimit: "最多可保存 64 个路径。",
	PathChanged: "已保存的路径发生了变化，请重新打开后再试。",
	Unavailable: "服务器只接受交互式终端会话（如堡垒机），无法在此读取它的日志。请直连目标主机，或在主机设置中为该主机配置跳板机或 Shell 中继。",

	LogcatTitle: "Logcat 日志", LogcatBuffer: "缓冲区", LogcatBufferDefault: "默认", LogcatLevel: "日志级别",
	LogcatTag: "Tag 过滤", LogcatTagPlaceholder: "Tag（如 ActivityManager:W）",
	LogcatProcess: "PID 或包名", LogcatProcessPlaceholder: "PID / 包名", LogcatProcessApply: "应用 PID 或包名过滤",
	LogcatProcessPick: "选择运行中的进程", LogcatProcessLoading: "正在加载进程列表…", LogcatProcessEmpty: "未找到运行中的进程",
	LogcatProcessClear: "清除进程过滤", LogcatProcessRefresh: "刷新进程列表", LogcatWaitingProcessFmt: "正在等待 %s 启动或重启…",
	LogcatPause: "暂停抓取", LogcatResume: "继续抓取", LogcatRetryClear: "重试清空", LogcatClear: "清空设备日志", LogcatCopySelected: "复制选中行",
	LogcatClearDescriptionFmt: "将永久清空设备 %s 上所选的日志缓冲区（%s），包括被筛选隐藏的日志。",
	LogcatExport:              "导出日志", LogcatExportedFmt: "日志已导出到 %s", LogcatExportFailedFmt: "导出日志失败：%v",
	LogcatStarting: "正在启动 logcat", LogcatWaiting: "等待 logcat 日志输出…", LogcatStopped: "logcat 日志流已结束", LogcatDisconnected: "ADB 已断开",
	LogcatPaused: "已暂停抓取", LogcatPausedSkippedFmt: "已暂停抓取，已跳过 %d 条新日志", LogcatClearing: "正在清空日志缓冲区…",
	LogcatClearFailedFmt: "清空日志缓冲区失败：%v", LogcatResolvingPIDFmt: "正在解析 %s 的 PID…", LogcatProcessNotFoundFmt: "未找到运行中的进程：%s",
	LogcatInvalidProcess: "请输入正整数 PID 或有效的 Android 包名。", LogcatUnsupported: "当前连接不支持 ADB logcat。",
}
