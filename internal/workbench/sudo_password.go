package workbench

import (
	"slices"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"motty/internal/sshconn"
)

// Keep only labels and references in the menu. A picked secret lives
// in the same secure editor as a password the user typed.
type sudoPasswordPicker struct {
	open           bool
	focus          bool
	hostSecretName string
	candidates     []passwordCandidate
	chosen         *passwordCandidate
}

// A reconnect can keep the tab and account but replace the authenticated
// transport. Shared SSH tabs also have distinct Connection handles.
type sudoTransport struct {
	conn       Connection
	generation uint64
}

func bindSudoTransport(conn Connection) sudoTransport {
	return sudoTransport{conn: conn, generation: conn.Status().ConnectionGeneration}
}

func (t sudoTransport) matches(conn Connection, target sshconn.Endpoint) bool {
	if conn == nil || conn != t.conn {
		return false
	}
	status := conn.Status()
	return status.Phase == sshconn.PhaseConnected && status.ConnectionGeneration == t.generation &&
		status.EndpointRole == sshconn.EndpointTarget && (status.Endpoint.Host == "" || status.Endpoint == target)
}

func (state *State) newSudoDialog(session *Session) sudoSFTPDialog {
	d := sudoSFTPDialog{
		owner: state, sessionID: session.ID, endpoint: session.endpoint, transport: bindSudoTransport(session.conn),
	}
	d.refreshPasswordCandidates(session)
	return d
}

// Keep the binding used to validate a selection in sync with the rows
// offered to the user, including after a stale selection is rejected.
func (d *sudoSFTPDialog) refreshPasswordCandidates(session *Session) {
	d.picker.hostSecretName = d.owner.passwordName(session)
	d.picker.candidates = d.owner.sudoPasswordCandidates(session)
}

func (d *sudoSFTPDialog) clear() {
	d.field.Wipe()
	*d = sudoSFTPDialog{}
}

func (d *sudoSFTPDialog) confirmKey(event gfx.KeyEvent) bool {
	return event.Key == gfx.KeyEnter && event.Target == hitSudoSFTPPassword &&
		!event.Release && !event.Repeat && !d.picker.open
}

// Resolve the original session again for both picking and submitting. A tab
// can reconnect under the same ID, and a file tab can borrow a terminal's
// connection or have a connection of its own.
func (state *State) sudoSession(d *sudoSFTPDialog) *Session {
	owner := d.owner
	if owner == nil || owner.closed || owner.appAccessBlocked() || state.closed {
		return nil
	}
	var session *Session
	switch {
	case d.window != nil:
		session = d.filePaneSession()
	case d.dashboard:
		for _, source := range owner.dashboard.sources {
			if source.session.ID == d.sessionID {
				session = &source.session
				break
			}
		}
	default:
		if w := state.remoteWindow; w != nil {
			if w.closed || w.owner != owner || w.connection != d.transport.conn {
				return nil
			}
		} else if panel := d.panel; panel != nil {
			if panel.closed || panel.owner != owner || panel.sessionID != d.sessionID || panel.sudo != d {
				return nil
			}
		} else if state.activeSessionID != d.sessionID {
			return nil
		}
		session, _ = owner.sessionByIDPointer(d.sessionID)
	}
	if session == nil || session.ID != d.sessionID || session.endpoint != d.endpoint || session.disconnected ||
		session.phase != sshconn.PhaseConnected || !d.transport.matches(session.conn, d.endpoint) {
		return nil
	}
	if d.commands {
		if session.sudoCommands || session.host.System == sshconn.SystemWindows || !sudoCommandsAvailable(session) {
			return nil
		}
	} else if d.view == nil || session.files != d.view || d.view.worker == nil || !sudoSFTPAvailable(session, d.view) ||
		!d.fileTransport.matches(d.view.sudoConnection(session), d.endpoint) {
		return nil
	}
	return session
}

func (d *sudoSFTPDialog) filePaneSession() *Session {
	w, tab := d.window, d.paneTab
	if w.closed || w.owner != d.owner || tab == nil || tab.closed || tab.owner != w ||
		d.view == nil || tab.view != d.view || d.view.detached != w || d.view.paneTab != tab {
		return nil
	}
	if side, ok := w.sideOfTab(tab); !ok || w.visibleTabOn(side) != tab {
		return nil
	}
	if !tab.ownsConnection {
		source, ok := d.owner.sessionByIDPointer(tab.sourceSessionID)
		if !ok || source.disconnected || source.conn != d.transport.conn || source.endpoint != d.endpoint {
			return nil
		}
	}
	return &tab.session
}

