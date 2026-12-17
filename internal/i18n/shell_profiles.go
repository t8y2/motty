package i18n

// ShellProfileMessages are the texts of reusable shell environment profiles:
// the Settings group, the add/edit/review dialog, host binding controls,
// local warnings, and in-session hot reload commands.
type ShellProfileMessages struct {
	Group                 string
	RowDescription        string
	Add                   string
	Edit                  string
	Review                string
	Delete                string
	UsedByFmt             string
	UsedByNone            string
	SourceInline          string
	SourceLocalFile       string
	InlineSummaryFmt      string
	InlineEmptySummary    string
	LocalFileUnset        string
	NeedsReviewBadge      string
	DialogAddTitle        string
	DialogEditTitle       string
	SourceLabel           string
	Name                  string
	NamePlaceholder       string
	EnvLabel              string
	EnvPlaceholder        string
	ScriptLabel           string
	ScriptPlaceholder     string
	LocalFileLabel        string
	LocalFileHint         string
	ChooseFile            string
	ClearFile             string
	FilePickerTitle       string
	FilePickerFailed      string
	ReviewNotice          string
	Save                  string
	TrustAndSave          string
	DeleteTitle           string
	DeleteFmt             string
	DeleteInUseFmt        string
	ErrorName             string
	ErrorNameTaken        string
	ErrorTooMany          string
	ErrorEnv              string
	ErrorEmpty            string
	ErrorFileNotRegular   string
	ErrorTooLarge         string
	ErrorBinary           string
	ErrorReadFmt          string
	HostFieldLabel        string
	HostFieldPlaceholder  string
	HostFieldEmpty        string
	HostFieldCreate       string
	HostFieldNote         string
	HostNeedsReviewSuffix string
	HostMissingSuffix     string
	WarnSkippedFmt        string
	WarnNeedsReview       string
	WarnMissingFile       string
	WarnWebLocalFile      string
	WarnMissingProfile    string
	WarnCombinedTooLarge  string
	WarnUnsupportedShell  string
	WarnUnavailable       string
	WarnUploadFailed      string
	ReloadFailed          string
	ReloadCurrent         string
	ReloadAll             string
	ReloadDone            string
	ReloadNothing         string
	ReloadSkippedBusy     string
	ReloadAllSummaryFmt   string
	ReloadAllNone         string
}

