package i18n

// CredentialMessages are the texts of the identities (a shared login name and
// password): the Keychain page's identities tab, the dialog that edits one, the
// confirmation before one is deleted, and the choice in the host form that makes
// a host use one.
type CredentialMessages struct {
	// Title names the tab and heads its page; Description is its line under it
	// and the empty state's explanation.
	Title       string
	Description string
	Empty       string
	// ColumnUsage heads the column that says how many hosts use an identity.
	ColumnUsage     string
	CountFmt        string
	Add             string
	Edit            string
	Delete          string
	UsedByFmt       string
	UsedByNone      string
	DialogAddTitle  string
	DialogEditTitle string
	Name            string
	NamePlaceholder string
	User            string
	UserPlaceholder string
	// Auth is the sign-in method row of the identity dialog; Key is the row that
	// chooses the private key a key identity signs in with.
	Auth           string
	Key            string
	Password       string
	PasswordKeep   string
	Save           string
	DeleteTitle    string
	DeleteFmt      string
	DeleteInUseFmt string
	ErrorName      string
	ErrorNameTaken string
	ErrorPassword  string
	ErrorKey       string
	ErrorTooMany   string
	ErrorVaultFmt  string
	// NoKeys is the dialog's hint when the key library is empty, and MissingKey
	// names a key identity whose key is no longer imported.
	NoKeys     string
	MissingKey string
	// FieldSource is the host form's choice of where the password comes from;
	// SourceOwn is its first item: the password kept with this host alone.
	FieldSource string
	SourceOwn   string
	Selection   CredentialSelectionMessages
	// SourceMissing names a shared password the host asks for that is gone.
	SourceMissing string
	// StatusRefused is shown at the password prompt when a shared saved
	// password was refused: it is kept, because other hosts use it too.
	StatusRefused string
}

type CredentialSelectionMessages struct {
	SelectAll           string
	SelectRowLabel      string
	SelectedFmt         string
	CopySelected        string
	CopiedSelectedFmt   string
	ClearSelection      string
	DeleteSelected      string
	DeleteSelectedTitle string
	DeleteSelectedFmt   string
	DeletedSelectedFmt  string
}

var englishCredentials = CredentialMessages{
	Title:           "Identities",
	Description:     "Keep a login name and a password or key once and let several hosts use them. Change them here and every host that uses them follows. Choose one in the host form.",
	Empty:           "No identities yet",
	ColumnUsage:     "Used by",
	CountFmt:        "%d identities",
	Add:             "Add identity",
	Edit:            "Edit",
	Delete:          "Delete",
	UsedByFmt:       "Used by %d hosts",
	UsedByNone:      "Not used by any host",
	DialogAddTitle:  "Add identity",
	DialogEditTitle: "Edit identity",
	Name:            "Name",
	NamePlaceholder: "e.g. Internal servers",
	User:            "Login name",
	UserPlaceholder: "e.g. root (optional)",
	Auth:            "Authentication",
	Key:             "Private key",
	Password:        "Password",
	PasswordKeep:    "Leave empty to keep",
	Save:            "Save",
	DeleteTitle:     "Delete identity",
	DeleteFmt:       "Delete the identity %q? The password is removed from the vault and cannot be recovered.",
	DeleteInUseFmt:  "%d hosts use it and will ask for their password again.",
	ErrorName:       "Enter a name.",
	ErrorNameTaken:  "An identity with this name already exists.",
	ErrorPassword:   "Enter a password.",
	ErrorKey:        "Choose a private key.",
	ErrorTooMany:    "There are too many identities.",
	ErrorVaultFmt:   "Could not save the password: %s",
	NoKeys:          "No imported private key yet. Import one under SSH keys first.",
	MissingKey:      "Missing key",
	FieldSource:     "Password source",
	SourceOwn:       "This host only",
	SourceMissing:   "Missing identity",
	StatusRefused:   "The identity's password was refused. It was kept because other hosts use it; change it in Keychain.",
}

var chineseCredentials = CredentialMessages{
	Title:           "身份",
	Description:     "保存常用账号、密码或私钥，供多台主机复用，修改后统一生效。",
	Empty:           "尚未添加身份",
	ColumnUsage:     "使用情况",
	CountFmt:        "%d 个身份",
	Add:             "添加身份",
	Edit:            "编辑",
	Delete:          "删除",
	UsedByFmt:       "被 %d 台主机使用",
	UsedByNone:      "没有主机使用",
	DialogAddTitle:  "添加身份",
	DialogEditTitle: "编辑身份",
	Name:            "名称",
	NamePlaceholder: "例如：内网服务器",
	User:            "用户名",
	UserPlaceholder: "例如：root（可留空）",
	Auth:            "认证方式",
	Key:             "私钥",
	Password:        "密码",
	PasswordKeep:    "留空则保持不变",
	Save:            "保存",
	DeleteTitle:     "删除身份",
	DeleteFmt:       "删除身份“%s”？密码会从密码库中移除，无法恢复。",
	DeleteInUseFmt:  "有 %d 台主机在使用它，之后连接时需要重新输入密码。",
	ErrorName:       "请输入名称。",
	ErrorNameTaken:  "已存在同名的身份。",
	ErrorPassword:   "请输入密码。",
	ErrorKey:        "请选择一个私钥。",
	ErrorTooMany:    "身份过多。",
	ErrorVaultFmt:   "无法保存密码：%s",
	NoKeys:          "还没有可用的私钥，请先在“SSH 密钥”中导入。",
	MissingKey:      "密钥已不存在",
	FieldSource:     "密码来源",
	SourceOwn:       "仅此主机",
	SourceMissing:   "身份已不存在",
	StatusRefused:   "该身份的密码被拒绝，因仍有其他主机引用而未删除，请在密钥链中修改。",
}

