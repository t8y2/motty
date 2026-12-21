package workbench

// MinimumWindowWidth and MinimumWindowHeight keep the workbench's navigation,
// titlebar controls and main content usable, in logical (DPI-independent) pixels.
// At the minimum height the sidebar keeps its logo and Settings in view and
// scrolls its page rows when they do not all fit; Viva reduces a minimum only
// when the display's available work area is smaller.
const (
	MinimumWindowWidth  = 720
	MinimumWindowHeight = 465

	remoteToolsMinWidth  = 960
	remoteToolsMinHeight = 600
	sftpWindowMinWidth   = 900
	sftpWindowMinHeight  = 560
	fileWindowMinWidth   = 640
	fileWindowMinHeight  = 420
)