var englishShellProfiles = ShellProfileMessages{
	Group:                 "Shell profiles",
	RowDescription:        "Save reusable environment variables and Bash/Zsh scripts, then layer them onto SSH hosts. Synced scripts require review on each device before running.",
	Add:                   "Add profile",
	Edit:                  "Edit",
	Review:                "Review",
	Delete:                "Delete",
	UsedByFmt:             "Used by %d hosts",
	UsedByNone:            "Not used by any host",
	SourceInline:          "Synced script",
	SourceLocalFile:       "Local file",
	InlineSummaryFmt:      "%d bytes",
	InlineEmptySummary:    "Environment only",
	LocalFileUnset:        "No file chosen",
	NeedsReviewBadge:      "Needs local review",
	DialogAddTitle:        "Add shell profile",
	DialogEditTitle:       "Edit shell profile",
	SourceLabel:           "Source",
	Name:                  "Name",
	NamePlaceholder:       "e.g. Common aliases",
	EnvLabel:              "Environment variables (exported on login)",
	EnvPlaceholder:        "MY_VAR=value (one per line, bypasses sshd AcceptEnv)",
	ScriptLabel:           "Shell script (Bash / Zsh)",
	ScriptPlaceholder:     "alias ll='ls -la'\n# Context: MOTTY_HOST_LABEL, MOTTY_HOST_GROUP, MOTTY_HOST_TAGS, MOTTY_HOST_COLOR",
	LocalFileLabel:        "Local script file",
	LocalFileHint:         "Path stays on this device only. Pick a readable text file up to 128 KiB.",
	ChooseFile:            "Choose...",
	ClearFile:             "Clear",
	FilePickerTitle:       "Choose local shell script",
	FilePickerFailed:      "Could not open file chooser",
	ReviewNotice:          "This synced profile was added or updated elsewhere. Inspect its variables and script, then trust it before hosts run it on this computer.",
	Save:                  "Save",
	TrustAndSave:          "Trust and save",
	DeleteTitle:           "Delete shell profile",
	DeleteFmt:             "Delete shell profile %q?",
	DeleteInUseFmt:        "Hosts using it: %d. It will be detached from them.",
	ErrorName:             "Enter a name.",
	ErrorNameTaken:        "A shell profile with this name already exists.",
	ErrorTooMany:          "There are too many shell profiles.",
	ErrorEnv:              "Enter environment variables as NAME=value, one per line, without duplicate names.",
	ErrorEmpty:            "Add at least one environment variable, script, or local file.",
	ErrorFileNotRegular:   "Choose a readable local text file.",
	ErrorTooLarge:         "The script exceeds 128 KiB.",
	ErrorBinary:           "The script contains binary null bytes and cannot be sourced.",
	ErrorReadFmt:          "Could not read local file: %s",
	HostFieldLabel:        "Shell profiles",
	HostFieldPlaceholder:  "Select shell profiles...",
	HostFieldEmpty:        "Create profiles in Settings › Connection › Shell profiles",
	HostFieldCreate:       "Create profiles in Settings",
	HostFieldNote:         "Runs selected profiles in order on SSH Bash/Zsh login without modifying remote dotfiles. Sets MOTTY_HOST_LABEL, MOTTY_HOST_GROUP, MOTTY_HOST_TAGS, and MOTTY_HOST_COLOR.",
	HostNeedsReviewSuffix: " (needs review)",
	HostMissingSuffix:     " (missing)",
	WarnSkippedFmt:        "%s: %s",
	WarnNeedsReview:       "needs local review in Settings before running",
	WarnMissingFile:       "local file not set on this device",
	WarnWebLocalFile:      "local file profiles are unavailable in the web version",
	WarnMissingProfile:    "profile no longer exists",
	WarnCombinedTooLarge:  "combined shell profiles exceed 128 KiB",
	WarnUnsupportedShell:  "requires remote Bash or Zsh",
	WarnUnavailable:       "server refused command sessions",
	WarnUploadFailed:      "could not upload shell profiles to the server",
	ReloadFailed:          "Shell environment not applied: the shell could not read the uploaded profiles.",
	ReloadCurrent:         "Reload shell environment",
	ReloadAll:             "Reload all shell environments",
	ReloadDone:            "Shell environment reloaded.",
	ReloadNothing:         "No runnable shell profiles to reload.",
	ReloadSkippedBusy:     "Terminal is busy or has unsubmitted input; reload skipped.",
	ReloadAllSummaryFmt:   "Reloaded %d shell environment(s) (%d busy skipped).",
	ReloadAllNone:         "No open SSH terminals have shell profiles configured.",
}