var traditionalCredentials = CredentialMessages{
	Title:           "身份",
	Description:     "儲存常用帳號、密碼或私密金鑰，供多台主機重複使用，修改後統一生效。",
	Empty:           "尚未新增身份",
	ColumnUsage:     "使用情況",
	CountFmt:        "%d 個身份",
	Add:             "新增身份",
	Edit:            "編輯",
	Delete:          "刪除",
	UsedByFmt:       "被 %d 台主機使用",
	UsedByNone:      "沒有主機使用",
	DialogAddTitle:  "新增身份",
	DialogEditTitle: "編輯身份",
	Name:            "名稱",
	NamePlaceholder: "例如：內網伺服器",
	User:            "使用者名稱",
	UserPlaceholder: "例如：root（可留空）",
	Auth:            "認證方式",
	Key:             "私密金鑰",
	Password:        "密碼",
	PasswordKeep:    "留空則保持不變",
	Save:            "儲存",
	DeleteTitle:     "刪除身份",
	DeleteFmt:       "刪除身份「%s」？密碼會從密碼庫中移除，無法復原。",
	DeleteInUseFmt:  "有 %d 台主機在使用它，之後連線時需要重新輸入密碼。",
	ErrorName:       "請輸入名稱。",
	ErrorNameTaken:  "已存在同名的身份。",
	ErrorPassword:   "請輸入密碼。",
	ErrorKey:        "請選擇一組私密金鑰。",
	ErrorTooMany:    "身份過多。",
	ErrorVaultFmt:   "無法儲存密碼：%s",
	NoKeys:          "還沒有可用的私密金鑰，請先在「SSH 金鑰」中匯入。",
	MissingKey:      "金鑰已不存在",
	FieldSource:     "密碼來源",
	SourceOwn:       "僅此主機",
	SourceMissing:   "身份已不存在",
	StatusRefused:   "該身份的密碼被拒絕，因仍有其他主機引用而未刪除，請在金鑰中修改。",
}

var englishCredentialSelection = CredentialSelectionMessages{
	SelectAll:           "Select all identities",
	SelectRowLabel:      "Select identity",
	SelectedFmt:         "%d identities selected",
	CopySelected:        "Copy login names",
	CopiedSelectedFmt:   "Copied %d login names",
	ClearSelection:      "Clear selection",
	DeleteSelected:      "Delete selected",
	DeleteSelectedTitle: "Delete selected identities?",
	DeleteSelectedFmt:   "Delete %d selected identities? Their passwords will be removed. Hosts keep their login names and use host passwords.",
	DeletedSelectedFmt:  "Deleted %d identities",
}

var chineseCredentialSelection = CredentialSelectionMessages{
	SelectAll:           "全选身份",
	SelectRowLabel:      "选择身份",
	SelectedFmt:         "已选择 %d 个身份",
	CopySelected:        "复制登录名",
	CopiedSelectedFmt:   "已复制 %d 个登录名",
	ClearSelection:      "清除选择",
	DeleteSelected:      "删除所选",
	DeleteSelectedTitle: "删除所选身份？",
	DeleteSelectedFmt:   "确认删除选中的 %d 个身份？密码将从保险库移除，相关主机会保留登录名并改用主机密码。",
	DeletedSelectedFmt:  "已删除 %d 个身份",
}

var traditionalCredentialSelection = CredentialSelectionMessages{
	SelectAll:           "全選身份",
	SelectRowLabel:      "選取身份",
	SelectedFmt:         "已選取 %d 個身份",
	CopySelected:        "複製登入名稱",
	CopiedSelectedFmt:   "已複製 %d 個登入名稱",
	ClearSelection:      "清除選取",
	DeleteSelected:      "刪除所選",
	DeleteSelectedTitle: "刪除所選身份？",
	DeleteSelectedFmt:   "確認刪除選取的 %d 個身份？密碼會從保險庫移除，相關主機保留登入名稱並改用主機密碼。",
	DeletedSelectedFmt:  "已刪除 %d 個身份",
}
