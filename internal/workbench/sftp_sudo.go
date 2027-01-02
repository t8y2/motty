package workbench

import (
	"context"

	"github.com/vivaui/viva/base"
	"github.com/vivaui/viva/field"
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
	owner         *State
	sessionID     uint32
	endpoint      sshconn.Endpoint
	window        *sftpWindow
	paneTab       *sftpPaneTab
	panel         *detachedPanelWindow
	transport     sudoTransport
	view          *sftpView
	fileTransport sudoTransport
	password      text.Editor
	field         ui.Field
	row           ui.FormFieldState
	bound         bool
	picker        sudoPasswordPicker
	commands      bool
	dashboard     bool
	returnTools   bool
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

type sudoSFTPOpener interface {
	OpenSudoSFTP(string) (sftpclient.Remote, error)
}

// The panel can have its own transport when the server refused another
// channel. Check the same connection that will open the sudo subsystem.
func (view *sftpView) sudoConnection(session *Session) Connection {
	if view.ownConnection() {
		return view.dedicated.conn
	}
	return session.conn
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
	conn := view.sudoConnection(session)
	_, supported := session.conn.(sudoSFTPOpener)
	if _, ok := conn.(sudoSFTPOpener); !ok || !supported {
		state.showActionError(state.messages.SFTPSudoEnable, state.messages.SFTPUnavailable)
		return
	}
	dialog := state.newSudoDialog(session)
	dialog.view, dialog.fileTransport = view, bindSudoTransport(conn)
	if w := view.detached; w != nil {
		dialog.window, dialog.paneTab = w, view.paneTab
		if w.detached {
			w.sudoSFTP, w.sudoSFTPOpen = dialog, true
			w.invalidate()
			return
		}
	} else if panel := state.moduleWindows.detachedOwner; panel != nil && panel.panel == sidePanelFiles {
		dialog.panel = panel
		panel.sudo = &dialog
		return
	}
	state.sudoSFTP = dialog
	state.modal = modalSudoSFTP
}

func (state *State) submitSudoSFTP() {
	if state.modal == modalSudoSFTP {
		state.submitSudoDialog(&state.sudoSFTP, state.closeModal)
	}
}

func (state *State) submitSudoDialog(d *sudoSFTPDialog, closeDialog func()) {
	session := state.sudoSession(d)
	var password string
	if session != nil {
		if !d.passwordValid(session) {
			return // The saved password is gone. Leave the field open for manual input.
		}
		password = d.password.String()
	}
	owner, commands, returnTools := d.owner, d.commands, d.returnTools
	closeDialog()
	if session != nil {
		if commands {
			owner.setSudoCommands(session, password, true)
			if state.remoteWindow != nil {
				state.remoteWindow.bind(owner, session)
			}
		} else {
			owner.toggleSudoSFTPWithPassword(session, password)
		}
	}
	if returnTools && !state.closed {
		state.modal = modalRemoteTools
		state.refreshRemoteTools()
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
	connection, mode := view.sudoConnection(session), session.host.Transfer
	open := remoteFilesOpener(connection, mode)
	if elevated {
		sudo := connection.(sudoSFTPOpener)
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
	// The page button handles confirmation on every surface. Dispatching
	// its hit here too would submit a second time after a validation error.
	if state.modal != modalSudoSFTP {
		return
	}
	if id == hitSudoSFTPCancel || id == hitSudoSFTPDismiss {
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
	w.sudoSFTP.clear()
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
	w.owner.submitSudoDialog(&w.sudoSFTP, w.closeSudoSFTP)
	w.invalidate()
}

func (w *sftpWindow) clickSudoSFTP(id gfx.ID) {
	if id == hitSudoSFTPCancel || id == hitSudoSFTPDismiss {
		w.cancelSudoSFTP()
	}
}

func (w *detachedPanelWindow) cancelSudo() {
	if w.sudo != nil {
		w.sudo.clear()
		w.sudo = nil
	}
}

func (w *detachedPanelWindow) submitSudo() {
	if w.sudo != nil && !w.closed {
		w.owner.submitSudoDialog(w.sudo, w.cancelSudo)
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
	// The detached files sidebar can be just 300 by 380. Keep the actions
	// and the validation message inside the dialog at the largest text size.
	bounds := ui.PageBounds()
	compact := bounds.Width < 360
	if !dialogState.commands && bounds.Width < 460 {
		title = m.SudoConfirmEnable
		if bounds.Height < 420 {
			hint = m.SFTPSudoEnable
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
		theme := ui.PageTheme()
		var extra float32
		if dialogState.row.Error != "" {
			extra = field.TextHeight(theme.Metrics) + field.Gap(theme.Metrics)
		}
		ui.Column().Height(sudoDialogBody(theme)+extra).Gap(10).PadSides(4, 4, 2, 4).Children(func() {
			ui.FormField(&dialogState.row, m.SFTPSudoPassword).FillWidth().Height(dialogRowHeight(theme) + extra).Children(func() {
				input := ui.TextField(&dialogState.field, m.SFTPSudoPassword, m.SudoPasswordPlaceholder, ui.WithID(hitSudoSFTPPassword)).
					FillWidth().Icon(lucideIcons[iconLock]).Secure().AutoFocus()
				if dialogState.picker.focus {
					dialogState.picker.focus = false
					input.RequestFocus()
				}
				if input.Changed() {
					// Secure fields discard undo history after every edit. From
					// here on the text is the user's own manual input.
					dialogState.picker.chosen = nil
					dialogState.row.Error = ""
				}
			})
			state.declareSudoPasswordPicker(dialogState)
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
		cancel := ui.Button(m.Cancel).Outline().Small().Shrink(0)
		enable := ui.Button(m.SudoConfirmEnable).Primary().Small().Shrink(0).Hit(hitSudoSFTPEnable, m.SudoConfirmEnable)
		if compact {
			cancel.XSmall()
			enable.XSmall()
		} else {
			enable.Icon(lucideIcons[iconShield])
		}
		if cancel.Clicked() {
			ui.After(onCancel)
		}
		if enable.Clicked() {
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
