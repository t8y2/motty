package i18n

// ProgramStatusMessages are the labels of the terminal's OSC 7501 program
// status records, shown in a tab's hover hint.
type ProgramStatusMessages struct {
	Idle       string
	Working    string
	Done       string
	Blocked    string
	Error      string
	Permission string
	Question   string
	Auth       string
}

var englishProgramStatus = ProgramStatusMessages{
	Idle: "Idle", Working: "Working", Done: "Done", Blocked: "Blocked", Error: "Error",
	Permission: "permission", Question: "question", Auth: "authentication",
}

var chineseProgramStatus = ProgramStatusMessages{
	Idle: "空闲", Working: "工作中", Done: "已完成", Blocked: "已阻塞", Error: "出错",
	Permission: "权限确认", Question: "等待回答", Auth: "身份验证",
}

var traditionalProgramStatus = ProgramStatusMessages{
	Idle: "閒置", Working: "工作中", Done: "已完成", Blocked: "已阻塞", Error: "出錯",
	Permission: "權限確認", Question: "等待回答", Auth: "身分驗證",
}
