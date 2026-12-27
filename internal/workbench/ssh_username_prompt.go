package workbench

import (
	"fmt"
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"motty/internal/monitoring"
	"motty/internal/sshconn"
)

// The SSH username prompt asks for the login of an SSH tab whose host names
// none, when Connection settings say to ask rather than fall back to the
// default username, root or the account of this computer. The answer belongs
// to the tab: it is never written to the saved host.

var (
	hitSSHUsernameField   = tree.ID(shellHits, "ssh-username-field")
	hitSSHUsernameSubmit  = tree.ID(shellHits, "ssh-username-submit")
	hitSSHUsernameCancel  = tree.ID(shellHits, "ssh-username-cancel")
	hitSSHUsernameClose   = tree.ID(shellHits, "ssh-username-close")
	hitSSHUsernameDismiss = tree.ID(shellHits, "ssh-username-dismiss")
)

// sshUsernamePrompt is the dialog that asks one tab for its login. The tab
// is state.modalSession.
type sshUsernamePrompt struct {
	editor text.Editor
	input  dialogField
	err    string
}

// asksSSHUsername reports whether connecting to host waits for a login the
// user types: the setting is on, the host is SSH, a saved host or a target
// typed into the search box or the new-tab picker, and neither it nor the
// identity it uses names a login. A link or a launcher's target keeps the
// account of this computer, as it always has.
func (state *State) asksSSHUsername(host Host) bool {
	return state.sshPromptUsername && host.isSSH() && !host.isLocal() &&
		(host.ID != 0 || host.quickConnect) && state.storedLogin(host) == ""
}

// withAskedUser is host as a tab dialed it: a login the tab was given stays
// while the host still names none, so an edit of the host does not make the
// tab ask again.
func (state *State) withAskedUser(tab, host Host) Host {
	if !tab.askedUser || tab.ID != host.ID || state.storedLogin(host) != "" {
		return host
	}
	return hostWithAskedUser(host, tab.User)
}

// hostWithAskedUser is host signing in as user, the answer to the prompt. A
// temporary host takes the catalog ID and target a typed user@host would have
// given it, so a password saved for it is found again under that account.
func hostWithAskedUser(host Host, user string) Host {
	target := host.target
	host.User, host.askedUser = user, true
	if host.ID == 0 {
		host.CatalogID = ""
		host.finish()
		if host.Label == target {
			host.Label = host.target
		}
	}
	return host
}

// askedUserPasswordPart is the vault part of the password of the host a
// prompt is about. A saved host that names no login keeps the password of
// each login its tabs were asked for apart, under part + ":" + login, so one
// account's password is never offered to, or forgotten for, another. The
// one-time code seed is a setting of the host, as AppendTOTP is, and stays one
// per host. A temporary host already has a catalog ID of its own for each
// account.
func askedUserPasswordPart(target Host, role sshconn.EndpointRole, part string) string {
	if role != sshconn.EndpointTarget || !target.askedUser || target.ID == 0 {
		return part
	}
	return part + ":" + target.User
}

// hostPasswordClaimPart records that the host form's password has already
// been assigned to an asked login. Unlike that login's password, this receipt
// survives a refusal or deletion. It follows the host through export and merge.
const hostPasswordClaimPart = "password-claim"

// claimHostPassword copies the host form's password to its first asked login,
// keeping the host's own password available to the form and other callers.
// Copying and consuming the claim are atomic; deleting a refused per-login
// password must never make the original password eligible for another account.
func (state *State) claimHostPassword(host Host) {
	vaultFile := state.secrets.vault
	if host.ID == 0 || !host.askedUser || vaultFile == nil || vaultFile.Len() == 0 || vaultFile.NeedsConversion() ||
		state.hostCatalog.usesPasswordCredential(host) {
		return
	}
	plain := hostSecretName(host.CatalogID, hostPasswordPart)
	asked := hostSecretName(host.CatalogID, askedUserPasswordPart(host, sshconn.EndpointTarget, hostPasswordPart))
	if err := vaultFile.CopyOnce(plain, asked, hostSecretName(host.CatalogID, hostPasswordClaimPart), plain+":"); err != nil {
		state.status = fmt.Sprintf(state.messages.VaultSaveFailedFmt, state.vaultErrorText(err))
	}
}

// waitForSSHUsername holds back a connection whose host has no login to ask
// for one first, and reports whether it did. The tab waits on its page; the
// question is raised in turn with the other prompts, so opening several hosts
// at once asks one at a time. A restore never raises it: the tab stays on its
// page until the user connects it.
func (state *State) waitForSSHUsername(session *Session, host Host) bool {
	if !state.asksSSHUsername(host) {
		return false
	}
	// A pending automatic retry would dial without the login.
	state.cancelReconnect(session)
	session.host = host
	session.Address = state.sessionAddress(host)
	session.usernameAsked = true
	if state.pendingUsername != "" {
		session.usernameSuggested, state.pendingUsername = state.pendingUsername, ""
	}
	if session.term == nil {
		session.restored = true
		session.phase = sshconn.PhaseClosed
		session.restoreNote = state.messages.SSHUsernameNeededBody
	}
	if session.autoRestore {
		session.autoRestore = false
		return true
	}
	session.usernameQueued = true
	state.showNextPrompt()
	if state.modal != modalSSHUsername {
		// Another dialog is up; the next wake asks once it has closed.
		state.postWake()
	}
	return true
}

// dashboardSourceBySessionID returns the dashboard source owning session id.
func (state *State) dashboardSourceBySessionID(id uint32) *dashboardSource {
	for _, source := range state.dashboard.sources {
		if source.session.ID == id {
			return source
		}
	}
	return nil
}

