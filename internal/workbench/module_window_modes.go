package workbench

import (
	"math"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// detachableModule identifies a core workbench module that supports both
// main-window hosting and independent system window presentation.
type detachableModule uint8

const (
	moduleSFTPWorkspace detachableModule = iota
	moduleFilesPanel
	moduleMonitorPanel
	moduleNotesPanel
	moduleAssistantPanel
	moduleDocuments
	moduleProcesses
	moduleContainers
	detachableModuleCount
)

// moduleWindowMode is the user's preferred default host for a module.
type moduleWindowMode uint8

const (
	moduleModeMain moduleWindowMode = iota
	moduleModeWindow
)

var moduleWindowModeChoices = [...]moduleWindowMode{moduleModeMain, moduleModeWindow}

type savedModuleFrame struct {
	X      float32 `json:"x,omitempty"`
	Y      float32 `json:"y,omitempty"`
	Width  float32 `json:"width,omitempty"`
	Height float32 `json:"height,omitempty"`
}

// savedModuleWindows persists each detachable module's default opening mode
// ("main" or "window"; omitted while matching m.defaultMode()) and its last
// floating window rect.
type savedModuleWindows struct {
	SFTPWorkspace  string                      `json:"sftp_workspace,omitempty"`
	FilesPanel     string                      `json:"files_panel,omitempty"`
	MonitorPanel   string                      `json:"monitor_panel,omitempty"`
	NotesPanel     string                      `json:"notes_panel,omitempty"`
	AssistantPanel string                      `json:"assistant_panel,omitempty"`
	Documents      string                      `json:"documents,omitempty"`
	Processes      string                      `json:"processes,omitempty"`
	Containers     string                      `json:"containers,omitempty"`
	Frames         map[string]savedModuleFrame `json:"frames,omitempty"`
	KVMWindow      *savedModuleFrame           `json:"kvm_window,omitempty"`
}

type moduleWindowsState struct {
	modes       [detachableModuleCount]moduleWindowMode
	frames      [detachableModuleCount]gfx.Rect
	hasFrame    [detachableModuleCount]bool
	kvmFrame    gfx.Rect
	hasKVMFrame bool

	// panels holds live detached ContentWindow hosts for global detachable
	// side panels (notes, assistant). detached mirrors whether each global slot
	// has an open window so hot paint checks stay inlineable and allocation-free.
	panels   [sidePanelCount]*detachedPanelWindow
	detached [sidePanelCount]bool

	// sessionPanels holds live per-session detached ContentWindow hosts for
	// session-bound side panels (monitor, files), so each SSH/local session can
	// keep its own independent window without switching when tabs change.
	// hasSessionPanels provides a single-branch fast path for hot paint/layout checks.
	sessionPanels    []*detachedPanelWindow
	hasSessionPanels bool

	// detachedInput is true while a detached panel window is declaring or
	// dispatching an event against its owning State, so main-window modals do
	// not freeze the independent window.
	detachedInput bool

	// detachedOwner is the detached panel window whose declaration or event is
	// running on the UI thread. Deferred page actions capture it so they still
	// run inside that window's context after the paint returns.
	detachedOwner *detachedPanelWindow

	// detachedMainSection and detachedMainSession hold the main window's real
	// activeSection and activeSessionID while withDetachedContext temporarily
	// substitutes a detached session panel's context, so cross-window actions
	// (such as assistant target resolution) still see the persistent target.
	detachedMainSection uint8
	detachedMainSession uint32

	// foreign tracks a detached module window's titlebar chip currently being
	// dragged over this main window.
	foreign     foreignModuleDrag
	foreignDraw func(*ui.DrawContext)

	// dragPreview is the screen-space ghost shown while a side panel header is
	// dragged outside the main window.
	dragPreview        DragPreview
	dragPreviewRefused bool

	dialog moduleWindowsDialogUI
}

func (m detachableModule) key() string {
	switch m {
	case moduleSFTPWorkspace:
		return "sftp_workspace"
	case moduleFilesPanel:
		return "files_panel"
	case moduleMonitorPanel:
		return "monitor_panel"
	case moduleNotesPanel:
		return "notes_panel"
	case moduleAssistantPanel:
		return "assistant_panel"
	case moduleDocuments:
		return "documents"
	case moduleProcesses:
		return "processes"
	case moduleContainers:
		return "containers"
	}
	return ""
}

// defaultMode returns the built-in default opening host for m. Documents,
// Processes, and Containers default to standalone system windows to preserve
// existing UX; all other workbench modules default to the main window.
func (m detachableModule) defaultMode() moduleWindowMode {
	switch m {
	case moduleDocuments, moduleProcesses, moduleContainers:
		return moduleModeWindow
	}
	return moduleModeMain
}

func (m detachableModule) sidePanel() (sidePanel, bool) {
	switch m {
	case moduleFilesPanel:
		return sidePanelFiles, true
	case moduleMonitorPanel:
		return sidePanelMonitor, true
	case moduleNotesPanel:
		return sidePanelNotes, true
	case moduleAssistantPanel:
		return sidePanelAssistant, true
	case moduleProcesses:
		return sidePanelProcesses, true
	case moduleContainers:
		return sidePanelContainers, true
	}
	return 0, false
}

func sidePanelDetachable(panel sidePanel) (detachableModule, bool) {
	switch panel {
	case sidePanelFiles:
		return moduleFilesPanel, true
	case sidePanelMonitor:
		return moduleMonitorPanel, true
	case sidePanelNotes:
		return moduleNotesPanel, true
	case sidePanelAssistant:
		return moduleAssistantPanel, true
	case sidePanelProcesses:
		return moduleProcesses, true
	case sidePanelContainers:
		return moduleContainers, true
	}
	return 0, false
}

func (m detachableModule) icon() uint8 {
	switch m {
	case moduleSFTPWorkspace, moduleFilesPanel:
		return iconFolderOpen
	case moduleMonitorPanel:
		return iconGauge
	case moduleNotesPanel:
		return iconNotebook
	case moduleAssistantPanel:
		return iconBot
	case moduleDocuments:
		return iconFilePen
	case moduleProcesses:
		return iconProcess
	case moduleContainers:
		return iconDocker
	}
	return iconFolderOpen
}

func (m detachableModule) defaultSize() (width, height int) {
	switch m {
	case moduleSFTPWorkspace:
		return 1160, 740
	case moduleFilesPanel:
		return 440, 720
	case moduleMonitorPanel:
		return 460, 740
	case moduleNotesPanel:
		return 520, 740
	case moduleAssistantPanel:
		return 480, 760
	case moduleDocuments:
		return 980, 720
	case moduleProcesses, moduleContainers:
		return 1240, 800
	}
	return 640, 640
}

func (m detachableModule) minSize() (width, height int) {
	switch m {
	case moduleSFTPWorkspace:
		return 640, 420
	case moduleFilesPanel:
		return 300, 380
	case moduleMonitorPanel:
		return 300, 380
	case moduleNotesPanel:
		return 320, 380
	case moduleAssistantPanel:
		return 340, 420
	case moduleDocuments:
		return 560, 420
	case moduleProcesses, moduleContainers:
		return remoteToolsMinWidth, remoteToolsMinHeight
	}
	return 320, 320
}

func (m moduleWindowMode) savedNameFor(mod detachableModule) string {
	if m == mod.defaultMode() {
		return ""
	}
	if m == moduleModeWindow {
		return "window"
	}
	return "main"
}

func moduleWindowModeFromSaved(mod detachableModule, value string) moduleWindowMode {
	switch value {
	case "window":
		return moduleModeWindow
	case "main":
		return moduleModeMain
	}
	return mod.defaultMode()
}

func (state *State) moduleLabel(m detachableModule) string {
	mw := state.messages.ModuleWindows
	switch m {
	case moduleSFTPWorkspace:
		return mw.SFTPWorkspace
	case moduleFilesPanel:
		return mw.FilesPanel
	case moduleMonitorPanel:
		return mw.MonitorPanel
	case moduleNotesPanel:
		return mw.NotesPanel
	case moduleAssistantPanel:
		return mw.AssistantPanel
	case moduleDocuments:
		return mw.Documents
	case moduleProcesses:
		return mw.Processes
	case moduleContainers:
		return mw.Containers
	}
	return ""
}

func (state *State) moduleDescription(m detachableModule) string {
	mw := state.messages.ModuleWindows
	switch m {
	case moduleSFTPWorkspace:
		return mw.SFTPWorkspaceDesc
	case moduleFilesPanel:
		return mw.FilesPanelDesc
	case moduleMonitorPanel:
		return mw.MonitorPanelDesc
	case moduleNotesPanel:
		return mw.NotesPanelDesc
	case moduleAssistantPanel:
		return mw.AssistantPanelDesc
	case moduleDocuments:
		return mw.DocumentsDesc
	case moduleProcesses:
		return mw.ProcessesDesc
	case moduleContainers:
		return mw.ContainersDesc
	}
	return ""
}

func (state *State) moduleWindowModeLabel(mode moduleWindowMode) string {
	if mode == moduleModeWindow {
		return state.messages.ModuleWindows.ModeWindow
	}
	return state.messages.ModuleWindows.ModeMain
}

func (state *State) moduleWindowMode(m detachableModule) moduleWindowMode {
	if m >= detachableModuleCount {
		return moduleModeMain
	}
	return state.moduleWindows.modes[m]
}

// moduleDefaultDetached reports whether m should open in a standalone system
// window by default. When the host cannot open content windows it always falls
// back to main-window hosting.
func (state *State) moduleDefaultDetached(m detachableModule) bool {
	if state == nil || state.options.OpenContentWindow == nil || state.terminalOnly {
		return false
	}
	return state.moduleWindowMode(m) == moduleModeWindow
}

func (state *State) setModuleWindowMode(m detachableModule, mode moduleWindowMode) {
	if m >= detachableModuleCount || state.moduleWindows.modes[m] == mode {
		return
	}
	state.moduleWindows.modes[m] = mode
	state.save()
}

func (saved *savedModuleWindows) field(m detachableModule) *string {
	switch m {
	case moduleSFTPWorkspace:
		return &saved.SFTPWorkspace
	case moduleFilesPanel:
		return &saved.FilesPanel
	case moduleMonitorPanel:
		return &saved.MonitorPanel
	case moduleNotesPanel:
		return &saved.NotesPanel
	case moduleAssistantPanel:
		return &saved.AssistantPanel
	case moduleDocuments:
		return &saved.Documents
	case moduleProcesses:
		return &saved.Processes
	case moduleContainers:
		return &saved.Containers
	}
	return nil
}

func (state *State) initModuleWindows() {
	for m := detachableModule(0); m < detachableModuleCount; m++ {
		state.moduleWindows.modes[m] = m.defaultMode()
	}
}

// modalBlocksPanel reports whether an open main-window modal dialog should
// block panel interaction. Detached panel windows set detachedInput while
// rendering or dispatching events so main-window dialogs never freeze them.
func (state *State) modalBlocksPanel() bool {
	return state != nil && state.modal != modalNone && !state.moduleWindows.detachedInput
}

// after defers fn until after the paint that delivered the event. When the
// declaration runs in a detached panel window, fn runs inside that window's
// detached context, since a page outlives the declaration that scheduled it.
func (state *State) after(fn func()) {
	if fn == nil {
		return
	}
	if w := state.moduleWindows.detachedOwner; w != nil && w.owner == state {
		ui.After(func() {
			if w.closed || w.owner == nil || w.owner.closed {
				return
			}
			w.withDetachedContext(w.panel != sidePanelAssistant, fn)
		})
		return
	}
	ui.After(fn)
}

const (
	moduleFrameMaxSize  = float32(8192)
	moduleFrameMaxCoord = float32(16384)
)

func finiteFloat32(v float32) bool {
	return !math.IsNaN(float64(v)) && !math.IsInf(float64(v), 0)
}

func validateModuleFrame(m detachableModule, frame gfx.Rect) (gfx.Rect, bool) {
	if m >= detachableModuleCount {
		return gfx.Rect{}, false
	}
	if !finiteFloat32(frame.X) || !finiteFloat32(frame.Y) || !finiteFloat32(frame.Width) || !finiteFloat32(frame.Height) {
		return gfx.Rect{}, false
	}
	minW, minH := m.minSize()
	if frame.Width < float32(minW) || frame.Height < float32(minH) ||
		frame.Width > moduleFrameMaxSize || frame.Height > moduleFrameMaxSize {
		return gfx.Rect{}, false
	}
	if frame.X < -moduleFrameMaxCoord || frame.X > moduleFrameMaxCoord ||
		frame.Y < -moduleFrameMaxCoord || frame.Y > moduleFrameMaxCoord {
		return gfx.Rect{}, false
	}
	return frame, true
}

func (state *State) savedModuleWindows() *savedModuleWindows {
	var out savedModuleWindows
	hasAny := false
	for m := detachableModule(0); m < detachableModuleCount; m++ {
		if name := state.moduleWindows.modes[m].savedNameFor(m); name != "" {
			if slot := out.field(m); slot != nil {
				*slot = name
				hasAny = true
			}
		}
		if state.moduleWindows.hasFrame[m] {
			if frame, ok := validateModuleFrame(m, state.moduleWindows.frames[m]); ok {
				if out.Frames == nil {
					out.Frames = make(map[string]savedModuleFrame, detachableModuleCount)
				}
				out.Frames[m.key()] = savedModuleFrame{
					X:      frame.X,
					Y:      frame.Y,
					Width:  frame.Width,
					Height: frame.Height,
				}
				hasAny = true
			}
		}
	}
	if state.moduleWindows.hasKVMFrame {
		if frame, ok := validateKVMWindowFrame(state.moduleWindows.kvmFrame); ok {
			out.KVMWindow = &savedModuleFrame{
				X:      frame.X,
				Y:      frame.Y,
				Width:  frame.Width,
				Height: frame.Height,
			}
			hasAny = true
		}
	}
	if !hasAny {
		return nil
	}
	return &out
}

func (state *State) restoreModuleWindows(saved *savedModuleWindows) {
	state.initModuleWindows()
	state.moduleWindows.frames = [detachableModuleCount]gfx.Rect{}
	state.moduleWindows.hasFrame = [detachableModuleCount]bool{}
	state.moduleWindows.kvmFrame = gfx.Rect{}
	state.moduleWindows.hasKVMFrame = false
	if saved == nil {
		return
	}
	if saved.KVMWindow != nil {
		if frame, valid := validateKVMWindowFrame(gfx.Rect{
			X: saved.KVMWindow.X, Y: saved.KVMWindow.Y,
			Width: saved.KVMWindow.Width, Height: saved.KVMWindow.Height,
		}); valid {
			state.moduleWindows.kvmFrame = frame
			state.moduleWindows.hasKVMFrame = true
		}
	}
	for m := detachableModule(0); m < detachableModuleCount; m++ {
		if slot := saved.field(m); slot != nil {
			state.moduleWindows.modes[m] = moduleWindowModeFromSaved(m, *slot)
		}
		if saved.Frames != nil {
			if f, ok := saved.Frames[m.key()]; ok {
				if frame, valid := validateModuleFrame(m, gfx.Rect{X: f.X, Y: f.Y, Width: f.Width, Height: f.Height}); valid {
					state.moduleWindows.frames[m] = frame
					state.moduleWindows.hasFrame[m] = true
				}
			}
		}
	}
}

func (state *State) rememberModuleWindowFrame(m detachableModule, frame gfx.Rect) {
	if state == nil || state.closed {
		return
	}
	frame, ok := validateModuleFrame(m, frame)
	if !ok {
		return
	}
	if state.moduleWindows.hasFrame[m] && state.moduleWindows.frames[m] == frame {
		return
	}
	state.moduleWindows.frames[m] = frame
	state.moduleWindows.hasFrame[m] = true
	state.scheduleWindowFrameSave()
}

// detachedWindowBounds computes the initial size and optional screen origin for
// opening a detached module window. An explicit drop origin places the window
// centered horizontally under the pointer with its titlebar aligned to Y.
func (state *State) detachedWindowBounds(m detachableModule, drop *gfx.Point) (width, height int, origin *gfx.Point) {
	width, height = m.defaultSize()
	if m < detachableModuleCount && state.moduleWindows.hasFrame[m] {
		if saved, ok := validateModuleFrame(m, state.moduleWindows.frames[m]); ok {
			width, height = int(saved.Width+0.5), int(saved.Height+0.5)
			if drop == nil {
				pt := gfx.Point{X: saved.X, Y: saved.Y}
				// Guard against disconnected-monitor coordinates that would open
				// the window completely off-screen; if far from the main window's
				// virtual desktop neighborhood, let the OS place it near main.
				if state.frame != nil {
					if mainFrame, ok := state.frame(); ok && mainFrame.Width > 0 && mainFrame.Height > 0 {
						const maxSpan = float32(4096)
						if pt.X < mainFrame.X-maxSpan || pt.X > mainFrame.Right()+maxSpan ||
							pt.Y < mainFrame.Y-maxSpan || pt.Y > mainFrame.Bottom()+maxSpan {
							pt = gfx.Point{X: mainFrame.X + 40, Y: mainFrame.Y + 40}
						}
					}
				}
				origin = &pt
			}
		}
	}
	if drop != nil && finiteFloat32(drop.X) && finiteFloat32(drop.Y) {
		pt := gfx.Point{
			X: drop.X - float32(width)/2,
			Y: drop.Y - standaloneTitlebarHeight/2,
		}
		origin = &pt
	}
	return width, height, origin
}

func (state *State) closeDetachedModules() {
	state.closeModuleDragPreview()
	state.closeAllDetachedPanels()
	state.closeDetachedSFTPWorkspace()
}

func (state *State) invalidateDetachedModules() {
	state.invalidateDetachedPanels()
	state.invalidateDetachedSFTPWorkspace()
}

func (state *State) syncDetachedModules() {
	state.syncDetachedPanels()
}
