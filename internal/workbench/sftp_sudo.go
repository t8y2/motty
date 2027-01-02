package workbench

import (
	"context"

	"github.com/vivaui/viva/base"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"motty/internal/sftpclient"
	"motty/internal/sshconn"
)

var sudoSFTPHits = tree.Feature("sftp-sudo")

var hitSFTPHeaderSudo = tree.ID(sftpHits, "sftp-header-sudo")

var (
	hitSudoSFTPPassword = tree.ID(sudoSFTPHits, "password")
	hitSudoSFTPEnable   = tree.ID(sudoSFTPHits, "enable")
	hitSudoSFTPCancel   = tree.ID(sudoSFTPHits, "cancel")
	hitSudoSFTPDismiss  = tree.ID(sudoSFTPHits, "dismiss")
)

type sudoSFTPDialog struct {
	sessionID   uint32
	window      *sftpWindow
	paneTab     *sftpPaneTab
	conn        Connection
	password    text.Editor
	field       ui.Field
	row         ui.FormFieldState
	bound       bool
	commands    bool
	logs        bool
	dashboard   bool
	returnTools bool
}

// sudoDialogBody is the body height of the refined sudo dialog: the labeled
// password field plus the session-only memory security callout strip.
func sudoDialogBody(theme *base.Theme) float32 { return dialogRowHeight(theme) + 48 }

// setSudo records whether the view reads and writes under sudo. The
// password is kept only while elevated because the SFTP subsystem carries file
// operations, while extracting and packing archives also need shell commands
// that run with the same privileges (#3821).
func (view *sftpView) setSudo(password string, elevated bool) {
	view.sudo = elevated
	view.sudoPassword = ""
	if elevated {
		view.sudoPassword = password
	}
}

func sudoSFTPAvailable(session *Session, view *sftpView) bool {
	return session.hasServer() && !view.localOnly && !view.container && !session.interactiveOnly && !session.host.interactiveOnly() && session.host.System != sshconn.SystemWindows && session.host.Transfer != transferSCP
}

func (state *State) toggleSudoSFTP(session *Session, view *sftpView) {
	if !sudoSFTPAvailable(session, view) {
		return
	}
	if view.localOnly || view.busy || view.extracting {
		state.showActionError(state.messages.SFTPSudoEnable, state.messages.SFTPSudoBusy)
		return
	}
	if state.sftpPrivilegeDocumentBusy(view) {
		state.showActionError(state.messages.SFTPSudoEnable, state.messages.SFTPSudoBusy)
		return
	}
	state.refreshSFTPTransfers(view)
	for _, transfer := range view.transfers {
		switch transfer.State {
		case sftpclient.TransferQueued, sftpclient.TransferRunning, sftpclient.TransferPaused:
			state.showActionError(state.messages.SFTPSudoEnable, state.messages.SFTPSudoBusy)
			return
		}
	}
	if view.sudo {
		state.switchSudoSFTP(session, view, "", false)
		return
	}
	if _, ok := session.conn.(interface {
		OpenSudoSFTP(string) (sftpclient.Remote, error)
	}); !ok {
		state.showActionError(state.messages.SFTPSudoEnable, state.messages.SFTPUnavailable)
		return
	}
	state.sudoSFTP = sudoSFTPDialog{sessionID: session.ID, conn: session.conn}
	if view.detached != nil {
		state.sudoSFTP.window = view.detached
		state.sudoSFTP.paneTab = view.paneTab
	}
	state.modal = modalSudoSFTP
}

func (state *State) submitSudoSFTP() {
	sessionID := state.sudoSFTP.sessionID
	session, ok := state.sessionByIDPointer(sessionID)
	password := state.sudoSFTP.password.String()
	commands, returnTools := state.sudoSFTP.commands, state.sudoSFTP.returnTools
	dashboard, logs := state.sudoSFTP.dashboard, state.sudoSFTP.logs
	window := state.sudoSFTP.window
	paneTab := state.sudoSFTP.paneTab
	conn := state.sudoSFTP.conn
	state.closeModal()
	if commands {
		if dashboard {
			for _, source := range state.dashboard.sources {
				if source.session.ID == sessionID {
					state.setSudoCommands(&source.session, password, true)
					return
				}
			}
			return
		}
		if logs {
			if ok {
				state.setSudoCommands(session, password, true)
			}
			return
		}
		if state.remoteWindow != nil {
			if owner, source, found := state.remoteWindow.source(); found {
				owner.setSudoCommands(source, password, true)
				state.remoteWindow.bind(owner, source)
			}
		} else if ok {
			state.setSudoCommands(session, password, true)
		}
		if returnTools {
			state.modal = modalRemoteTools
			state.refreshRemoteTools()
		}
		return
	}
	if window != nil && paneTab != nil {
		if !window.closed && !paneTab.closed && (conn == nil || paneTab.session.conn == conn) {
			state.toggleSudoSFTPWithPassword(&paneTab.session, password)
		}
		return
	}
	if ok && session.files != nil && (conn == nil || session.conn == conn) {
		state.toggleSudoSFTPWithPassword(session, password)
	}
}

