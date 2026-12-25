package workbench

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	"github.com/vivaui/viva/ui"
	"github.com/vivaui/viva/ui/desktop"
)

// A tool window reuses the remote-tools and form presenters in an isolated
// presentation state. It never starts a second workbench, config store or SSH
// connection; only the source workbench owns the borrowed session.
type remoteToolsWindow struct {
	owner      *State
	group      *Group
	connection Connection
	mode       remoteToolsMode
	session    Session // a stable presenter identity, independent of moved tab IDs
	ui         State
	window     *app.ContentWindow
	// invalidate asks the window for a frame: window.Invalidate, replaced in
	// tests, where a window has no loop to wake.
	invalidate func()
	ctx        context.Context
	cancel     context.CancelFunc
	closed     bool

	// The window's page and the stable callbacks it declares. The callbacks are
	// made once, not in each paint.
	page *ui.Page
	root string

	refreshHandlers ui.Handlers
	autoHandlers    ui.Handlers
	refreshDraw     func(*ui.DrawContext)
	autoDraw        func(*ui.DrawContext)
	footerFlow      remoteToolsButtonFlow
}

func (state *State) openRemoteToolsWindowTab(session *Session, tab remoteTab, switchTab bool) {
	mode := remoteModeForTab(tab)
	owners := []*State{state}
	if group := state.options.Group; group != nil {
		group.mu.Lock()
		owners = append(owners, group.members...)
		group.mu.Unlock()
	}
	for _, owner := range owners {
		for _, window := range owner.remoteWindows {
			if !window.closed && window.connection == session.conn && window.mode == mode {
				window.bind(state, session)
				if switchTab && mode == remoteModeContainers {
					window.ui.remote.tab = tab
				}
				window.ui.remote.selected = ""
				clear(window.ui.remote.checkedKeys)
				window.ui.remote.rows = nil
				window.ui.remote.resetScroll = true
				window.ui.remote.collectedAt = time.Time{}
				window.ui.remote.stale = false
				window.window.Show()
				// The window is a snapshot of a remote host, and a container or
				// process may have changed since it was read. Bringing the tools
				// back is a deliberate "show me now", so read the tab again rather
				// than replaying rows that may no longer exist.
				window.ui.refreshRemoteTools()
				return
			}
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	w := &remoteToolsWindow{owner: state, group: state.options.Group, connection: session.conn, mode: mode, ctx: ctx, cancel: cancel}
	w.session.ID = session.ID
	w.bind(state, session)
	w.ui.language, w.ui.messages = state.language, state.messages
	w.ui.appearance, w.ui.pal, w.ui.theme = state.appearance, state.pal, state.theme
	w.ui.modal, w.ui.activeSessionID, w.ui.remoteWindow = modalRemoteTools, session.ID, w
	w.ui.remote = remoteToolsView{
		session: session.ID, title: session.Title, mode: mode, tab: tab, sort: state.remote.sort, serial: 1,
		columnWidths:    &w.owner.remoteColumnWidths,
		shellCustomLast: state.remote.shellCustomLast,
	}
	window, err := state.options.OpenContentWindow(w.config(), nil)
	if err != nil {
		w.dispose()
		state.fileNotices.show(w.windowTitle(), err.Error(), components.ToastError)
		return
	}
	w.window, w.invalidate = window, window.Invalidate
	if w.closed || window.Closed() {
		w.close()
		return
	}
	state.remoteWindows = append(state.remoteWindows, w)
	w.ui.refreshRemoteTools()
	w.ui.prefetchRemoteToolsTabs()
}

func (w *remoteToolsWindow) windowTitle() string {
	m := w.ui.messages.Tools
	if w.mode == remoteModeProcesses {
		return m.RemoteProcessesTitle
	}
	return m.RemoteContainersTitle
}

// config is the window's app.Config: the page's own routing, over the window's
// real handlers for text selection, scrolling and the source's shortcuts.
func (w *remoteToolsWindow) config() app.Config {
	base := app.Config{
		Title: w.windowTitle() + " · " + w.session.Title + " · " + w.session.Address,
		Icon:  w.owner.WindowIcon(), Width: 1240, Height: 800, Tree: &tree,
		WindowMode: app.WindowCustomTitlebar, TitlebarHeight: standaloneTitlebarHeight,
		WindowControls: w.ui.WindowControlsStyle,
		MinWidth:       remoteToolsMinWidth, MinHeight: remoteToolsMinHeight,
		ClearColor: app.Color{Red: float64(w.ui.pal.workspace.Red), Green: float64(w.ui.pal.workspace.Green), Blue: float64(w.ui.pal.workspace.Blue), Alpha: 1},
		Paint:      w.paint, OnKey: w.key, OnPointer: w.pointer, OnClosed: w.dispose,
		OnShortcut: w.shortcut, TextInput: w.textInput,
		OnMinimize: func(minimized bool) {
			if minimized || w.closed || w.ui.remote.loading {
				return
			}
			// A restored window is looked at again, like a reopened one. Its
			// rows describe the host when they were read, not now.
			w.ui.refreshRemoteTools()
		},
	}
	base.WindowBorderColor = func() app.Color {
		return app.Color{Red: float64(w.ui.pal.workspace.Red), Green: float64(w.ui.pal.workspace.Green), Blue: float64(w.ui.pal.workspace.Blue), Alpha: 1}
	}
	config := desktop.Configure(w.windowPage(), base)
	// The page's Config paints the page; the window's paint keeps the presenters
	// in step with its owner before the page is declared.
	config.Paint = w.paint
	// The window routes the wheel: its own surfaces first, then the page's. The
	// page must not have this handler as its fallback, or a wheel no area under
	// the pointer uses would come back here from Page.Wheel forever.
	config.OnScroll = w.scroll
	return config
}

func (w *remoteToolsWindow) bind(owner *State, source *Session) {
	if w.owner != owner {
		w.owner.remoteWindows = slices.DeleteFunc(w.owner.remoteWindows, func(other *remoteToolsWindow) bool { return other == w })
		owner.remoteWindows = append(owner.remoteWindows, w)
		w.owner = owner
	}
	w.session.HostID, w.session.host = source.HostID, source.host
	w.session.Title, w.session.Address = source.Title, source.Address
	w.session.conn, w.session.term, w.session.phase = w.connection, source.term, source.phase
	w.session.dialedProtocol = source.dialedProtocol
	w.session.serverVersion = source.serverVersion
	w.session.sudoCommands, w.session.sudoPassword = source.sudoCommands, source.sudoPassword
	// The widths belong to the workbench presenting the session, so a window
	// that moves to another workbench follows that workbench's sizes.
	w.ui.remote.columnWidths = &owner.remoteColumnWidths
}

// Locate the captured connection, including after its tab moves to another
// workbench window. The currently selected tab is never used as a substitute.
func (w *remoteToolsWindow) source() (*State, *Session, bool) {
	find := func(owner *State) (*Session, bool) {
		if owner.closed {
			return nil, false
		}
		for i := range owner.sessions {
			if owner.sessions[i].conn == w.connection {
				return &owner.sessions[i], true
			}
		}
		return nil, false
	}
	if session, ok := find(w.owner); ok {
		w.bind(w.owner, session)
		return w.owner, session, true
	}
	if w.group != nil {
		w.group.mu.Lock()
		members := append([]*State(nil), w.group.members...)
		w.group.mu.Unlock()
		for _, owner := range members {
			if session, ok := find(owner); ok {
				w.bind(owner, session)
				return owner, session, true
			}
		}
	}
	return nil, nil, false
}

func (w *remoteToolsWindow) dispose() {
	if w.closed {
		return
	}
	w.closed, w.ui.closed = true, true
	w.ui.sudoSFTP = sudoSFTPDialog{}
	w.ui.modal = modalNone
	w.ui.remote.auto.enabled, w.ui.remote.auto.open = false, false
	w.ui.remote.serial++
	w.ui.cancelRemoteProcessCommand()
	w.ui.cancelRemoteProcessEnvironment()
	w.ui.cancelRemoteContainerEnvironment()
	w.ui.cancelRemoteContainerInspect()
	w.ui.cancelRemoteContainerProcesses()
	w.ui.closeRemoteDiskUsage()
	w.ui.closeRemoteComposeConfig()
	w.ui.closeRemoteImageHistory()
	w.cancel()
	w.session.sudoCommands, w.session.sudoPassword = false, ""
	w.owner.remoteWindows = slices.DeleteFunc(w.owner.remoteWindows, func(other *remoteToolsWindow) bool { return other == w })
}

func (w *remoteToolsWindow) close() {
	w.dispose()
	if w.window != nil {
		w.window.Close()
	}
}

func (state *State) closeRemoteToolsWindows() {
	for len(state.remoteWindows) > 0 {
		w := state.remoteWindows[len(state.remoteWindows)-1]
		if owner, _, ok := w.source(); ok && owner != state {
			continue // source() moved the window's ownership with its session
		}
		w.close()
	}
}

func (state *State) syncRemoteToolsWindows() {
	for i := len(state.remoteWindows) - 1; i >= 0; i-- {
		w := state.remoteWindows[i]
		owner, source, ok := w.source()
		if !ok || !owner.remoteToolsOffered(source) {
			w.close()
		}
	}
}

func (state *State) invalidateRemoteToolsWindows() {
	for _, w := range state.remoteWindows {
		w.window.Invalidate()
	}
}

func (state *State) remoteToolsContext() context.Context {
	if state.remoteWindow != nil {
		return state.remoteWindow.ctx
	}
	return context.Background()
}

func (state *State) postRemoteToolsUpdate(update func(*State)) {
	if w := state.remoteWindow; w != nil {
		// The window's updates go through the application's delivery, as the
		// rest of the window-thread work does. The window's own state has no
		// options of its own: the delivery is its owner's. The delivery runs
		// the update and wakes no window, so the window is asked for a frame
		// after it; until then a finished reading would stay unseen until the
		// next pointer move or key.
		post := w.owner.options.Post
		if post == nil {
			return
		}
		post(func() {
			if w.closed {
				return
			}
			owner, source, ok := w.source()
			if !ok || !owner.remoteToolsOffered(source) {
				w.close()
				return
			}
			update(&w.ui)
			if w.invalidate != nil {
				w.invalidate()
			}
		})
		return
	}
	state.aiPost(update)
}

// typeRemoteCommand types a command Motty runs for the user into the session's
// terminal. logStream marks a command that prints a log: its output may hold
// terminal queries written by whatever produced the log, and answering them
// would leave bytes in the remote tty's input queue for the shell to run.
func (state *State) typeRemoteCommand(session *Session, command string, logStream bool) bool {
	if state.remoteWindow == nil {
		if !state.typed(session, []byte(command+"\r")) {
			return false
		}
		if logStream {
			session.term.muteQueryReplies(true)
		}
		return true
	}
	owner, session, ok := state.remoteWindow.source()
	if !ok || !owner.remoteToolsOffered(session) {
		return false
	}
	// Tool actions target one captured server even when the source workspace
	// broadcasts keyboard input to its other panes.
	if !session.term.send([]byte(command + "\r")) {
		return false
	}
	if logStream {
		session.term.muteQueryReplies(true)
	}
	owner.ActivatePane(session.ID)
	if owner.options.Raise != nil {
		owner.options.Raise()
	}
	if owner.options.Invalidate != nil {
		owner.options.Invalidate()
	}
	return true
}

func (state *State) openRemoteContainerTab(sourceID uint32, target sftpContainerTarget, command string) error {
	if w := state.remoteWindow; w != nil {
		owner, source, ok := w.source()
		if !ok || !owner.remoteToolsOffered(source) {
			return errors.New(state.messages.History.StatusNotConnected)
		}
		owner.pendingContainerTools = w
		err := owner.openContainerTab(source.ID, target, command)
		if err == nil && owner.options.Raise != nil {
			owner.options.Raise()
		}
		return err
	}
	return state.openContainerTab(sourceID, target, command)
}

func (state *State) finishRemoteTerminalAction() {
	state.closeModal()
	if state.remoteWindow != nil {
		state.modal = modalRemoteTools
	}
}

// act runs one stable application action: the window's page controls call it
// from their click handlers, and the tests call it directly.
func (w *remoteToolsWindow) act(id gfx.ID) {
	w.actMode(id, true)
}

// actRow runs an action triggered directly on one row (inline row quick-action
// buttons or row context menu), scoped strictly to that row even when other
// rows are checked for batch actions.
func (w *remoteToolsWindow) actRow(id gfx.ID) {
	w.actMode(id, false)
}

func (w *remoteToolsWindow) actMode(id gfx.ID, allowBatch bool) {
	if w.closed {
		return
	}
	switch w.ui.modal {
	case modalSudoSFTP:
		w.ui.clickSudoSFTP(id)
	case modalForm:
		w.ui.clickForm(id)
	default:
		switch {
		case id == hitRemoteClose || id == hitRemoteDismiss:
			w.close()
		case id == hitRemoteAutoToggle:
			w.ui.remote.auto.enabled = !w.ui.remote.auto.enabled
			w.ui.remote.auto.restart()
		case id.Scope() == hitRemoteIntervals:
			if index := item(id); index >= 0 && index < len(remoteRefreshIntervals) {
				w.ui.remote.auto.interval = remoteRefreshIntervals[index]
				w.ui.remote.auto.enabled = true
				w.ui.remote.auto.restart()
			}
		default:
			if allowBatch {
				w.ui.clickRemoteTools(id)
			} else {
				w.ui.clickRemoteRowAction(id)
			}
		}
	}
}

// key handles the keys the window's page does not: the dialogs' text editing,
// the tools' own search and detail keys, and Escape closing the window.
func (w *remoteToolsWindow) key(event gfx.KeyEvent) gfx.EventResult {
	if w.closed {
		return gfx.EventResult{Handled: true}
	}
	w.ui.shortcuts = w.owner.shortcuts
	switch w.ui.modal {
	case modalSudoSFTP:
		// The page's dialog owns Escape and its controls.
		if event.Key == gfx.KeyEnter && !event.Repeat && event.Target == hitSudoSFTPPassword {
			w.ui.submitSudoSFTP()
			return gfx.EventResult{Handled: true, Repaint: true}
		}
		return gfx.EventResult{}
	case modalForm:
		// The page's dialog owns Escape and its controls.
		if event.Key == gfx.KeyEnter && event.Modifiers == 0 && !event.Repeat {
			if editor := w.ui.formEditor(event.Target); editor != nil {
				if _, composing := editor.Composition(); !composing {
					w.ui.submitForm()
				}
				return gfx.EventResult{Handled: true, Repaint: true}
			}
		}
		return gfx.EventResult{}
	}
	if w.ui.remote.diskUsage.open {
		if event.Key == gfx.KeyEscape && !event.Repeat {
			w.ui.closeRemoteDiskUsage()
			return gfx.EventResult{Handled: true, Repaint: true}
		}
		return gfx.EventResult{}
	}
	if w.ui.remote.composeConfig.open {
		if result, handled := w.ui.remoteDetailTextShortcut(event, &w.ui.remote.composeConfig.text); handled {
			return result
		}
		if event.Key == gfx.KeyEscape && !event.Repeat {
			w.ui.closeRemoteComposeConfig()
			return gfx.EventResult{Handled: true, Repaint: true}
		}
		return gfx.EventResult{}
	}
	if w.ui.remote.imageHistory.open {
		if result, handled := w.ui.remoteDetailTextShortcut(event, &w.ui.remote.imageHistory.text); handled {
			return result
		}
		if event.Key == gfx.KeyEscape && !event.Repeat {
			w.ui.closeRemoteImageHistory()
			return gfx.EventResult{Handled: true, Repaint: true}
		}
		return gfx.EventResult{}
	}
	if w.ui.remote.processDetails.open {
		if result, handled := w.ui.remoteProcessDetailsKey(event); handled {
			return result
		}
	}
	if w.ui.remote.containerDetails.open {
		if result, handled := w.ui.remoteContainerDetailsKey(event); handled {
			return result
		}
	}
	if w.ui.remote.auto.open {
		// The page's menu has the keyboard.
		return gfx.EventResult{}
	}
	if result := w.ui.remoteSearchShortcut(event); result.Handled {
		return result
	}
	if result := w.ui.remoteSearchKey(event); result.Handled {
		return result
	}
	if (event.Key == gfx.KeyEnter || event.Key == gfx.KeySpace) && !event.Repeat {
		if w.ui.clickRemoteTableSort(event.Target) {
			return gfx.EventResult{Handled: true, Repaint: true}
		}
	}
	if event.Key == gfx.KeyEscape && !event.Repeat {
		w.close()
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	return gfx.EventResult{}
}

// shortcut handles closing the tools window, finding, and copying or selecting
// the detail text.
func (w *remoteToolsWindow) shortcut(event gfx.KeyEvent) gfx.EventResult {
	if w.closed {
		return gfx.EventResult{Handled: true}
	}
	w.ui.shortcuts = w.owner.shortcuts
	if w.ui.modal == modalForm || w.ui.modal == modalSudoSFTP || w.ui.remote.auto.open {
		return gfx.EventResult{}
	}
	if chord, ok := keymap.FromEvent(event); ok && w.ui.shortcuts.actionFor(chord) == shortcutCloseTab {
		// Close this tools window, not the source workbench's SSH tab.
		if !event.Release && !event.Repeat {
			w.close()
		}
		return gfx.EventResult{Handled: true}
	}
	if result, handled := w.ui.remoteDetailShortcut(event); handled {
		return result
	}
	return w.ui.remoteSearchShortcut(event)
}

// pointer handles the pointers the page's controls and overlays do not own:
// selecting and scrolling the detail text, and dragging the process scrollbar.
// A press or release it leaves untouched reaches the page's click pass, which
// is what lets a dialog's buttons, its close target and a menu's items act.
func (w *remoteToolsWindow) pointer(event gfx.PointerEvent) gfx.EventResult {
	if w.closed {
		return gfx.EventResult{Handled: true}
	}
	if w.ui.remote.composeConfig.open {
		if result, handled := w.ui.remoteDetailTextPointer(event, &w.ui.remote.composeConfig.text, hitRemoteComposeCfgText); handled {
			return result
		}
		if result, handled := w.ui.remoteDetailScrollPointer(event, &w.ui.remote.composeConfig.text, hitRemoteComposeCfgScroll); handled {
			return result
		}
	}
	if w.ui.remote.imageHistory.open {
		if result, handled := w.ui.remoteDetailTextPointer(event, &w.ui.remote.imageHistory.text, hitRemoteImageHistoryText); handled {
			return result
		}
		if result, handled := w.ui.remoteDetailScrollPointer(event, &w.ui.remote.imageHistory.text, hitRemoteImageHistoryScroll); handled {
			return result
		}
	}
	if w.ui.remote.processDetails.open {
		if result, handled := w.ui.remoteProcessDetailsTextPointer(event); handled {
			return result
		}
		if result, handled := w.ui.remoteProcessDetailsScrollPointer(event); handled {
			return result
		}
	}
	if w.ui.remote.containerDetails.open {
		if result, handled := w.ui.remoteContainerDetailsTextPointer(event); handled {
			return result
		}
		if result, handled := w.ui.remoteContainerDetailsScrollPointer(event); handled {
			return result
		}
	}
	return gfx.EventResult{}
}

// scroll sends the wheel to the window page: the open detail dialog's scroll
// area first, else the table's list under the pointer.
func (w *remoteToolsWindow) scroll(event gfx.ScrollEvent) gfx.EventResult {
	if w.closed {
		return gfx.EventResult{Handled: true}
	}
	if w.ui.remote.auto.open {
		return gfx.EventResult{Handled: true}
	}
	if w.ui.remote.containerDetails.open || w.ui.remote.processDetails.open ||
		w.ui.remote.diskUsage.open || w.ui.remote.composeConfig.open || w.ui.remote.imageHistory.open {
		result := w.windowPage().RouteWheel(event)
		result.Handled = true
		return result
	}
	return w.windowPage().RouteWheel(event)
}

// textInput answers for a form or sudo field before the page has declared it,
// since the platform may ask for an editor as soon as the dialog opens.
func (w *remoteToolsWindow) textInput(context app.TextInputContext) *app.TextInput {
	if w.ui.modal == modalSudoSFTP && context.ID == hitSudoSFTPPassword {
		return &app.TextInput{Editor: &w.ui.sudoSFTP.password}
	}
	if w.ui.modal != modalForm || context.ID.Scope() != hitFormFieldList {
		return nil
	}
	if editor := w.ui.formEditor(context.ID); editor != nil {
		return &app.TextInput{Editor: editor}
	}
	return nil
}
