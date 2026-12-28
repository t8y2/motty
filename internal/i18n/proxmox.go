package i18n

type ProxmoxMessages struct {
	VerifyFirst, ChangedCert, TrustRetry, TrustSave                                         string
	Server, Add, Edit, Remove, Confirm, Close                                               string
	Endpoint, User, Credential, Proxy, Token, Fingerprint, InvalidFingerprint, InvalidToken string
	InvalidURL, InvalidUser, InvalidProxy, Missing, SaveFailed                              string
	Test, Refresh, Loading, Success, Failed, Empty                                          string
	Running, Stopped, Template, Protocol                                                    string
	Detecting, DetectionFailed, NoDisplay, SelectProtocol                                   string
}

var englishProxmox = ProxmoxMessages{
	VerifyFirst: "Untrusted server certificate. Verify the fingerprint before trusting it. Save after testing to remember it.", ChangedCert: "Certificate changed. Connection blocked. Verify the new fingerprint independently before editing the saved fingerprint.", TrustRetry: "Trust and retry", TrustSave: "Trust, save and reconnect",
	Server: "Server", Add: "Add server", Edit: "Edit", Remove: "Delete", Confirm: "Delete server %s?", Close: "Close",
	Endpoint: "HTTPS URL with optional reverse proxy path (default port 8006)", User: "Login (user@realm)", Credential: "Password identity", Proxy: "SPICE proxy override (optional)", Token: "Token ID only (leave blank for password)", Fingerprint: "Self-signed certificate SHA-256 fingerprint (optional)", InvalidFingerprint: "Enter a 64-digit hexadecimal SHA-256 fingerprint.", InvalidToken: "Enter only the token name. Store the secret in the password identity.",
	InvalidURL: "Enter an HTTPS URL without credentials, query or fragment.", InvalidUser: "Enter a login including the realm, e.g. root@pam.", InvalidProxy: "Enter a SPICE proxy hostname and port.", Missing: "Select an available password identity and unlock the vault.", SaveFailed: "Could not save server settings.",
	Test: "Test connection", Refresh: "Refresh", Loading: "Loading virtual machines…", Success: "Connected · %d VMs", Failed: "Could not list VMs. Check the endpoint, certificate and permissions.", Empty: "No virtual machines visible to this account.",
	Running: "Running", Stopped: "Stopped", Template: "Template", Protocol: "Protocol",
	Detecting: "Detecting…", DetectionFailed: "Detection failed", NoDisplay: "No display", SelectProtocol: "Select",
}

var chineseProxmox = ProxmoxMessages{
	VerifyFirst: "系统不信任此服务器证书。请先向服务器管理员核对下方指纹，确认一致后再信任。", ChangedCert: "服务器证书与已填指纹不符，已停止连接。请先独立核实证书变更，再手动更新指纹。", TrustRetry: "信任并重试", TrustSave: "信任并保存重连",
	Server: "服务器", Add: "添加服务器", Edit: "编辑", Remove: "删除", Confirm: "删除服务器 %s？", Close: "关闭",
	Endpoint: "HTTPS 地址，可含反代路径（默认端口 8006）", User: "登录账号（用户@认证域）", Credential: "密码凭据", Proxy: "覆盖 SPICE 代理（可选）", Token: "令牌 ID（仅名称，留空使用密码）", Fingerprint: "自签证书 SHA-256 指纹（可选）", InvalidFingerprint: "请输入 64 位十六进制 SHA-256 指纹。", InvalidToken: "请仅填写令牌名称，密钥保存在密码凭据中。",
	InvalidURL: "请输入 HTTPS 地址，不能含凭据、查询参数或片段。", InvalidUser: "请输入包含认证域的账号，例如 root@pam。", InvalidProxy: "请输入 SPICE 代理的主机名和端口。", Missing: "请选择可用的密码凭据并解锁凭据库。", SaveFailed: "无法保存服务器配置。",
	Test: "测试连接", Refresh: "刷新", Loading: "正在加载虚拟机…", Success: "连接成功：%d 台虚拟机", Failed: "无法获取虚拟机列表，请检查地址、证书和账号权限。", Empty: "当前账号下没有可见的虚拟机。",
	Running: "运行中", Stopped: "已停止", Template: "模板", Protocol: "协议",
	Detecting: "正在探测…", DetectionFailed: "探测失败", NoDisplay: "无图形显示", SelectProtocol: "请选择",
}

