package workbench

import (
	"crypto/sha256"
	"fmt"
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"motty/internal/monitoring"
	"motty/internal/sshconn"
)

// A host-specific prompt scopes its answer to a connection. The global
// fallback for missing logins scopes it to a tab, including after restore.
// Neither answer changes the saved host.

var (
	hitSSHUsernameField   = tree.ID(shellHits, "ssh-username-field")
	hitSSHUsernameSubmit  = tree.ID(shellHits, "ssh-username-submit")
	hitSSHUsernameCancel  = tree.ID(shellHits, "ssh-username-cancel")
	hitSSHUsernameClose   = tree.ID(shellHits, "ssh-username-close")
	hitSSHUsernameDismiss = tree.ID(shellHits, "ssh-username-dismiss")
)

// The dialog belongs to modalSession, or to the open host form during a test.
type sshUsernamePrompt struct {
	editor   text.Editor
	input    dialogField
	err      string
	rdp      bool
	testHost string // non-empty when returning to the host form for Test Connection
}

// A host can explicitly require a fresh login. The global preference
// applies only to saved hosts and typed targets without any stored login.
func (state *State) asksSSHUsername(host Host) bool {
	return host.Protocol.usesSSH() && !host.isLocal() && !host.askedUser &&
		(host.PromptUsername || state.sshPromptUsername && (host.ID != 0 || host.quickConnect) && state.storedLogin(host) == "")
}

// A user-initiated connection starts with no answer. Channels opened on an
// existing transport and internal retries of the same attempt keep its login.
func (host Host) forNewLogin() Host {
	if host.PromptUsername {
		host.User, host.askedUser = "", false
	}
	return host
}

