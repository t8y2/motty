package i18n

// The relay controls saved SSH hosts, independently of a browser session.
func (m *AISettingsMessages) webMCP(language Language) {
	switch language {
	case Chinese:
		m.MCPHTTPTitle = "Web MCP 服务"
		m.MCPTokenDesc = "客户端必须携带它。重置后所有客户端都会断开。"
		m.MCPEnableDesc = "外部客户端可连接已授权的 SSH 主机。关闭网页后服务仍运行，需要审批的操作在无人在线时会被拒绝。"
		m.MCPSecScope = "主机范围"
		m.MCPAllowAllBody = "客户端无需审批即可在已授权的 SSH 主机上执行高危命令、读写和删除文件，可能导致数据丢失或系统损坏。关闭网页后仍然生效。"
		m.MCPAllowAllWarning = "客户端无需审批即可执行高危命令、修改或删除文件。重新开启服务时仍使用此权限。"
	case TraditionalChinese:
		m.MCPHTTPTitle = "Web MCP 服務"
		m.MCPTokenDesc = "用戶端必須攜帶它。重置後所有用戶端都會中斷。"
		m.MCPEnableDesc = "外部用戶端可連線至已授權的 SSH 主機。關閉網頁後服務仍執行，需要核准的操作在無人上線時會被拒絕。"
		m.MCPSecScope = "主機範圍"
		m.MCPAllowAllBody = "用戶端無需核准即可在已授權的 SSH 主機上執行高風險命令、讀寫和刪除檔案，可能造成資料遺失或系統損壞。關閉網頁後仍然生效。"
		m.MCPAllowAllWarning = "用戶端無需核准即可執行高風險命令、修改或刪除檔案。重新開啟服務時仍使用此權限。"
	case Russian:
		m.MCPHTTPTitle = "Служба Web MCP"
		m.MCPTokenDesc = "Клиенты обязаны передавать токен. При его сбросе все клиенты отключатся."
		m.MCPEnableDesc = "Клиенты подключаются к разрешённым SSH-хостам даже после закрытия страницы. Без открытой страницы запросы на подтверждение отклоняются."
		m.MCPSecScope = "Доступные хосты"
		m.MCPAllowAllBody = "Клиенты смогут без подтверждения выполнять опасные команды, читать, изменять и удалять файлы на разрешённых SSH-хостах даже после закрытия страницы. Это может привести к потере данных или повреждению системы."
		m.MCPAllowAllWarning = "Опасные команды, изменение и удаление файлов не требуют подтверждения. При повторном включении службы этот уровень доступа сохранится."
	default:
		m.MCPHTTPTitle = "Web MCP"
		m.MCPTokenDesc = "Clients must send it. Resetting it disconnects every client."
		m.MCPEnableDesc = "Clients can connect to authorized SSH hosts even after you close the page. Actions that require approval are denied when no page is connected."
		m.MCPSecScope = "Host access"
		m.MCPAllowAllBody = "Clients can run high-risk commands and read, change or delete files on authorized SSH hosts without approval, even after you close the page. This can cause data loss or system damage."
		m.MCPAllowAllWarning = "High-risk commands, file changes and deletions require no approval. This level still applies when you enable the service again."
	}
}
