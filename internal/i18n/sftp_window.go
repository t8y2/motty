package i18n

type SFTPWindowMessages struct {
	LocalPlaces, DirectoryFavorites, CommonFolders, LocalDrives string
	// A favorite keeps the folder a side shows. FavoritePair* keeps the other
	// pane's folder with it, so that opening the favorite moves both panes, and
	// FavoriteSync restores synchronized browsing when such a pair is opened.
	FavoriteAdd, FavoriteEdit, FavoriteRemove, FavoriteLimit string
	// A paired favorite keeps both sides' folders and opens them together: the
	// location profiles the transfer window used to keep as their own records.
	LocationProfiles, FavoriteProfileAdd, FavoriteProfileTitle                                                           string
	FavoritePairLocal, FavoritePairRemote, FavoriteSync                                                                  string
	FavoriteScope, FavoriteSite, FavoriteShared                                                                          string
	FavoriteName, FavoriteLocal, FavoriteRemote                                                                          string
	FavoriteSave, FavoriteChooseLocal, FavoriteInvalid                                                                   string
	FavoriteLocalUnavailableFmt                                                                                          string
	LocalHome, LocalDesktop, LocalDownloads, LocalDocuments, LocalPictures, LocalMusic, LocalVideos                      string
	LocalMovies, LocalApplications                                                                                       string
	BrowseRootLabel                                                                                                      string
	DirectoryTree, ShowDirectoryTree, HideDirectoryTree, DirectoryTreeLoadFailedFmt, DirectoryTreeTruncated              string
	DirectoryTreeNeedsWidth                                                                                              string
	BrowseSync, BrowseHint, BrowseRootsFmt, BrowseOutside, BrowseFailedFmt                                               string
	BrowseCreateTitle, BrowseCreateDescriptionFmt, BrowseCreateConfirm, BrowsePause, BrowseCreateFailedFmt               string
	LocalEditNotFile                                                                                                     string
	ConnectingFmt                                                                                                        string
	Authenticate, AuthenticationHint                                                                                     string
	DropUploadHint, DropDownloadHint, DropCopyHint, DropMoveHint                                                         string
	QueueRejectedFmt                                                                                                     string
	Open, Title, Local, Remote, Path, Name, Size, Modified                                                               string
	Upload, Download, DragHint, DragOutFailed, DropUpload, DropDownload                                                  string
	SelectedFmt, CopyName, CopyPath, CopyCurrentPath, CopyFiles, CutFiles, PasteFiles                                    string
	CalculatingSize, FolderSizeIncompleteFmt, FolderSizePartialFmt                                                       string
	CalculateDirectorySize                                                                                               string
	PropertiesTitle, PropertiesName, PropertiesPath, PropertiesType, PropertiesSize, PropertiesModified                  string
	PropertiesPermissions, PropertiesOwner, PropertiesGroup, PropertiesLinkTarget                                        string
	PropertiesFolder, PropertiesFile, PropertiesSymlink, PropertiesOther, PropertiesUnknown                              string
	PropertiesItems, PropertiesTotalSize, PropertiesItemsFmt                                                             string
	CloseTitle, CloseDescription, CloseTabDescription, CloseTransfers, Disconnected                                      string
	CloseAllAction, CloseTabAction, CloseAllTitle, CloseAllDescriptionFmt, CloseAllActiveDescriptionFmt, CloseAllConfirm string
	CloseWindowTitle, CloseWindowDescriptionFmt                                                                          string
	TabTitle, EmptyTitle, EmptyDescription, SelectHost, OpenLocal, LocalFiles                                            string
	SearchHosts, AllGroups, ConnectedGroup, ConnectedReuse, NoMatchingHosts                                              string
	NewPaneTab, ClosePaneTab, PendingConnectTitle, PendingConnectHint, ConnectNow                                        string
	DuplicatePaneTab, MovePaneTabLeft, MovePaneTabRight, OpenInTerminal, CloseBatchActiveDescriptionFmt                  string
	LockPaneTab, UnlockPaneTab, CloseOtherPaneTabs, ClosePaneTabsToRight                                                 string
	CloseLockedPaneTabTitle, CloseLockedPaneTabDescriptionFmt                                                            string
	CopyToFmt, DirectAvailable, RelayRoute, DropTransferHint, Back                                                       string
	ContainerFiles, ContainerHostFiles, ContainerMenuLoading, ContainerMenuEmpty                                         string
	ContainerMenuFailedFmt, ContainerUnavailable, ContainerSwitchBusy, ContainerUnsupported                              string
	ContainerNoEngine, ContainerPermissionDenied, ContainerSudoUnsupported                                               string
	ContainerTerminalDropUnsupported                                                                                     string
	ContainerItemsFmt                                                                                                    string
	ContainerMenuSearchPlaceholder, ContainerMenuNoMatch                                                                 string
	ContainerTitleFmt, ContainerTransferBadge                                                                            string
	DirSyncButton, DirSyncTitle                                                                                          string
	DirSyncDirectionAToB, DirSyncDirectionBToA                                                                           string
	DirSyncDeleteExtra, DirSyncDirectTransfer, DirSyncDirectFallbackNote                                                 string
	DirSyncExcludeLabel, DirSyncExcludePlaceholder, DirSyncCompare, DirSyncStopCompare                                   string
	DirSyncComparingFmt, DirSyncIdenticalFmt, DirSyncSummaryIdenticalFmt                                                 string
	DirSyncFilterAllFmt, DirSyncFilterNewFmt, DirSyncFilterChangedFmt, DirSyncFilterMissingFmt, DirSyncFilterFailedFmt   string
	DirSyncSelectAll, DirSyncDeselectAll                                                                                 string
	DirSyncBadgeCopy, DirSyncBadgeUpdate, DirSyncBadgeDelete, DirSyncBadgeKept                                           string
	DirSyncStatusDone, DirSyncStatusRunning, DirSyncStatusFailed                                                         string
	DirSyncPlannedSummaryFmt, DirSyncProgressFmt                                                                         string
	DirSyncCompletedFmt, DirSyncCompletedWithErrorsFmt, DirSyncCanceledFmt                                               string
	DirSyncStartBtnFmt, DirSyncRetryFailedFmt, DirSyncCancelSync, DirSyncNoMatchingFilter                                string
	DirSyncIncompleteSourceWarn, DirSyncIncompleteIdenticalWarn, DirSyncStaleWarn                                        string
}
