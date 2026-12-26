package i18n

// PasteFilesMessages holds the texts for pasting files copied in a file manager
// into a terminal: the settings row, the choice dialog and read-error notices.
type PasteFilesMessages struct {
	SettingRow         string
	SettingDescription string
	ModeAsk            string
	ModePath           string
	ModeBase64         string
	ModeText           string
	Title              string
	PromptFmt          string // file base name
	Remember           string
	PastePath          string
	PasteBase64        string
	PasteText          string
	TooLargeFmt        string // human-readable size limit
	NotText            string
	ReadFailedFmt      string // error
	Empty              string
	PathLocalOnly      string
	UnsafePath         string
}