var traditionalProxmox = ProxmoxMessages{
	VerifyFirst: "系統不信任此伺服器憑證。請先與管理員核對下方指紋，確認一致後再信任。", ChangedCert: "憑證指紋不符，已停止連線。請先核實憑證變更，再手動更新指紋。", TrustRetry: "信任並重試", TrustSave: "信任並儲存重連",
	Server: "伺服器", Add: "新增伺服器", Edit: "編輯", Remove: "刪除", Confirm: "刪除伺服器 %s？", Close: "關閉",
	Endpoint: "HTTPS 位址，可含反向代理路徑（預設連接埠 8006）", User: "登入帳號（使用者@驗證領域）", Credential: "密碼憑證", Proxy: "覆寫 SPICE 代理（選填）", Token: "權杖 ID（僅名稱，留空使用密碼）", Fingerprint: "自簽憑證 SHA-256 指紋（選填）", InvalidFingerprint: "請輸入 64 位十六進位 SHA-256 指紋。", InvalidToken: "請僅填寫權杖名稱，密鑰儲存在密碼憑證中。",
	InvalidURL: "請輸入 HTTPS 位址，不能含憑證、查詢參數或片段。", InvalidUser: "請輸入包含驗證領域的帳號，例如 root@pam。", InvalidProxy: "請輸入 SPICE 代理的主機名稱與連接埠。", Missing: "請選擇可用的密碼憑證並解鎖憑證庫。", SaveFailed: "無法儲存伺服器設定。",
	Test: "測試連線", Refresh: "重新整理", Loading: "正在載入虛擬機器…", Success: "連線成功：%d 台虛擬機器", Failed: "無法取得虛擬機器清單，請檢查位址、憑證與帳號權限。", Empty: "目前帳號沒有可見的虛擬機器。",
	Running: "執行中", Stopped: "已停止", Template: "範本", Protocol: "通訊協定",
	Detecting: "正在偵測…", DetectionFailed: "偵測失敗", NoDisplay: "無圖形顯示", SelectProtocol: "請選擇",
}

var russianProxmox = ProxmoxMessages{
	VerifyFirst: "Сертификат сервера не является доверенным. Сверьте отпечаток, прежде чем доверять ему. После проверки сохраните его, чтобы запомнить.", ChangedCert: "Сертификат изменился. Подключение заблокировано. Независимо проверьте новый отпечаток, прежде чем изменять сохранённый.", TrustRetry: "Доверять и повторить", TrustSave: "Доверять, сохранить и переподключиться",
	Server: "Сервер", Add: "Добавить сервер", Edit: "Изменить", Remove: "Удалить", Confirm: "Удалить сервер %s?", Close: "Закрыть",
	Endpoint: "HTTPS-адрес с необязательным путём обратного прокси (порт по умолчанию 8006)", User: "Учётная запись (user@realm)", Credential: "Парольная учётная запись", Proxy: "Переопределение прокси SPICE (необязательно)", Token: "Только идентификатор токена (пусто — пароль)", Fingerprint: "Отпечаток SHA-256 самоподписанного сертификата (необязательно)", InvalidFingerprint: "Введите 64-значный шестнадцатеричный отпечаток SHA-256.", InvalidToken: "Укажите только имя токена. Секрет храните в парольной учётной записи.",
	InvalidURL: "Введите HTTPS-адрес без учётных данных, параметров запроса и фрагмента.", InvalidUser: "Введите имя входа с областью, например root@pam.", InvalidProxy: "Введите имя хоста и порт прокси SPICE.", Missing: "Выберите доступную парольную учётную запись и разблокируйте хранилище.", SaveFailed: "Не удалось сохранить настройки сервера.",
	Test: "Проверить подключение", Refresh: "Обновить", Loading: "Загрузка виртуальных машин…", Success: "Подключено: %d ВМ", Failed: "Не удалось получить список виртуальных машин. Проверьте адрес, сертификат и права.", Empty: "Этой учётной записи не видны виртуальные машины.",
	Running: "Работает", Stopped: "Остановлена", Template: "Шаблон", Protocol: "Протокол",
	Detecting: "Определение…", DetectionFailed: "Ошибка проверки", NoDisplay: "Нет дисплея", SelectProtocol: "Выбрать",
}