var chineseShellProfiles = ShellProfileMessages{
	Group:                 "会话环境配置",
	RowDescription:        "保存可复用的环境变量和 Bash/Zsh 脚本，在主机中按顺序叠加注入。跨设备同步的内置脚本需在本机审阅信任后生效。",
	Add:                   "添加配置",
	Edit:                  "编辑",
	Review:                "审阅",
	Delete:                "删除",
	UsedByFmt:             "被 %d 台主机使用",
	UsedByNone:            "没有主机使用",
	SourceInline:          "内置脚本",
	SourceLocalFile:       "本机文件",
	InlineSummaryFmt:      "%d 字节",
	InlineEmptySummary:    "仅环境变量",
	LocalFileUnset:        "未选择文件",
	NeedsReviewBadge:      "待本机确认",
	DialogAddTitle:        "添加会话环境配置",
	DialogEditTitle:       "编辑会话环境配置",
	SourceLabel:           "来源",
	Name:                  "名称",
	NamePlaceholder:       "例如：通用别名",
	EnvLabel:              "环境变量（登录后直接导出）",
	EnvPlaceholder:        "MY_VAR=value（每行一条，无需服务器 AcceptEnv）",
	ScriptLabel:           "脚本内容（Bash / Zsh）",
	ScriptPlaceholder:     "alias ll='ls -la'\n# 上下文变量：MOTTY_HOST_LABEL、MOTTY_HOST_GROUP、MOTTY_HOST_TAGS、MOTTY_HOST_COLOR",
	LocalFileLabel:        "本机脚本文件",
	LocalFileHint:         "路径仅保存在本机。请选择不超过 128 KiB 的普通文本文件。",
	ChooseFile:            "选择…",
	ClearFile:             "清除",
	FilePickerTitle:       "选择本机环境脚本",
	FilePickerFailed:      "无法打开文件选择器",
	ReviewNotice:          "此配置从云端同步或在其他设备上更新。请先检查环境变量与脚本内容，确认安全后再信任并保存。",
	Save:                  "保存",
	TrustAndSave:          "信任并保存",
	DeleteTitle:           "删除会话环境配置",
	DeleteFmt:             "删除会话环境配置“%s”？",
	DeleteInUseFmt:        "使用它的主机：%d 台，删除后将自动解除绑定。",
	ErrorName:             "请输入名称。",
	ErrorNameTaken:        "已存在同名的会话环境配置。",
	ErrorTooMany:          "会话环境配置数量已达上限。",
	ErrorEnv:              "请按每行一条 NAME=value 格式输入环境变量，且不得重复。",
	ErrorEmpty:            "请至少填写环境变量、脚本内容或选择一个本机文件。",
	ErrorFileNotRegular:   "请选择可读的本机普通文本文件。",
	ErrorTooLarge:         "脚本内容超过 128 KiB 上限。",
	ErrorBinary:           "脚本包含二进制空字节，无法加载。",
	ErrorReadFmt:          "无法读取本机文件：%s",
	HostFieldLabel:        "会话环境配置",
	HostFieldPlaceholder:  "选择要叠加的环境配置…",
	HostFieldEmpty:        "请先在「设置 › 连接 › 会话环境配置」创建配置",
	HostFieldCreate:       "请先到设置中创建配置",
	HostFieldNote:         "在 SSH 登录到 Bash/Zsh 时按勾选顺序执行所选配置，不修改远端 dotfiles，并预先导出 MOTTY_HOST_LABEL、MOTTY_HOST_GROUP、MOTTY_HOST_TAGS 与 MOTTY_HOST_COLOR。",
	HostNeedsReviewSuffix: "（待确认）",
	HostMissingSuffix:     "（已缺失）",
	WarnSkippedFmt:        "%s：%s",
	WarnNeedsReview:       "需先在设置中审阅并信任后才能执行",
	WarnMissingFile:       "当前设备未设置本机文件路径",
	WarnWebLocalFile:      "网页版不支持读取本机文件配置",
	WarnMissingProfile:    "配置已不存在",
	WarnCombinedTooLarge:  "叠加后的环境配置总大小超过 128 KiB",
	WarnUnsupportedShell:  "仅支持远程 Bash 或 Zsh",
	WarnUnavailable:       "服务器禁用了命令通道",
	WarnUploadFailed:      "上传环境配置到服务器失败",
	ReloadFailed:          "会话环境未生效：当前 shell 无法读取上传的配置文件。",
	ReloadCurrent:         "重新加载会话环境",
	ReloadAll:             "重新加载全部会话环境",
	ReloadDone:            "会话环境已重新加载。",
	ReloadNothing:         "没有可执行的会话环境配置。",
	ReloadSkippedBusy:     "终端正在运行程序或仍有未提交输入，已跳过重载。",
	ReloadAllSummaryFmt:   "已触发 %d 个终端重载会话环境（跳过 %d 个正忙终端）。",
	ReloadAllNone:         "当前没有已绑定环境配置的 SSH 终端。",
}

