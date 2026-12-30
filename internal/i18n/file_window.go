package i18n

type FileWindowMessages struct {
	Title, Save, Reload, Encoding, Auto, Fit, Actual, ZoomIn, ZoomOut                  string
	LineEnding, Indentation, MixedLineEnding                                           string
	Ready, Saved, Dirty, Saving, Loading, ChooseEncoding, EncodingLoss                 string
	EncodingDecode, ReloadOptions, ReopenEncoding, Reopen                              string
	CannotOpen, Unsupported, ControlCharacters, TooLargeFmt, TooManyFmt, ImageTooLarge string
	ConfirmTitle, ConfirmClose, ConfirmReload, SaveClose, Discard, Cancel              string
	Local, Remote, ReadOnly                                                            string
	ReturnToEdit, CompareRetry                                                         string
	SaveOptions, CompareSave, CompareWindowTitle                                       string
	ServerVersion, LocalVersion, DiffLabel, CompareAddedRemoved, CompareCoarse         string
	CompareLimit                                                                       string
	Comparing, CompareUpdating, CompareReady, CompareEqual, CompareConflict            string
	Uploading, SavingChanges                                                           string
	SaveConfirmTitle, SaveConfirmDescription, SaveDirect                               string
	SaveConfirmFinalTitle, SaveConfirmFinalDescription                                 string
	CloseTabFmt, TabsScrollbar                                                         string
	MoveToTab, PopOutWindow                                                            string
	ViewMode, Source, Split, Preview, MarkdownPreview, ScrollMarkdown                  string
	EndpointStale, SaveAs, SavedAsFmt                                                  string
	RemoteChanged, LocalChanged                                                        string
	ConflictRemoteTitle, ConflictRemoteDescriptionFmt                                  string
	ConflictLocalTitle, ConflictLocalDescriptionFmt                                    string
	ConflictKeepLocal, ConflictReloadRemote, ConflictReloadLocal                       string
}