// Editing a saved host can reuse its vault key while the SSH connection
// stays on the original account. File tabs and monitoring sources can also
// retain an older copy, so check both against the authenticated endpoint.
func (state *State) sudoHostPasswordMatches(session *Session) bool {
	target := session.endpoint
	matches := func(host Host) bool {
		return host.Protocol.usesSSH() && host.Address == target.Host &&
			port22(host.Port) == port22(target.Port) && state.login(host) == target.User
	}
	host := session.host
	if !matches(host) {
		return false
	}
	saved, ok := state.hostByCatalogID(state.secretOwner(host, target, session.role))
	if !ok {
		return host.ID == 0 // A temporary host has no catalog entry.
	}
	saved = state.withAskedUser(host, saved)
	return matches(saved) && state.passwordSecret(saved, target, session.role) == state.passwordName(session)
}

func (state *State) sudoPasswordCandidates(session *Session) []passwordCandidate {
	v := state.secrets.vault
	if state.appAccessBlocked() || session.role != sshconn.EndpointTarget ||
		session.endpoint.Host == "" || session.endpoint.User == "" ||
		v == nil || !v.KeyLoaded() || v.NeedsConversion() || v.Len() == 0 {
		return nil
	}
	user := session.endpoint.User
	if !state.sudoHostPasswordMatches(session) {
		return state.appendSharedPasswordCandidates(nil, user, nil)
	}
	candidates := state.passwordCandidates(session, user)
	// The host row displays the connected account even when it uses a
	// shared identity. Its login can change while the session stays open.
	if entry, ok := state.credentialByID(session.host.Credential); ok && entry.User != "" && entry.User != user {
		return slices.DeleteFunc(candidates, func(c passwordCandidate) bool { return c.credentialID == entry.ID })
	}
	return candidates
}

// Do not resolve a stale row by its position or substitute another secret
// if the identity, the account or the host's password binding changed.
func (d *sudoSFTPDialog) savedPassword(session *Session, candidate passwordCandidate) (string, bool) {
	if session == nil || d.owner.passwordName(session) != d.picker.hostSecretName ||
		!slices.Contains(d.owner.sudoPasswordCandidates(session), candidate) {
		return "", false
	}
	name := d.picker.hostSecretName
	if candidate.credentialID != "" {
		name = credentialSecretName(candidate.credentialID)
	}
	value, result := d.owner.vaultSecret(name)
	return value, result == vaultFound && value != ""
}

func (d *sudoSFTPDialog) passwordUnavailable(session *Session) {
	if d.picker.chosen != nil {
		d.field.Wipe()
		d.picker.chosen = nil
	}
	d.refreshPasswordCandidates(session)
	d.picker.focus = true
	d.row.Error = d.owner.messages.SudoPasswordUnavailable
}

func (state *State) pickSudoPassword(d *sudoSFTPDialog, candidate passwordCandidate) {
	session := state.sudoSession(d)
	if session == nil {
		return
	}
	value, ok := d.savedPassword(session, candidate)
	if !ok {
		d.passwordUnavailable(session)
		return
	}
	d.field.Wipe()
	d.password = *text.NewEditor(value)
	d.field.Bind(&d.password)
	d.picker.chosen = &candidate
	d.row.Error = ""
}

func (d *sudoSFTPDialog) passwordValid(session *Session) bool {
	if d.picker.chosen == nil {
		return true
	}
	if value, ok := d.savedPassword(session, *d.picker.chosen); ok && value == d.password.String() {
		return true
	}
	d.passwordUnavailable(session)
	return false
}

func (state *State) declareSudoPasswordPicker(d *sudoSFTPDialog) {
	pick := &d.picker
	if len(pick.candidates) == 0 {
		return
	}
	label := state.messages.Autofill.PickTitle
	anchor := ui.Button(label).Small().Ghost().Icon(lucideIcons[iconKey]).
		Absolute().Right(4).Top(0).Height(24)
	// The separate file sidebar can be narrower than the dialog.
	if width := ui.PageBounds().Width; width < 460 {
		size := ui.PageTheme().Metrics.FontSizeM
		if ui.Canvas().TextWidthWeight(label+state.messages.SFTPSudoPassword, size, gfx.WeightMedium)+120 > width {
			anchor.IconOnly().Tooltip(label)
		}
	}
	if anchor.Clicked() {
		pick.open = !pick.open
	}
	if !pick.open {
		return
	}
	ui.PopupLayer(dialogLayer)
	ui.Menu(anchor, &pick.open, func(menu *ui.MenuItems) {
		menu.Align(ui.End)
		menu.WidthRange(220, 380)
		for _, candidate := range pick.candidates {
			icon := iconKey
			if candidate.host {
				icon = iconTerminal
			}
			if menu.Item(candidate.name).Description(candidate.detail).Icon(lucideIcons[icon]).Clicked() {
				ui.After(func() { state.pickSudoPassword(d, candidate) })
			}
		}
	})
}