var traditionalShellProfiles = ShellProfileMessages{
	Group:                 "工作階段環境設定",
	RowDescription:        "儲存可重複使用的環境變數和 Bash/Zsh 指令碼，在主機中按順序疊加注入。跨裝置同步的內建指令碼需在本機檢視信任後生效。",
	Add:                   "新增設定",
	Edit:                  "編輯",
	Review:                "檢視",
	Delete:                "刪除",
	UsedByFmt:             "被 %d 台主機使用",
	UsedByNone:            "沒有主機使用",
	SourceInline:          "內建指令碼",
	SourceLocalFile:       "本機檔案",
	InlineSummaryFmt:      "%d 位元組",
	InlineEmptySummary:    "僅環境變數",
	LocalFileUnset:        "未選擇檔案",
	NeedsReviewBadge:      "待本機確認",
	DialogAddTitle:        "新增工作階段環境設定",
	DialogEditTitle:       "編輯工作階段環境設定",
	SourceLabel:           "來源",
	Name:                  "名稱",
	NamePlaceholder:       "例如：通用別名",
	EnvLabel:              "環境變數（登入後直接匯出）",
	EnvPlaceholder:        "MY_VAR=value（每行一條，無需伺服器 AcceptEnv）",
	ScriptLabel:           "指令碼內容（Bash / Zsh）",
	ScriptPlaceholder:     "alias ll='ls -la'\n# 上下文變數：MOTTY_HOST_LABEL、MOTTY_HOST_GROUP、MOTTY_HOST_TAGS、MOTTY_HOST_COLOR",
	LocalFileLabel:        "本機指令碼檔案",
	LocalFileHint:         "路徑僅儲存在本機。請選擇不超過 128 KiB 的普通文字檔案。",
	ChooseFile:            "選擇…",
	ClearFile:             "清除",
	FilePickerTitle:       "選擇本機環境指令碼",
	FilePickerFailed:      "無法開啟檔案選擇器",
	ReviewNotice:          "此設定從雲端同步或在其他裝置上更新。請先檢查環境變數與指令碼內容，確認安全後再信任並儲存。",
	Save:                  "儲存",
	TrustAndSave:          "信任並儲存",
	DeleteTitle:           "刪除工作階段環境設定",
	DeleteFmt:             "刪除工作階段環境設定「%s」？",
	DeleteInUseFmt:        "使用它的主機：%d 台，刪除後將自動解除綁定。",
	ErrorName:             "請輸入名稱。",
	ErrorNameTaken:        "已存在同名的工作階段環境設定。",
	ErrorTooMany:          "工作階段環境設定數量已達上限。",
	ErrorEnv:              "請按每行一條 NAME=value 格式輸入環境變數，且不得重複。",
	ErrorEmpty:            "請至少填寫環境變數、指令碼內容或選擇一個本機檔案。",
	ErrorFileNotRegular:   "請選擇可讀的本機普通文字檔案。",
	ErrorTooLarge:         "指令碼內容超過 128 KiB 上限。",
	ErrorBinary:           "指令碼包含二進位空位元組，無法載入。",
	ErrorReadFmt:          "無法讀取本機檔案：%s",
	HostFieldLabel:        "工作階段環境設定",
	HostFieldPlaceholder:  "選擇要疊加的環境設定…",
	HostFieldEmpty:        "請先在「設定 › 連線 › 工作階段環境設定」建立設定",
	HostFieldCreate:       "請先到設定中建立設定",
	HostFieldNote:         "在 SSH 登入到 Bash/Zsh 時按勾選順序執行所選設定，不修改遠端 dotfiles，並預先匯出 MOTTY_HOST_LABEL、MOTTY_HOST_GROUP、MOTTY_HOST_TAGS 與 MOTTY_HOST_COLOR。",
	HostNeedsReviewSuffix: "（待確認）",
	HostMissingSuffix:     "（已缺失）",
	WarnSkippedFmt:        "%s：%s",
	WarnNeedsReview:       "需先在設定中檢視並信任後才能執行",
	WarnMissingFile:       "目前裝置未設定本機檔案路徑",
	WarnWebLocalFile:      "網頁版不支援讀取本機檔案設定",
	WarnMissingProfile:    "設定已不存在",
	WarnCombinedTooLarge:  "疊加後的環境設定總大小超過 128 KiB",
	WarnUnsupportedShell:  "僅支援遠端 Bash 或 Zsh",
	WarnUnavailable:       "伺服器停用了指令通道",
	WarnUploadFailed:      "上傳環境設定到伺服器失敗",
	ReloadFailed:          "工作階段環境未生效：目前 shell 無法讀取上傳的設定檔。",
	ReloadCurrent:         "重新載入工作階段環境",
	ReloadAll:             "重新載入全部工作階段環境",
	ReloadDone:            "工作階段環境已重新載入。",
	ReloadNothing:         "沒有可執行的工作階段環境設定。",
	ReloadSkippedBusy:     "終端機正在執行程式或仍有未送出輸入，已略過重載。",
	ReloadAllSummaryFmt:   "已觸發 %d 個終端機重載工作階段環境（略過 %d 個忙碌終端機）。",
	ReloadAllNone:         "目前沒有已綁定環境設定的 SSH 終端機。",
}
