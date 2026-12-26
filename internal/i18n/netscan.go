package i18n

// NetScanMessages holds the strings for the built-in local network and port
// scanner page.
type NetScanMessages struct {
	Title       string
	Description string

	TabNetwork string
	TabPorts   string

	TargetLabel       string
	TargetPlaceholder string
	HostLabel         string
	HostPlaceholder   string
	PortsLabel        string
	PortsPlaceholder  string

	PresetCommon string
	PresetRemote string
	PresetTop    string

	Scan      string
	Stop      string
	Clear     string
	ScanPorts string
	Connect   string
	AddHost   string

	ColumnIP      string
	ColumnHost    string
	ColumnMAC     string
	ColumnPorts   string
	ColumnLatency string
	ColumnActions string
	ColumnPort    string
	ColumnService string
	ColumnBanner  string

	NetworkListLabel string
	PortsListLabel   string

	EmptyNetworkTitle string
	EmptyNetworkSub   string
	EmptyPortsTitle   string
	EmptyPortsSub     string
	NoHostsTitle      string
	NoHostsSub        string
	NoOpenPortsTitle  string
	NoOpenPortsSub    string
	UnavailableTitle  string
	UnavailableSub    string

	ScanningProgressFmt string
	HostCountFmt        string
	PortCountFmt        string
	ScanCompleted       string
	ScanStopped         string
	ResolvedIPFmt       string

	ErrEmptyTarget    string
	ErrInvalidTarget  string
	ErrTooManyHosts   string
	ErrEmptyPorts     string
	ErrInvalidPorts   string
	ErrResolveHostFmt string
	ErrScanFailedFmt  string

	ConnectProtocolFmt string
	ScanPortsOfFmt     string
	AddHostOfFmt       string
}

var englishNetScan = NetScanMessages{
	Title:       "Network Scanner",
	Description: "Discover live hosts and open ports locally. All scans run directly on this computer with no external data sent.",

	TabNetwork: "Network scanner",
	TabPorts:   "Port scanner",

	TargetLabel:       "IP range or subnet",
	TargetPlaceholder: "192.168.1.1-254 or 192.168.1.0/24",
	HostLabel:         "Target host or IP",
	HostPlaceholder:   "192.168.1.10",
	PortsLabel:        "Port range",
	PortsPlaceholder:  "22, 80, 443, 3389, 5900-5905",

	PresetCommon: "Common",
	PresetRemote: "SSH / RDP / VNC",
	PresetTop:    "1–1024",

	Scan:      "Scan",
	Stop:      "Stop",
	Clear:     "Clear",
	ScanPorts: "Ports",
	Connect:   "Connect",
	AddHost:   "Add host",

	ColumnIP:      "IP address",
	ColumnHost:    "Hostname",
	ColumnMAC:     "MAC address",
	ColumnPorts:   "Open ports",
	ColumnLatency: "Latency",
	ColumnActions: "Actions",
	ColumnPort:    "Port",
	ColumnService: "Service",
	ColumnBanner:  "Banner",

	NetworkListLabel: "Discovered hosts",
	PortsListLabel:   "Open ports",

	EmptyNetworkTitle: "Ready to scan local network",
	EmptyNetworkSub:   "Enter an IP range or CIDR subnet above, then click Scan to discover live hosts, hostnames, MAC addresses, and remote services.",
	EmptyPortsTitle:   "Ready to scan ports",
	EmptyPortsSub:     "Enter a host or IP and a port range above, then click Scan to list open TCP ports and services.",
	NoHostsTitle:      "No live hosts found",
	NoHostsSub:        "No hosts responded in the scanned range. Check the subnet or firewall rules and try again.",
	NoOpenPortsTitle:  "No open ports found",
	NoOpenPortsSub:    "None of the scanned TCP ports accepted a connection on this target.",
	UnavailableTitle:  "Local scanning unavailable",
	UnavailableSub:    "Direct TCP and ARP scanning is only available in the desktop application.",

	ScanningProgressFmt: "Scanning %d / %d…",
	HostCountFmt:        "%d hosts",
	PortCountFmt:        "%d open ports",
	ScanCompleted:       "Scan completed",
	ScanStopped:         "Scan stopped",
	ResolvedIPFmt:       "Target IP: %s",

	ErrEmptyTarget:    "Enter an IP address, range (192.168.1.1-254), or CIDR subnet.",
	ErrInvalidTarget:  "Invalid IP, range, or CIDR subnet.",
	ErrTooManyHosts:   "Range is too large (maximum 4,096 hosts per scan).",
	ErrEmptyPorts:     "Enter at least one port or port range (1–65535).",
	ErrInvalidPorts:   "Invalid port specification. Use ports like 22, 80, 3389, 5900-5905.",
	ErrResolveHostFmt: "Could not resolve host: %s",
	ErrScanFailedFmt:  "Scan failed: %s",

	ConnectProtocolFmt: "Connect %s (%s)",
	ScanPortsOfFmt:     "Scan ports on %s",
	AddHostOfFmt:       "Add %s to hosts",
}

