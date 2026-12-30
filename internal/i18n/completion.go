package i18n

// CompletionMessages are the texts of command completion: the assembled list,
// its Settings group and the catalog's status.
type CompletionMessages struct {
	Title                 string
	Open                  string
	ModeOff               string
	ModeList              string
	ModeInline            string
	KeysGroup             string
	KeysAccept            string
	KeysAcceptWord        string
	KeysSelect            string
	KeysCycle             string
	KeysCycleDescription  string
	KeysInsert            string
	KeysInsertDescription string
	KeysClose             string
	KeysShell             string
	KeysShellDescription  string
	// The accept-suggestion badge, its setting and its menu.
	AcceptHintAction    string
	AcceptHintBadge     string
	AcceptHintRow       string
	TabCycleRow         string
	TabCycleDescription string
	AcceptHintCustom    string
	AcceptHintTurnOff   string
	Group               string
	// PrefixRow names the shared-prefix row of the history matches.
	PrefixRow         string
	RemoveHistoryHost string
	RemoveHistoryAll  string
	// Loading is the one row of a list whose directory is still being read.
	Loading string
	// The relative age of a history match, as its row shows it. TimeJustNow
	// covers a match used less than a minute ago.
	TimeJustNow    string
	TimeMinutesFmt string
	TimeHoursFmt   string
	TimeDaysFmt    string
	TimeMonthsFmt  string
	TimeYearsFmt   string
}
