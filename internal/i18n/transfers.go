package i18n

// TransferCenterMessages describes the window-wide upload and download history.
type TransferCenterMessages struct {
	NoHistory, NoFailures, UnfinishedFmt                                                                                  string
	DownloadResults, DownloadResultFmt, NotQueuedFmt                                                                      string
	ViewFailures, MissingFailuresFmt, HistoryLimitFmt, DownloadBatch                                                      string
	FolderFiles, NotTransferred                                                                                           string
	Skipped, UploadMixedFmt                                                                                               string
	Pending, ConflictTitle, ConflictPromptFmt, ConflictBatchPromptFmt                                                     string
	FolderConflictTitle, FolderMergeFmt, BundleMergeFmt, MergeAndReplace                                                  string
	DestinationChanged, DestinationRemoved, ReplaceChangedFmt, RecreateFmt, Recreate, ReplaceOrRecreate                   string
	Close                                                                                                                 string
	Title, Description, Empty, EmptyFiltered                                                                              string
	EmptyHint, EmptyFilteredHint                                                                                          string
	All, Active, Waiting, Ended, Clear, Remove, CancelAll                                                                 string
	Upload, Download, RemoteCopy, To, From, Queued, Running, Finalizing, Paused, Completed, Failed, Canceled, Interrupted string
	// Mode names the route a server-to-server copy took; Direct marks the one
	// the two servers run between themselves.
	Mode, Direct                                                                             string
	InterruptedHint                                                                          string
	SummaryFmt, Idle, ProgressFmt, FilesFmt, TimeFmt                                         string
	Retry, Replace, Resume, Skip, Conflict                                                   string
	ShowInFolder, ShowInFolderFailed, ShowInFolderMissing                                    string
	Hosts, AllHosts, ScopeFmt, CancelVisible, ClearVisible, RetryFailedFmt, ConflictCountFmt string
	ConfirmBatchFmt, BatchScopeFmt                                                           string
	ReplaceAll, SkipAll                                                                      string
	RunningCountFmt, WaitingCountFmt, PausedCountFmt, PausedNow, RemainingFmt, DurationFmt   string
	PauseAll, ResumeAll, PauseVisible, ResumeVisible                                         string
	Direction, AllDirections, Search, Details, FileName, Size, Speed, Elapsed, Remaining     string
	LocalPath, RemotePath, SourcePath, TargetPath, QueuedAt, StartedAt, FinishedAt, Error    string
	DockTitle, DockRoute, DockStatus, DockTime, DockActions, DockAttention                   string
	DockToggle, DockResize, DockStatusFilter, DockLocal                                      string
}