func (state *State) toggleSudoSFTPWithPassword(session *Session, password string) {
	view := session.files
	if view.sudo || view.busy || view.extracting || state.sftpPrivilegeDocumentBusy(view) {
		return
	}
	state.refreshSFTPTransfers(view)
	for _, transfer := range view.transfers {
		switch transfer.State {
		case sftpclient.TransferQueued, sftpclient.TransferRunning, sftpclient.TransferPaused:
			state.showActionError(state.messages.SFTPSudoEnable, state.messages.SFTPSudoBusy)
			return
		}
	}
	state.switchSudoSFTP(session, view, password, true)
}

func (state *State) sftpPrivilegeDocumentBusy(view *sftpView) bool {
	for _, document := range state.fileWindows.documents {
		if document.view == view && !document.local && !document.closed && (document.busy || document.comparison.active) {
			return true
		}
	}
	return false
}

func (state *State) switchSudoSFTP(session *Session, view *sftpView, password string, elevated bool) {
	// A deletion running on the old worker would never report back to the
	// view; it is stopped and settled before the worker goes.
	state.abandonSFTPDelete(view, true)
	state.discardSFTPEditCopyTemp(view)
	// The transfer transport changes under the view; an upload or download that
	// was under way continues from its partial once the new worker is usable.
	view.worker.Interrupt()
	view.worker.Close()
	// Tree request IDs belong to the worker that just closed. Retire them
	// before the replacement worker starts issuing fresh listings, and forget
	// what the old worker read: elevation changes what this account may see, so
	// children and their errors are no longer trustworthy.
	if window := view.detached; window != nil && view.paneTab != nil {
		view.paneTab.clearDirectoryTreeRequests()
		window.invalidateDirectoryTreeForView(view)
	}
	state.refreshSFTPTransfers(view)
	state.archiveTransfers(view)
	// The new worker numbers its transfers from one again; the old source
	// labels belong to ids that no longer exist. Their leases end first.
	for id := range view.remoteCopies {
		state.releaseRemoteCopySource(view, id)
	}
	view.remoteCopies = nil
	view.setSudo(password, elevated)
	connection, mode := session.conn, session.host.Transfer
	if view.dedicated != nil && view.dedicated.ready {
		// The panel opened a connection of its own when the server refused
		// another channel on the session's transport (see sftp_connection.go).
		connection = view.dedicated.conn
	}
	open := remoteFilesOpener(connection, mode)
	if elevated {
		sudo := connection.(interface {
			OpenSudoSFTP(string) (sftpclient.Remote, error)
		})
		open = func(ctx context.Context) (sftpclient.Remote, error) {
			if opener, ok := connection.(interface {
				OpenSudoSFTPContext(context.Context, string) (sftpclient.Remote, error)
			}); ok {
				return opener.OpenSudoSFTPContext(ctx, password)
			}
			return sudo.OpenSudoSFTP(password)
		}
	}
	view.startFileWorker(open, state.notifyForView(session, view))
	view.adoptSFTPFilenameEncoding(session.host.Encoding)
	state.configureSFTPWorker(view)
	// The tree prefetch must run on the replacement worker: the unelevated
	// worker is closed, and prefetching there would mark every expanded node
	// unavailable instead of rereading it under the new privileges.
	if window := view.detached; window != nil && view.paneTab != nil {
		window.loadExpandedDirectoryTreeForTab(view.paneTab)
	}
	// The privileges this window reads under just changed: the documents must
	// not keep a lease on the subsystem opened before the switch.
	state.rebindSharedFiles(view)
	view.listings = nil
	view.listingBytes = 0
	view.navigation = sftpNavigation{}
	view.waitingNavigation = sftpNavigation{}
	view.busy = false
	state.listSFTP(view, view.sftpFolder.path)
}

func (state *State) clickSudoSFTP(id gfx.ID) {
	switch id {
	case hitSudoSFTPEnable:
		state.submitSudoSFTP()
	case hitSudoSFTPCancel, hitSudoSFTPDismiss:
		returnTools := state.sudoSFTP.returnTools
		state.closeModal()
		if returnTools {
			state.modal = modalRemoteTools
			state.refreshRemoteTools()
		}
	}
}

// declareSudoSFTPDialog declares the open sudo password dialog as a dialog of
// the workbench page. Its field and buttons are page controls; the editor they
// bind is the one submit reads.
func (state *State) declareSudoSFTPDialog() {
	if state.modal != modalSudoSFTP {
		return
	}
	state.declareStyledSudoDialog(&state.sudoSFTP)
}

func (w *sftpWindow) closeSudoSFTP() {
	w.sudoSFTP = sudoSFTPDialog{}
	w.sudoSFTPOpen = false
}

func (w *sftpWindow) clearPendingSudoSFTP() {
	w.closeSudoSFTP()
	if w.owner != nil && w.owner.modal == modalSudoSFTP && w.owner.sudoSFTP.window == w {
		w.owner.closeModal()
	}
}

