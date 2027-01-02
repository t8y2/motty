package i18n

type SlurmMessages struct {
	JobName                                                           string
	RunCommand, RunHint                                               string
	ResourceGroup                                                     string
	Filter                                                            string
	GPUModel                                                          string
	Usage, Devices, Processes, SwitchTerminal, NewTerminal            string
	Collector, Shell                                                  string
	Ports, BadPorts, PortsBusy, ListenerFailed, RouteFailed           string
	Curves                                                            string
	Mode, Python, Inherit, BadPython, Failure, StepActive             string
	Modes, Descriptions                                               [4]string
	GPUTimeout, GPUChannel, GPUMapping, GPUExited, GPUQueue, GPULimit string
	SessionLimit                                                      string

	MainMemory, GPUUsage, ProcessVRAM, MatchNodes, NodeMatches, NoNodes string
	CardUtil, CardMemory                                                string
	SFTPSubmit, Expand, Collapse                                        string
	RequestGPU, Allocate, AllocationHint                                string
	Terminal, TerminalHint                                              string
	Auto, MemGiB, Cache, InvalidResources                               string
	Cores, Total, Anon, GPUSM, VRAM                                     string
	Finished, Exit                                                      string
	Nodes                                                               string
	Jobs                                                                string
	Monitor                                                             string
	Mine                                                                string
	Everyone                                                            string
	All                                                                 string
	Running                                                             string
	Pending                                                             string
	Node                                                                string
	Name                                                                string
	User                                                                string
	State                                                               string
	Partition                                                           string
	Partitions                                                          string
	States                                                              string
	Elapsed                                                             string
	Limit                                                               string
	Queued                                                              string
	Reason                                                              string
	Idle                                                                string
	Mixed                                                               string
	Allocated                                                           string
	Memory                                                              string
	Load                                                                string
	SearchJobs                                                          string
	SearchNodes                                                         string
	Submit                                                              string
	Script                                                              string
	Directory                                                           string
	Submitted                                                           string
	Watch                                                               string
	Add                                                                 string
	Remove                                                              string
	Cancel                                                              string
	Confirm                                                             string
	Consequence                                                         string
	Cancelled                                                           string
	Back                                                                string
	Selected                                                            string
	Empty                                                               string
	NoWatch                                                             string
	Missing                                                             string
	NoStats                                                             string
	ExternOnly                                                          string
	Changed                                                             string
	InvalidPath                                                         string
	Unknown                                                             string
	Efficiency                                                          string
	Peak                                                                string
	Gone                                                                string

	Last      string
	Max       string
	Stale     string
	Priority  string
	Resources string
}

