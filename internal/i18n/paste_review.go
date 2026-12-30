package i18n

// PasteReviewMessages holds the multi-line paste confirmation's texts: the
// dialog that reviews text containing line breaks before it reaches a shell.
type PasteReviewMessages struct {
	Title               string
	CommandTitle        string
	CommandHintFmt      string
	SummaryFmt          string // line count, then character count
	EditorLabel         string
	HintFmt             string // delay between submitted lines in milliseconds
	WaitForPrompt       string
	WaitHint            string
	WaitUnavailable     string
	StopFmt             string // lines sent, then total lines
	StopCommandFmt      string // lines sent, then total lines
	SendInterval        string
	SendIntervalRange   string
	Interval            string
	IntervalDescription string
	TooLargeFmt         string // the full line count
	Whole               string
	Lines               string
	Stale               string
	Stopped             string
}