var chineseNetScan = NetScanMessages{
	Title:       "网络扫描",
	Description: "纯本地扫描存活主机与开放端口，不向外部发送任何数据。",

	TabNetwork: "网络扫描",
	TabPorts:   "端口扫描",

	TargetLabel:       "IP 段或网段",
	TargetPlaceholder: "192.168.1.1-254 或 192.168.1.0/24",
	HostLabel:         "目标主机或 IP",
	HostPlaceholder:   "192.168.1.10",
	PortsLabel:        "端口范围",
	PortsPlaceholder:  "22, 80, 443, 3389, 5900-5905",

	PresetCommon: "常用端口",
	PresetRemote: "SSH / RDP / VNC",
	PresetTop:    "1–1024",

	Scan:      "开始扫描",
	Stop:      "停止",
	Clear:     "清空",
	ScanPorts: "扫端口",
	Connect:   "连接",
	AddHost:   "加入主机",

	ColumnIP:      "IP 地址",
	ColumnHost:    "主机名",
	ColumnMAC:     "MAC 地址",
	ColumnPorts:   "开放端口",
	ColumnLatency: "延迟",
	ColumnActions: "操作",
	ColumnPort:    "端口",
	ColumnService: "服务",
	ColumnBanner:  "标识",

	NetworkListLabel: "存活主机列表",
	PortsListLabel:   "开放端口列表",

	EmptyNetworkTitle: "准备扫描本地网络",
	EmptyNetworkSub:   "输入 IP 段或网段（如 192.168.1.1-254）后点击开始扫描，列出存活主机、主机名、MAC 及常用远程端口。",
	EmptyPortsTitle:   "准备扫描目标端口",
	EmptyPortsSub:     "输入目标主机 IP 和端口范围后点击开始扫描，列出开放端口与对应服务名。",
	NoHostsTitle:      "未发现存活主机",
	NoHostsSub:        "当前扫描范围内没有主机响应，请检查网段或防火墙设置后重试。",
	NoOpenPortsTitle:  "未发现开放端口",
	NoOpenPortsSub:    "目标主机在所选端口范围内未检测到开放的 TCP 端口。",
	UnavailableTitle:  "当前环境不支持本地扫描",
	UnavailableSub:    "直接 TCP 与本地 ARP 扫描仅在桌面端可用。",

	ScanningProgressFmt: "正在扫描 %d / %d…",
	HostCountFmt:        "共 %d 台主机",
	PortCountFmt:        "共 %d 个开放端口",
	ScanCompleted:       "扫描完成",
	ScanStopped:         "已停止扫描",
	ResolvedIPFmt:       "目标 IP：%s",

	ErrEmptyTarget:    "请输入 IP 地址、IP 段（如 192.168.1.1-254）或 CIDR 网段。",
	ErrInvalidTarget:  "IP 地址、IP 段或网段格式无效。",
	ErrTooManyHosts:   "扫描范围过大（单次最多支持 4,096 个主机地址）。",
	ErrEmptyPorts:     "请输入至少一个端口或端口范围（1–65535）。",
	ErrInvalidPorts:   "端口格式无效，请使用类似 22, 80, 3389, 5900-5905 的写法。",
	ErrResolveHostFmt: "无法解析目标主机：%s",
	ErrScanFailedFmt:  "扫描失败：%s",

	ConnectProtocolFmt: "连接 %s（%s）",
	ScanPortsOfFmt:     "扫描 %s 的端口",
	AddHostOfFmt:       "将 %s 加入主机列表",
}