var slurmCatalog = map[Language]*SlurmMessages{
	English: {
		GPUTimeout: "timed out",
		Usage:      "Usage", Devices: "GPU devices", Processes: "GPU processes", SwitchTerminal: "Switch to terminal", NewTerminal: "New terminal",
		GPUModel:       "GPU model",
		Filter:         "Filters",
		ResourceGroup:  "Resources",
		JobName:        "Job name",
		Curves:         "Charts",
		Ports:          "Port range",
		BadPorts:       "Use 1024–65535, e.g. 30000-40000.",
		PortsBusy:      "no free port",
		ListenerFailed: "check Python 3 and listener address",
		RouteFailed:    "TCP connection failed",
		GPUChannel:     "SSH stream unavailable",
		GPUMapping:     "GPU allocation mismatch",
		GPUExited:      "srun or sampler exited",
		GPUQueue:       "cannot verify allocation",
		GPULimit:       "over four nodes",
		SessionLimit:   "SSH monitoring session limit reached",
		Mode:           "Slurm collection mode",

		Collector:  "Collector",
		Shell:      "Shell script",
		Python:     "Python 3 path",
		Inherit:    "Use global setting",
		BadPython:  "Enter an absolute executable path or leave blank for automatic detection.",
		Failure:    "Incomplete samples for jobs %s.",
		StepActive: "%d steps",
		Modes:      [4]string{"Direct collection", "TCP forwarding", "srun pipe", "Hybrid"},
		Descriptions: [4]string{
			"Read Slurm accounting and counters on the current node.",
			"Start a Python 3 listener in each job with srun. Requires TCP access.",
			"Read samples through an srun pipe in each job, sharing its resources.",
			"Read directly first. Use srun for missing data, sharing job resources.",
		},

		ProcessVRAM: "Process VRAM",
		MainMemory:  "Memory", GPUUsage: "GPU usage", MatchNodes: "Match ", NodeMatches: "%d matches, one node requested", NoNodes: "No matching nodes in this partition.",
		CardUtil: "GPU (average)", CardMemory: "Device VRAM",
		SFTPSubmit: "Submit to Slurm",
		Expand:     "Expand arrays",
		Collapse:   "Collapse arrays",
		RequestGPU: "Req. %d",
		RunCommand: "Run command", RunHint: "Runs in the original SSH terminal using the job’s resources.",
		Allocate:       "Request node",
		AllocationHint: "Runs in the current SSH terminal. Exit the salloc shell to release resources.",
		Terminal:       "Job terminal",
		TerminalHint:   "Enter the job with srun in the original SSH terminal.",
		Auto:           "Automatic",
		MemGiB:         "Memory (GiB)",
		Cache:          "File cache",

		InvalidResources: "Check the partition, resource counts and time limit.",
		Cores:            "CPU cores",
		Total:            "Memory incl. cache",
		Anon:             "Anonymous RAM",
		GPUSM:            "GPU SM (max PID)",
		VRAM:             "VRAM",
		Finished:         "Finished (24h)", Exit: "Exit code",
		Nodes:       "Nodes",
		Jobs:        "Jobs",
		Monitor:     "Monitor",
		Mine:        "My jobs",
		Everyone:    "All users",
		All:         "All",
		Running:     "Running",
		Pending:     "Pending",
		Node:        "Node",
		Name:        "Name",
		User:        "User",
		State:       "State",
		Partition:   "Partition",
		Partitions:  "All partitions",
		States:      "All states",
		Elapsed:     "Elapsed",
		Limit:       "Time limit",
		Queued:      "Submitted",
		Reason:      "Reason",
		Idle:        "Idle",
		Mixed:       "Mixed",
		Allocated:   "Allocated",
		Memory:      "Memory (GiB)",
		Load:        "CPU load",
		SearchJobs:  "Find jobs",
		SearchNodes: "Find nodes",
		Submit:      "Submit",
		Script:      "Remote script",
		Directory:   "Working directory",
		Submitted:   "Submitted job %s",
		Watch:       "Monitor jobs",
		Add:         "Add jobs",
		Remove:      "Stop monitoring",
		Cancel:      "Cancel jobs",
		Confirm:     "Cancel %d jobs?",
		Consequence: "Running tasks will stop. Pending jobs will leave the queue.",
		Cancelled:   "Cancellation requested",
		Back:        "Back",
		Selected:    "Selected %d",
		Empty:       "No results",
		NoWatch:     "No monitored jobs",
		Missing:     "Slurm command unavailable",
		NoStats:     "Resource statistics unavailable",
		ExternOnly:  "Only the extern step is active",
		Changed:     "Jobs changed. Refresh and select again.",
		InvalidPath: "Enter an absolute remote path",
		Unknown:     "Result unconfirmed. Check the queue before retrying.",
		Efficiency:  "CPU usage",
		Peak:        "Peak RSS per task",
		Gone:        "Left queue",

		Last:      "Last %d min",
		Max:       "Monitor up to 64 jobs",
		Stale:     "Last updated",
		Priority:  "Priority",
		Resources: "Resources",
	},
	Chinese: {
		GPUTimeout: "采集超时",
		Usage:      "实时用量", Devices: "GPU 设备", Processes: "GPU 进程", SwitchTerminal: "切换到终端", NewTerminal: "新建终端",
		GPUModel:       "GPU 型号",
		Filter:         "筛选",
		ResourceGroup:  "资源配置",
		JobName:        "作业名",
		Curves:         "曲线",
		Ports:          "端口范围",
		BadPorts:       "请输入 1024 至 65535 内的范围，如 30000-40000。",
		PortsBusy:      "无可用端口",
		ListenerFailed: "请检查 Python 3 和监听地址",
		RouteFailed:    "TCP 连接失败",
		GPUChannel:     "SSH 连接不支持采集通道",
		GPUMapping:     "无法匹配分配的显卡",
		GPUExited:      "srun 或采集进程已退出",
		GPUQueue:       "无法核验作业资源",
		GPULimit:       "超过 4 个节点",
		SessionLimit:   "SSH 监控会话已达上限",
		Mode:           "Slurm 采集模式",

		Collector:  "采集脚本",
		Shell:      "Shell 脚本",
		Python:     "Python 3 路径",
		Inherit:    "跟随全局设置",
		BadPython:  "请填写可执行文件的绝对路径，留空自动检测。",
		Failure:    "采集不完整，作业 %s。",
		StepActive: "%d 个采集步骤",
		Modes:      [4]string{"直接采集", "TCP 转发", "srun 管道", "混合模式"},
		Descriptions: [4]string{
			"读取 Slurm 统计和当前节点数据。",
			"通过 srun 在作业内启动监听，需要 Python 3 和可达的 TCP 端口。",
			"在作业内通过 srun 管道采集，共享作业资源。",
			"优先直读，缺失时用 srun 补采并共享作业资源。",
		},

		ProcessVRAM: "进程显存",
		MainMemory:  "内存", GPUUsage: "GPU 利用率", MatchNodes: "匹配 ", NodeMatches: "从 %d 个节点中申请一个", NoNodes: "当前分区没有匹配的节点。",
		CardUtil: "整卡利用率（平均）", CardMemory: "整卡显存",
		SFTPSubmit: "提交到 Slurm",
		Expand:     "展开数组",
		Collapse:   "收起数组",
		RequestGPU: "申请 %d",
		RunCommand: "运行命令", RunHint: "在原 SSH 终端中使用该作业的资源执行命令。",
		Allocate:       "申请节点",
		AllocationHint: "在当前 SSH 终端申请，退出 salloc 会话后释放资源。",
		Terminal:       "作业终端",
		TerminalHint:   "在原 SSH 终端中通过 srun 进入作业。",
		Auto:           "自动",
		MemGiB:         "内存 (GiB)",
		Cache:          "文件缓存",

		InvalidResources: "请检查分区、资源数量和时限。",
		Cores:            "CPU 核数",
		Total:            "内存（含缓存）",
		Anon:             "匿名内存",
		GPUSM:            "GPU SM（进程最高）",
		VRAM:             "显存",
		Finished:         "已结束 (24h)", Exit: "退出码",
		Nodes:       "节点",
		Jobs:        "作业",
		Monitor:     "监控",
		Mine:        "我的作业",
		Everyone:    "全部用户",
		All:         "全部",
		Running:     "运行中",
		Pending:     "排队中",
		Node:        "节点",
		Name:        "名称",
		User:        "用户",
		State:       "状态",
		Partition:   "分区",
		Partitions:  "全部分区",
		States:      "全部状态",
		Elapsed:     "运行时间",
		Limit:       "时间限制",
		Queued:      "提交时间",
		Reason:      "原因",
		Idle:        "空闲",
		Mixed:       "部分分配",
		Allocated:   "已分配",
		Memory:      "内存 (GiB)",
		Load:        "CPU 负载",
		SearchJobs:  "搜索作业",
		SearchNodes: "搜索节点",
		Submit:      "提交作业",
		Script:      "远程脚本",
		Directory:   "工作目录",
		Submitted:   "已提交作业 %s",
		Watch:       "加入监控",
		Add:         "添加作业",
		Remove:      "移出监控",
		Cancel:      "取消作业",
		Confirm:     "取消 %d 个作业？",
		Consequence: "运行中的任务将终止，排队中的作业将移出队列。",
		Cancelled:   "已请求取消",
		Back:        "返回",
		Selected:    "已选 %d 项",
		Empty:       "暂无结果",
		NoWatch:     "暂无监控作业",
		Missing:     "Slurm 命令不可用",
		NoStats:     "资源统计不可用",
		ExternOnly:  "仅 extern 步骤运行中",
		Changed:     "作业已变化，请刷新后重新选择。",
		InvalidPath: "请输入远程绝对路径",
		Unknown:     "结果未确认，请先核对队列。",
		Efficiency:  "CPU 利用率",
		Peak:        "单任务峰值内存",
		Gone:        "已离队",

		Last:      "最近 %d 分钟",
		Max:       "最多监控 64 个作业",
		Stale:     "上次更新",
		Priority:  "优先级",
		Resources: "资源不足",
	},
	TraditionalChinese: {
		GPUTimeout: "採集逾時",
		Usage:      "即時用量", Devices: "GPU 裝置", Processes: "GPU 程序", SwitchTerminal: "切換到終端機", NewTerminal: "新增終端機",
		GPUModel:       "GPU 型號",
		Filter:         "篩選",
		ResourceGroup:  "資源配置",
		JobName:        "作業名稱",
		Curves:         "曲線",
		Ports:          "連接埠範圍",
		BadPorts:       "請輸入 1024 至 65535 內的範圍，如 30000-40000。",
		PortsBusy:      "無可用連接埠",
		ListenerFailed: "請檢查 Python 3 和監聽位址",
		RouteFailed:    "TCP 連線失敗",
		GPUChannel:     "SSH 連線不支援採集通道",
		GPUMapping:     "無法比對分配的顯示卡",
		GPUExited:      "srun 或採集程序已結束",
		GPUQueue:       "無法核驗作業資源",
		GPULimit:       "超過 4 個節點",
		SessionLimit:   "SSH 監控工作階段已達上限",
		Mode:           "Slurm 採集模式",

		Collector:  "採集指令碼",
		Shell:      "Shell 指令碼",
		Python:     "Python 3 路徑",
		Inherit:    "跟隨全域設定",
		BadPython:  "請填寫可執行檔絕對路徑，留空自動偵測。",
		Failure:    "採集不完整，作業 %s。",
		StepActive: "%d 個採集步驟",
		Modes:      [4]string{"直接採集", "TCP 轉發", "srun 管道", "混合模式"},
		Descriptions: [4]string{
			"讀取 Slurm 統計和目前節點資料。",
			"透過 srun 在作業內啟動監聽，需要 Python 3 和可連線的 TCP 連接埠。",
			"在作業內透過 srun 管道採集，共用作業資源。",
			"優先直接讀取，缺少資料時以 srun 補採並共用作業資源。",
		},

		ProcessVRAM: "行程顯示記憶體",
		MainMemory:  "記憶體", GPUUsage: "GPU 使用率", MatchNodes: "比對 ", NodeMatches: "從 %d 個節點中申請一個", NoNodes: "目前分割區沒有符合的節點。",
		CardUtil: "整卡使用率（平均）", CardMemory: "整卡顯示記憶體",
		SFTPSubmit: "提交到 Slurm",
		Expand:     "展開陣列",
		Collapse:   "收合陣列",
		RequestGPU: "申請 %d",
		RunCommand: "執行命令", RunHint: "在原 SSH 終端機使用此作業的資源執行命令。",
		Allocate:       "申請節點",
		AllocationHint: "在目前的 SSH 終端機申請，離開 salloc 工作階段後釋放資源。",
		Terminal:       "作業終端",
		TerminalHint:   "在原 SSH 終端機中透過 srun 進入作業。",
		Auto:           "自動",
		MemGiB:         "記憶體 (GiB)",
		Cache:          "檔案快取",

		InvalidResources: "請檢查分割區、資源數量和時限。",
		Cores:            "CPU 核心數",
		Total:            "記憶體（含快取）",
		Anon:             "匿名記憶體",
		GPUSM:            "GPU SM（行程最高）",
		VRAM:             "顯示記憶體",
		Finished:         "已結束 (24h)", Exit: "結束代碼",
		Nodes:       "節點",
		Jobs:        "作業",
		Monitor:     "監控",
		Mine:        "我的作業",
		Everyone:    "所有使用者",
		All:         "全部",
		Running:     "執行中",
		Pending:     "排隊中",
		Node:        "節點",
		Name:        "名稱",
		User:        "使用者",
		State:       "狀態",
		Partition:   "分割區",
		Partitions:  "所有分割區",
		States:      "所有狀態",
		Elapsed:     "執行時間",
		Limit:       "時間限制",
		Queued:      "提交時間",
		Reason:      "原因",
		Idle:        "閒置",
		Mixed:       "部分分配",
		Allocated:   "已分配",
		Memory:      "記憶體 (GiB)",
		Load:        "CPU 負載",
		SearchJobs:  "搜尋作業",
		SearchNodes: "搜尋節點",
		Submit:      "提交作業",
		Script:      "遠端指令碼",
		Directory:   "工作目錄",
		Submitted:   "已提交作業 %s",
		Watch:       "加入監控",
		Add:         "新增作業",
		Remove:      "移出監控",
		Cancel:      "取消作業",
		Confirm:     "取消 %d 個作業？",
		Consequence: "執行中的任務將終止，排隊中的作業將移出佇列。",
		Cancelled:   "已要求取消",
		Back:        "返回",
		Selected:    "已選 %d 項",
		Empty:       "沒有結果",
		NoWatch:     "尚無監控作業",
		Missing:     "Slurm 指令無法使用",
		NoStats:     "資源統計無法使用",
		ExternOnly:  "僅 extern 步驟執行中",
		Changed:     "作業已變更，請重新整理後再選取。",
		InvalidPath: "請輸入遠端絕對路徑",
		Unknown:     "結果未確認，請先核對佇列。",
		Efficiency:  "CPU 使用率",
		Peak:        "單一任務峰值記憶體",
		Gone:        "已離開佇列",

		Last:      "最近 %d 分鐘",
		Max:       "最多監控 64 個作業",
		Stale:     "上次更新",
		Priority:  "優先順序",
		Resources: "資源不足",
	},
	Russian: {
		GPUTimeout: "тайм-аут",
		Usage:      "Использование", Devices: "Устройства GPU", Processes: "Процессы GPU", SwitchTerminal: "Перейти в терминал", NewTerminal: "Новый терминал",
		GPUModel:       "Модель GPU",
		Filter:         "Фильтры",
		ResourceGroup:  "Ресурсы",
		JobName:        "Имя задачи",
		Curves:         "Графики",
		Ports:          "Диапазон портов",
		BadPorts:       "Диапазон от 1024 до 65535, например 30000-40000.",
		PortsBusy:      "нет свободных портов",
		ListenerFailed: "проверьте Python 3 и адрес службы",
		RouteFailed:    "ошибка подключения TCP",
		GPUChannel:     "канал SSH недоступен",
		GPUMapping:     "несовпадение GPU",
		GPUExited:      "завершился srun или сборщик",
		GPUQueue:       "ресурсы не подтверждены",
		GPULimit:       "более 4 узлов",
		SessionLimit:   "достигнут лимит сеансов мониторинга SSH",
		Mode:           "Режим сбора Slurm",

		Collector:  "Скрипт сбора",
		Shell:      "Скрипт Shell",
		Python:     "Путь к Python 3",
		Inherit:    "Общая настройка",
		BadPython:  "Укажите абсолютный путь или оставьте поле пустым.",
		Failure:    "Неполные данные задач %s.",
		StepActive: "Шагов %d",
		Modes:      [4]string{"Прямой сбор", "TCP-переадресация", "Канал srun", "Смешанный"},
		Descriptions: [4]string{
			"Статистика Slurm и показатели текущего узла.",
			"Служба Python 3 запускается через srun в задаче. Нужен доступ по TCP.",
			"Сбор через канал srun с использованием ресурсов задачи.",
			"Для недостающих данных srun использует ресурсы задачи.",
		},

		ProcessVRAM: "Видеопамять процессов",
		MainMemory:  "Память", GPUUsage: "Загрузка GPU", MatchNodes: "Найти ", NodeMatches: "Один узел из %d", NoNodes: "В этом разделе нет подходящих узлов.",
		CardUtil: "GPU (среднее)", CardMemory: "Видеопамять GPU",
		SFTPSubmit: "Отправить в Slurm",
		Expand:     "Развернуть массивы",
		Collapse:   "Свернуть массивы",
		RequestGPU: "Запр. %d",
		RunCommand: "Выполнить команду", RunHint: "Запуск в исходном терминале SSH с ресурсами этой задачи.",
		Allocate:       "Запросить узел",
		AllocationHint: "Запуск в текущем терминале SSH. Выход из оболочки salloc освобождает ресурсы.",
		Terminal:       "Терминал задачи",
		TerminalHint:   "Войти в задачу через srun в исходном терминале SSH.",
		Auto:           "Автоматически",
		MemGiB:         "Память (ГиБ)",
		Cache:          "Файловый кэш",

		InvalidResources: "Проверьте раздел, ресурсы и время.",
		Cores:            "Ядра CPU",
		Total:            "Память с кешем",
		Anon:             "Анонимная память",
		GPUSM:            "SM GPU (макс. PID)",
		VRAM:             "Видеопамять",
		Finished:         "Завершены (24 ч)", Exit: "Код выхода",
		Nodes:       "Узлы",
		Jobs:        "Задания",
		Monitor:     "Мониторинг",
		Mine:        "Мои задания",
		Everyone:    "Все пользователи",
		All:         "Все",
		Running:     "Выполняются",
		Pending:     "В очереди",
		Node:        "Узел",
		Name:        "Имя",
		User:        "Пользователь",
		State:       "Состояние",
		Partition:   "Раздел",
		Partitions:  "Все разделы",
		States:      "Все состояния",
		Elapsed:     "Время",
		Limit:       "Лимит",
		Queued:      "Отправлено",
		Reason:      "Причина",
		Idle:        "Свободно",
		Mixed:       "Частично занят",
		Allocated:   "Занято",
		Memory:      "Память (ГиБ)",
		Load:        "Нагрузка CPU",
		SearchJobs:  "Найти задание",
		SearchNodes: "Найти узел",
		Submit:      "Отправить",
		Script:      "Скрипт на сервере",
		Directory:   "Рабочая папка",
		Submitted:   "Задание %s отправлено",
		Watch:       "Наблюдать",
		Add:         "Добавить",
		Remove:      "Прекратить наблюдение",
		Cancel:      "Отменить задания",
		Confirm:     "Отменить задания (%d)?",
		Consequence: "Запущенные задачи остановятся, ожидающие покинут очередь.",
		Cancelled:   "Запрошена отмена",
		Back:        "Назад",
		Selected:    "Выбрано %d",
		Empty:       "Нет результатов",
		NoWatch:     "Нет отслеживаемых заданий",
		Missing:     "Команда Slurm недоступна",
		NoStats:     "Статистика недоступна",
		ExternOnly:  "Активен только шаг extern",
		Changed:     "Задания изменились. Обновите и выберите снова.",
		InvalidPath: "Укажите абсолютный путь",
		Unknown:     "Результат неизвестен. Проверьте очередь.",
		Efficiency:  "Загрузка CPU",
		Peak:        "Пик RSS задачи",
		Gone:        "Вне очереди",

		Last:      "За %d мин",
		Max:       "До 64 заданий",
		Stale:     "Обновлено",
		Priority:  "Приоритет",
		Resources: "Ресурсы",
	},
}

func Slurm(language Language) *SlurmMessages {
	if m := slurmCatalog[language]; m != nil {
		return m
	}
	return slurmCatalog[English]
}