func (w *sftpWindow) cancelSudoSFTP() {
	if !w.sudoSFTPOpen {
		return
	}
	w.closeSudoSFTP()
	w.invalidate()
}

func (w *sftpWindow) submitSudoSFTP() {
	if !w.sudoSFTPOpen {
		return
	}
	password := w.sudoSFTP.password.String()
	conn := w.sudoSFTP.conn
	paneTab := w.sudoSFTP.paneTab
	w.closeSudoSFTP()
	if !w.closed && paneTab != nil && !paneTab.closed && (conn == nil || paneTab.session.conn == conn) {
		w.owner.toggleSudoSFTPWithPassword(&paneTab.session, password)
	}
	w.invalidate()
}

func (w *sftpWindow) clickSudoSFTP(id gfx.ID) {
	switch id {
	case hitSudoSFTPEnable:
		w.submitSudoSFTP()
	case hitSudoSFTPCancel, hitSudoSFTPDismiss:
		w.cancelSudoSFTP()
	}
}

func (state *State) declareStyledSudoDialog(dialogState *sudoSFTPDialog) {
	state.declareStyledSudoDialogActions(dialogState, state.submitSudoSFTP, func() {
		state.clickSudoSFTP(hitSudoSFTPCancel)
	})
}

func (state *State) declareStyledSudoDialogActions(dialogState *sudoSFTPDialog, onSubmit, onCancel func()) {
	m := state.messages
	rp := state.remoteColors()
	title, hint := m.SFTPSudoTitle, m.SFTPSudoHint
	if dialogState.commands {
		title, hint = m.SudoCommandsTitle, m.SudoCommandsHint
		if dialogState.dashboard {
			title, hint = m.DashboardSudoTitle, m.DashboardSudoHint
		}
	}
	if !dialogState.bound {
		dialogState.field.Bind(&dialogState.password)
		dialogState.bound = true
	}
	dialog := ui.Dialog(ui.DialogSpec{
		Title: title, Description: hint, Width: 460,
		Layer: dialogLayer, Scope: dialogScope,
		DismissID: hitSudoSFTPDismiss, CloseID: hitSudoSFTPCancel, InitialFocusID: hitSudoSFTPPassword,
	})
	dialog.Body(func() {
		ui.Column().Height(sudoDialogBody(ui.PageTheme())).Gap(10).PadSides(4, 4, 2, 4).Children(func() {
			ui.FormField(&dialogState.row, m.SFTPSudoPassword).FillWidth().Height(dialogRowHeight(ui.PageTheme())).Children(func() {
				ui.TextField(&dialogState.field, m.SFTPSudoPassword, m.SudoPasswordPlaceholder, ui.WithID(hitSudoSFTPPassword)).
					FillWidth().Icon(lucideIcons[iconLock]).Secure().AutoFocus()
			})
			ui.Row().Height(32).FillWidth().PadSides(0, 10, 0, 10).Radius(7).Items(ui.Center).Gap(7).Shrink(0).
				Draw(func(d *ui.DrawContext) {
					d.Canvas.RoundedBorder(d.Rect, 7, 1, rp.border, rp.recessed)
				}).Children(func() {
				ui.Icon(lucideIcons[iconShield]).Size(13, 13).Color(rp.amber).Shrink(0)
				ui.Text(m.SudoSessionOnlyNote).FontSize(11.5).Color(rp.muted).Ellipsis().Grow(1).Shrink(1)
			})
		})
	})
	dialog.Footer(func() {
		if ui.Button(m.Cancel).Outline().Small().Shrink(0).Clicked() {
			ui.After(onCancel)
		}
		if ui.Button(m.SudoConfirmEnable).Primary().Icon(lucideIcons[iconShield]).Small().Shrink(0).
			Hit(hitSudoSFTPEnable, m.SudoConfirmEnable).Clicked() {
			ui.After(onSubmit)
		}
	})
	if dialog.Dismissed() {
		ui.After(onCancel)
	}
}

func (state *State) declareSFTPSudoToggle(id gfx.ID, active bool) ui.Box {
	pal, m := state.pal, state.messages
	label := m.SFTPModeToggle
	hovered := ui.Canvas().Hovered() == id
	bg, border, fg := pal.tab, state.sftpPaneDivider(), pal.muted
	switch {
	case active:
		bg, border, fg = withAlpha(pal.warning, 0.16), withAlpha(pal.warning, 0.48), pal.warning
	case hovered:
		bg, fg = pal.tabHover, pal.text
	}
	toggle := ui.ToggleBase(state.pageFlag(active), label).
		Hit(id, label).Height(24).Shrink(0).
		PadSides(0, 8, 0, 7).Gap(4).Items(ui.Center).Radius(cornerPx(6)).
		Background(bg).Border(1, border)
	toggle.Children(func() {
		ui.Icon(lucideIcons[iconShield]).Size(12, 12).Color(fg).Shrink(0)
		ui.Text(label).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(fg).LineHeight(16).Shrink(0)
	})
	return toggle
}
