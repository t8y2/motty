package i18n

// LocalShellMessages labels the saved local shell host form.
type LocalShellMessages struct {
	Choice, Shell, DefaultShell, Directory, DirectoryHint, StartupCommand string
	ErrShell, ErrDirectory, ErrInvalidHost                                string
}

var englishLocalShell = LocalShellMessages{
	Choice: "Local", Shell: "Shell", DefaultShell: "Default shell",
	Directory: "Startup directory", DirectoryHint: "Absolute path on this computer",
	StartupCommand: "Startup command",
	ErrShell:       "Select a shell this computer can start.",
	ErrDirectory:   "Enter an absolute path on this computer.",
	ErrInvalidHost: "This local shell host is not available on this computer.",
}

var chineseLocalShell = LocalShellMessages{
	Choice: "本地", Shell: "Shell", DefaultShell: "默认 Shell",
	Directory: "启动目录", DirectoryHint: "这台电脑上的绝对路径",
	StartupCommand: "启动命令",
	ErrShell:       "请选择这台电脑可以启动的 Shell。",
	ErrDirectory:   "请输入这台电脑上的绝对路径。",
	ErrInvalidHost: "此本地 Shell 主机在这台电脑上不可用。",
}

var traditionalLocalShell = LocalShellMessages{
	Choice: "本機", Shell: "Shell", DefaultShell: "預設 Shell",
	Directory: "啟動目錄", DirectoryHint: "這台電腦上的絕對路徑",
	StartupCommand: "啟動指令",
	ErrShell:       "請選擇這台電腦可以啟動的 Shell。",
	ErrDirectory:   "請輸入這台電腦上的絕對路徑。",
	ErrInvalidHost: "此本機 Shell 主機在這台電腦上不可用。",
}