var russianNetScan = NetScanMessages{
	Title:       "Сканер сети",
	Description: "Локальный поиск активных хостов и открытых портов без отправки данных наружу.",

	TabNetwork: "Сканер сети",
	TabPorts:   "Сканер портов",

	TargetLabel:       "Диапазон IP или подсеть",
	TargetPlaceholder: "192.168.1.1-254 или 192.168.1.0/24",
	HostLabel:         "Хост или IP-адрес",
	HostPlaceholder:   "192.168.1.10",
	PortsLabel:        "Диапазон портов",
	PortsPlaceholder:  "22, 80, 443, 3389, 5900-5905",

	PresetCommon: "Частые",
	PresetRemote: "Удалённый доступ",
	PresetTop:    "1–1024",

	Scan:      "Сканировать",
	Stop:      "Остановить",
	Clear:     "Очистить",
	ScanPorts: "Порты",
	Connect:   "Подключиться",
	AddHost:   "Добавить хост",

	ColumnIP:      "IP-адрес",
	ColumnHost:    "Имя хоста",
	ColumnMAC:     "MAC-адрес",
	ColumnPorts:   "Открытые порты",
	ColumnLatency: "Задержка",
	ColumnActions: "Действия",
	ColumnPort:    "Порт",
	ColumnService: "Служба",
	ColumnBanner:  "Баннер",

	NetworkListLabel: "Найденные хосты",
	PortsListLabel:   "Открытые порты",

	EmptyNetworkTitle: "Готово к сканированию локальной сети",
	EmptyNetworkSub:   "Введите диапазон IP или подсеть CIDR выше и нажмите «Сканировать», чтобы найти активные хосты, имена, MAC-адреса и открытые службы.",
	EmptyPortsTitle:   "Готово к сканированию портов",
	EmptyPortsSub:     "Введите хост или IP и диапазон портов выше, затем нажмите «Сканировать», чтобы увидеть открытые TCP-порты и службы.",
	NoHostsTitle:      "Активные хосты не найдены",
	NoHostsSub:        "В указанном диапазоне никто не ответил. Проверьте подсеть или правила брандмауэра и повторите попытку.",
	NoOpenPortsTitle:  "Открытые порты не найдены",
	NoOpenPortsSub:    "Ни один из проверенных TCP-портов на этом хосте не принял подключение.",
	UnavailableTitle:  "Локальное сканирование недоступно",
	UnavailableSub:    "Прямое TCP- и ARP-сканирование доступно только в настольном приложении.",

	ScanningProgressFmt: "Сканирование %d / %d…",
	HostCountFmt:        "Хостов: %d",
	PortCountFmt:        "Открытых портов: %d",
	ScanCompleted:       "Сканирование завершено",
	ScanStopped:         "Сканирование остановлено",
	ResolvedIPFmt:       "Целевой IP: %s",

	ErrEmptyTarget:    "Введите IP-адрес, диапазон (192.168.1.1-254) или подсеть CIDR.",
	ErrInvalidTarget:  "Некорректный IP-адрес, диапазон или подсеть CIDR.",
	ErrTooManyHosts:   "Слишком большой диапазон (максимум 4 096 хостов за одно сканирование).",
	ErrEmptyPorts:     "Введите хотя бы один порт или диапазон портов (1–65535).",
	ErrInvalidPorts:   "Некорректный формат портов. Например: 22, 80, 3389, 5900-5905.",
	ErrResolveHostFmt: "Не удалось разрешить имя хоста: %s",
	ErrScanFailedFmt:  "Ошибка сканирования: %s",

	ConnectProtocolFmt: "Подключиться по %s (%s)",
	ScanPortsOfFmt:     "Сканировать порты %s",
	AddHostOfFmt:       "Добавить %s в список хостов",
}