// askedUserSuggestion returns the login an open tab was given for host,
// preferring the active connected tab and otherwise the newest connected tab.
func (state *State) askedUserSuggestion(host Host) string {
	if host.CatalogID == "" {
		return ""
	}
	suggested := ""
	connected := false
	for index := range state.sessions {
		session := &state.sessions[index]
		if !session.host.askedUser || session.host.CatalogID != host.CatalogID || session.host.User == "" {
			continue
		}
		if session.ID == state.activeSessionID && session.phase == sshconn.PhaseConnected {
			return session.host.User
		}
		if session.phase == sshconn.PhaseConnected {
			suggested, connected = session.host.User, true
		} else if !connected {
			suggested = session.host.User
		}
	}
	return suggested
}

// showSSHUsernamePrompt opens the dialog for the first tab or dashboard source
// waiting for a login, and reports whether there was one.
func (state *State) showSSHUsernamePrompt() bool {
	for index := range state.sessions {
		session := &state.sessions[index]
		if !session.usernameQueued {
			continue
		}
		state.openSSHUsernamePrompt(session)
		return true
	}
	var next *Session
	for _, source := range state.dashboard.sources {
		if source.session.usernameQueued && (next == nil || source.session.ID < next.ID) {
			next = &source.session
		}
	}
	if next != nil {
		state.openSSHUsernamePrompt(next)
		return true
	}
	return false
}

func (state *State) openSSHUsernamePrompt(session *Session) {
	state.sshUsernamePrompt.editor = text.Editor{}
	state.sshUsernamePrompt.editor.Insert(session.usernameSuggested)
	session.usernameSuggested = ""
	state.sshUsernamePrompt.err = ""
	state.modalSession = session.ID
	state.modal = modalSSHUsername
}

func (state *State) clickSSHUsername(id gfx.ID) {
	switch id {
	case hitSSHUsernameSubmit:
		state.submitSSHUsername()
	case hitSSHUsernameCancel, hitSSHUsernameClose, hitSSHUsernameDismiss:
		// A tab stays on its page; a dashboard row shows Retry so both ask again.
		if source := state.dashboardSourceBySessionID(state.modalSession); source != nil {
			source.session.usernameQueued, source.session.usernameAsked = false, false
			source.session.usernameSuggested = ""
			source.blocked = true
			source.session.phase = sshconn.PhaseFailed
			state.dashboard.engine.SetStatus(source.session.host.CatalogID, monitoring.Failed)
		} else if session, ok := state.sessionByIDPointer(state.modalSession); ok {
			session.usernameQueued = false
			session.pendingSnippet = nil
		}
		state.closeModal()
		state.showNextPrompt()
	}
}

// submitSSHUsername connects the waiting tab or dashboard source as the login typed.
func (state *State) submitSSHUsername() {
	user := strings.TrimSpace(state.sshUsernamePrompt.editor.String())
	if user == "" {
		state.sshUsernamePrompt.err = state.messages.ErrSSHUsernameRequired
		return
	}
	if source := state.dashboardSourceBySessionID(state.modalSession); source != nil {
		state.closeModal()
		source.session.usernameQueued, source.session.usernameAsked = false, false
		source.session.usernameSuggested = ""
		host := hostWithAskedUser(source.session.host, user)
		state.claimHostPassword(host)
		source.session.host = host
		state.connectDashboardSource(source)
		state.pumpDashboard()
		state.showNextPrompt()
		return
	}
	session, ok := state.sessionByIDPointer(state.modalSession)
	state.closeModal()
	if !ok {
		state.showNextPrompt()
		return
	}
	session.usernameQueued, session.usernameAsked = false, false
	host := hostWithAskedUser(session.host, user)
	state.claimHostPassword(host)
	state.startConnection(session, host)
	state.status = state.messages.StatusOpened + session.Title
	state.showNextPrompt()
}

func (state *State) sshUsernameKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if state.modal != modalSSHUsername || event.Key != gfx.KeyEnter || event.Repeat || event.Target != hitSSHUsernameField {
		return gfx.EventResult{}, false
	}
	state.submitSSHUsername()
	return gfx.EventResult{Handled: true, Repaint: true}, true
}

func (state *State) declareSSHUsernameDialog() {
	m := state.messages
	prompt := &state.sshUsernamePrompt
	target := ""
	if session := state.promptSession(); session != nil {
		target = session.host.Address
		if session.host.ID != 0 && session.host.Label != "" {
			target = session.host.Label
		}
	}
	viewport := dialogViewport()
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), viewport, 460, m.SSHUsernamePromptDescription, withError(90, prompt.err))
	dialog := ui.Dialog(ui.DialogSpec{
		Title: fmt.Sprintf(m.SSHUsernamePromptTitleFmt, target), Description: m.SSHUsernamePromptDescription,
		Width: 460, Height: height, Layer: dialogLayer,
		Scope: dialogScope, DismissID: hitSSHUsernameDismiss, CloseID: hitSSHUsernameClose,
		InitialFocusID: hitSSHUsernameField,
	})
	dialog.Body(func() {
		ui.Column().Fill().Children(func() {
			prompt.input.declare(state, &prompt.editor, dialogFieldSpec{
				ID: hitSSHUsernameField, Label: m.FieldUser, Placeholder: m.FieldUserPlaceholder,
				Error: prompt.err, Height: 90,
			})
		})
	})
	dialog.Footer(func() {
		state.dialogActionFooter(
			components.ButtonAction{ID: hitSSHUsernameCancel, Label: m.Cancel, Variant: components.ButtonSecondary},
			components.ButtonAction{ID: hitSSHUsernameSubmit, Label: m.Connect},
		)
	})
}