// withAskedUser is host as a tab dialed it: a login the tab was given stays
// while the host still names none, so an edit of the host does not make the
// tab ask again.
func (state *State) withAskedUser(tab, host Host) Host {
	if !tab.askedUser || tab.PromptUsername != host.PromptUsername || tab.ID != host.ID || state.storedLogin(host) != "" {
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
	if target.PromptUsername {
		// Account-specific secrets still need distinct keys. Do not put the
		// transient login in the vault's persistent list of secret names.
		return fmt.Sprintf("%s:%x", part, sha256.Sum256([]byte(target.User)))
	}
	return part + ":" + target.User
}

// hostPasswordClaimPart records that the host form's password has already
// been assigned to an asked login. The receipt survives deletion of that
// login's password and follows the host through export and merge.
const hostPasswordClaimPart = "password-claim"

// claimHostPassword copies the host form's password to its first asked login,
// keeping the host's own password available to the form and other callers.
// Copying and consuming the claim are atomic. Deleting a per-login password
// must never make the original password eligible for another account.
func (state *State) claimHostPassword(host Host) {
	vaultFile := state.secrets.vault
	if host.ID == 0 || !host.askedUser || vaultFile == nil || vaultFile.Len() == 0 || vaultFile.NeedsConversion() ||
		state.hostCatalog.usesPasswordCredential(host) {
		return
	}
	if host.PromptUsername {
		// An existing host may have a password for its fixed login. Enabling
		// the prompt must not assign that password to a different account.
		saved, ok := state.hostByID(host.ID)
		if !ok || saved.User != "" && saved.User != host.User || state.usesPasswordCredential(saved) {
			return
		}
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
	state.queueUsername(session, host)
	return true
}

func (state *State) queueUsername(session *Session, host Host) {
	// A pending automatic retry would dial without the login.
	state.cancelReconnect(session)
	session.host = host
	session.Address = state.sessionAddress(host)
	session.usernameAsked = true
	if !host.PromptUsername && !host.PromptCredentials && state.pendingUsername != "" {
		session.usernameSuggested, state.pendingUsername = state.pendingUsername, ""
	}
	if session.term == nil {
		session.restored = true
		session.phase = sshconn.PhaseClosed
		session.restoreNote = state.messages.SSHUsernameNeededBody
		if host.Protocol == protocolRDP {
			session.restoreNote = state.messages.SSHUsernameOnceDescription
		}
	}
	if session.autoRestore {
		session.autoRestore = false
		return
	}
	session.usernameQueued = true
	state.showNextPrompt()
	if state.modal != modalSSHUsername {
		// Another dialog is up; the next wake asks once it has closed.
		state.postWake()
	}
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

func (state *State) openSSHUsernamePrompt(session *Session) {
	state.sshUsernamePrompt.testHost = ""
	state.sshUsernamePrompt.rdp = session.host.Protocol == protocolRDP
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
		if state.sshUsernamePrompt.testHost != "" {
			state.sshUsernamePrompt.testHost = ""
			state.modal = modalNewHost
			return
		}
		// A cancelled login leaves the caller ready for an explicit retry.
		if source := state.dashboardSourceBySessionID(state.modalSession); source != nil {
			source.session.usernameQueued, source.session.usernameAsked = false, false
			source.session.usernameSuggested = ""
			source.blocked = true
			source.session.phase = sshconn.PhaseFailed
			state.dashboard.engine.SetStatus(source.session.host.CatalogID, monitoring.Failed)
		} else if tab := state.ownedSFTPTab(state.modalSession); tab != nil {
			tab.session.usernameQueued, tab.session.usernameAsked = false, false
			tab.session.phase = sshconn.PhaseClosed
			tab.view.busy = false
			tab.view.status = sftpStatus{text: state.messages.SSHUsernameNeededBody}
			tab.owner.invalidate()
		} else if session, ok := state.sessionByIDPointer(state.modalSession); ok {
			session.usernameQueued = false
			session.pendingSnippet = nil
		}
		state.closeModal()
		state.showNextPrompt()
	}
}

// submitSSHUsername resumes only the connection that requested this login.
func (state *State) submitSSHUsername() {
	user := strings.TrimSpace(state.sshUsernamePrompt.editor.String())
	session := state.promptSession()
	if state.sshUsernamePrompt.rdp {
		if session == nil || !session.usernameQueued || session.host.Protocol != protocolRDP || !session.host.PromptCredentials {
			state.clickSSHUsername(hitSSHUsernameCancel)
			return
		}
		name, _ := rdpAccount(user)
		if strings.TrimSpace(name) == "" || strings.Contains(name, "\\") || strings.ContainsAny(user, "\x00\r\n") {
			state.sshUsernamePrompt.err = state.messages.Desktop.ErrRDPUser
			return
		}
		state.closeModal()
		session.rdpLogin = rdpLogin{user: user}
		state.startResolvedConnection(session, session.host)
		state.showNextPrompt()
		return
	}
	if user == "" {
		state.sshUsernamePrompt.err = state.messages.ErrSSHUsernameRequired
		return
	}
	if state.sshUsernamePrompt.testHost != "" {
		state.sshUsernamePrompt.testHost = ""
		state.modal = modalNewHost
		state.startHostTestWithUsername(user)
		return
	}
	state.closeModal()
	if session == nil || !session.usernameQueued {
		state.showNextPrompt()
		return
	}
	session.usernameQueued, session.usernameAsked = false, false
	host := hostWithAskedUser(session.host, user)
	state.claimHostPassword(host)
	if source := state.dashboardSourceBySessionID(session.ID); source != nil {
		session.host = host
		state.dialDashboardSource(source)
		state.pumpDashboard()
	} else {
		state.startSSHLogin(session, host)
	}
	state.showNextPrompt()
}

// startSSHLogin starts a terminal or standalone file tab with a resolved account.
func (state *State) startSSHLogin(session *Session, host Host) {
	if tab := state.ownedSFTPTab(session.ID); tab != nil {
		session.host, session.Address = host, state.sessionAddress(host)
		tab.view.transferAddress = session.Address
		tab.view.transferHost = transferHostFor(session)
		tab.dialResolved(false)
	} else {
		state.startResolvedConnection(session, host)
		state.status = state.messages.StatusOpened + session.Title
	}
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
	target := prompt.testHost
	label, placeholder := m.FieldUser, m.FieldUserPlaceholder
	description, action := m.SSHUsernameOnceDescription, m.HostTest
	if session := state.promptSession(); session != nil && target == "" {
		action = m.Connect
		if prompt.rdp {
			label, placeholder = m.Desktop.FieldRDPUser, m.Desktop.RDPUserHint
		} else if !session.host.PromptUsername {
			description = m.SSHUsernamePromptDescription
		}
		target = session.host.Address
		if session.host.ID != 0 && session.host.Label != "" {
			target = session.host.Label
		}
	}
	viewport := dialogViewport()
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), viewport, 460, description, withError(90, prompt.err))
	dialog := ui.Dialog(ui.DialogSpec{
		Title: fmt.Sprintf(m.SSHUsernamePromptTitleFmt, target), Description: description,
		Width: 460, Height: height, Layer: dialogLayer,
		Scope: dialogScope, DismissID: hitSSHUsernameDismiss, CloseID: hitSSHUsernameClose,
		InitialFocusID: hitSSHUsernameField,
	})
	dialog.Body(func() {
		ui.Column().Fill().Children(func() {
			prompt.input.declare(state, &prompt.editor, dialogFieldSpec{
				ID: hitSSHUsernameField, Label: label, Placeholder: placeholder,
				Error: prompt.err, Height: 90,
			})
		})
	})
	dialog.Footer(func() {
		state.dialogActionFooter(
			components.ButtonAction{ID: hitSSHUsernameCancel, Label: m.Cancel, Variant: components.ButtonSecondary},
			components.ButtonAction{ID: hitSSHUsernameSubmit, Label: action},
		)
	})
}
