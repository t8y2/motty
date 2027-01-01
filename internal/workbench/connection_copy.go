package workbench

import (
	"fmt"
	"log"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// copyInfoHits is the place of the confirmation dialog controls for copying
// connection info with a saved password onto the system clipboard.
var copyInfoHits = tree.Feature("copy-info")

var (
	hitCopyCredentialConfirmDismiss = tree.ID(copyInfoHits, "copy-credential-confirm-dismiss")
	hitCopyCredentialConfirmClose   = tree.ID(copyInfoHits, "copy-credential-confirm-close")
	hitCopyCredentialConfirmCancel  = tree.ID(copyInfoHits, "copy-credential-confirm-cancel")
	hitCopyCredentialConfirmOK      = tree.ID(copyInfoHits, "copy-credential-confirm-ok")
	hitCopyCredentialConfirmQuiet   = tree.ID(copyInfoHits, "copy-credential-confirm-quiet")
)

// defaultSecretClipboardTTL is how long a copied password stays on the system
// clipboard before Motty clears it (provided nothing else replaced it).
const defaultSecretClipboardTTL = 30 * time.Second

// A clear that fails (another program holds the clipboard open) settles
// nothing, so it is tried again a few times before the secret is given up on;
// the bound keeps a clipboard that never frees from turning into polling.
const (
	secretClipboardClearRetryDelay = time.Second
	secretClipboardClearRetries    = 5
)

// credentialCopyKind is what a confirmed copy puts on the clipboard: the
// connection info together with its password, or the saved password alone,
// which is what a prompt such as sudo's takes.
type credentialCopyKind uint8

const (
	credentialCopyInfo credentialCopyKind = iota
	credentialCopyPassword
)

// copyCredentialConfirm remembers the pending copy while the confirmation
// dialog is open. No vault or keystore read happens until the user confirms.
type copyCredentialConfirm struct {
	host Host
	kind credentialCopyKind
	// quiet is the "do not ask again" box: confirming with it on skips this
	// dialog for later copies, as the setting does.
	quiet bool
}

// secretClipboardState tracks the active auto-clear callback and timer for
// sensitive text placed on the system clipboard through Viva's
// SetSensitiveClipboardText. No plaintext or hash is retained in State.
type secretClipboardState struct {
	clear   func() (bool, error)
	stop    func()
	serial  uint64
	retries int
	active  bool
}

// connectionCopyUsername is the account name included when copying connection
// info. SSH falls back to the OS user as the actual connection does; desktop
// hosts only report an explicit login so a password-only VNC host does not
// fabricate the local OS user.
func (state *State) connectionCopyUsername(host Host) string {
	switch {
	case host.Protocol == protocolSerial || host.Protocol.isDevice() || host.Protocol == protocolWeb || host.isLocal():
		return ""
	case host.isWSL():
		return host.User
	case host.Protocol.usesSSH():
		return state.login(host)
	default:
		return state.storedLogin(host)
	}
}

// hostPasswordSecretNameForCopy returns the vault entry holding the password
// for host based strictly on host configuration (protocol, authentication mode,
// and shared credential binding). It never reads the vault or keystore.
func (state *State) hostPasswordSecretNameForCopy(host Host) (string, bool) {
	if host.ID == localHostID {
		return "", false
	}
	switch host.Protocol {
	case protocolSSH, protocolSFTP:
		if !host.Auth.usesPassword() {
			return "", false
		}
	case protocolTelnet, protocolVNC, protocolRDP, protocolSPICE, protocolFTP:
	default:
		return "", false
	}
	if state.usesPasswordCredential(host) {
		return credentialSecretName(host.Credential), true
	}
	if host.CatalogID == "" {
		return "", false
	}
	return hostPasswordSecretName(host)
}

// hostSupportsPasswordCopy reports whether the host's saved password can be
// copied — alone, or with its connection info — so both copy rows are offered
// or omitted together: the platform clipboard must take a secret with its
// privacy hints, and the host's configuration must hold a saved password.
// Private-key, agent, Kerberos, Serial, WSL, and local hosts return false so
// their menus omit the rows altogether, as does every host where the clipboard
// cannot keep a secret out of history and sync.
func (state *State) hostSupportsPasswordCopy(host Host) bool {
	if state.options.SensitiveClipboard == nil || !state.options.SensitiveClipboard() {
		return false
	}
	_, ok := state.hostPasswordSecretNameForCopy(host)
	return ok
}

func connectionProtocolName(host Host) string {
	switch host.Protocol {
	case protocolSSH:
		if host.mosh() {
			return "Mosh"
		}
		if host.et() {
			return "Eternal Terminal"
		}
		return "SSH"
	case protocolSFTP:
		return "SFTP"
	case protocolFTP:
		return "FTP"
	case protocolTelnet:
		return "Telnet"
	case protocolSerial:
		return "Serial"
	case protocolVNC:
		return "VNC"
	case protocolRDP:
		return "RDP"
	case protocolSPICE:
		return "SPICE"
	case protocolWSL:
		return "WSL"
	case protocolLocal:
		return "Local"
	case protocolADB:
		return "ADB"
	case protocolHDC:
		return "HDC"
	case protocolWeb:
		return "Web"
	default:
		return "SSH"
	}
}

// formatConnectionInfoWithPassword formats host's connection details together
// with its resolved password as copyable lines.
func (state *State) formatConnectionInfoWithPassword(host Host, password string) string {
	m := state.messages
	lines := make([]string, 0, 6)
	add := func(label, value string) {
		if value != "" {
			lines = append(lines, fmt.Sprintf("%s: %s", label, value))
		}
	}
	add(m.CopyInfoFieldName, host.Label)
	add(m.CopyInfoFieldProtocol, connectionProtocolName(host))
	add(m.FieldAddress, host.Address)
	if host.Port != 0 && host.Protocol != protocolSerial && !host.isWSL() && !host.isLocalShell() {
		add(m.FieldPort, strconv.Itoa(int(host.Port)))
	}
	add(m.FieldUser, state.connectionCopyUsername(host))
	add(m.FieldPassword, password)
	return strings.Join(lines, "\n")
}

// resolveHostPasswordForCopy reads the host's saved password strictly on
// explicit user confirmation, opening the legacy vault unlock dialog when
// needed and reporting read errors via action notice and status line.
func (state *State) resolveHostPasswordForCopy(host Host, title string, retry func()) (string, bool) {
	name, hasSecret := state.hostPasswordSecretNameForCopy(host)
	if !hasSecret {
		return "", true
	}
	vaultFile := state.secrets.vault
	if vaultFile == nil || vaultFile.Len() == 0 {
		return "", true
	}
	if vaultFile.NeedsConversion() {
		state.openVaultUnlock(nil, retry)
		return "", false
	}
	value, found, err := vaultFile.Get(name)
	if err != nil {
		state.showActionError(title, state.vaultErrorText(err))
		return "", false
	}
	if !found {
		return "", true
	}
	return value, true
}

// askCopyCredentialConfirm prompts the user before copying plaintext password
// info onto the system clipboard, unless that confirmation was turned off.
func (state *State) askCopyCredentialConfirm(host Host, kind credentialCopyKind) {
	if state.copyCredentialConfirmOff {
		state.runCredentialCopy(host, kind)
		return
	}
	state.copyCredentialConfirm = copyCredentialConfirm{host: host, kind: kind}
	state.modal = modalCopyCredentialConfirm
}

// runCredentialCopy performs the copy the confirmation dialog asked about.
func (state *State) runCredentialCopy(host Host, kind credentialCopyKind) {
	if kind == credentialCopyPassword {
		state.copyHostPassword(host)
		return
	}
	state.copyHostConnectionInfoWithPassword(host)
}

func (state *State) clickCopyCredentialConfirmDialog(id gfx.ID) {
	switch id {
	case hitCopyCredentialConfirmDismiss, hitCopyCredentialConfirmClose, hitCopyCredentialConfirmCancel:
		state.modal = modalNone
		state.copyCredentialConfirm = copyCredentialConfirm{}
	case hitCopyCredentialConfirmQuiet:
		state.copyCredentialConfirm.quiet = !state.copyCredentialConfirm.quiet
	case hitCopyCredentialConfirmOK:
		pending := state.copyCredentialConfirm
		state.modal = modalNone
		state.copyCredentialConfirm = copyCredentialConfirm{}
		if pending.quiet {
			state.copyCredentialConfirmOff = true
			state.save()
		}
		state.runCredentialCopy(pending.host, pending.kind)
	}
}

// copyCredentialConfirmKey makes Escape cancel and Enter on the confirm button
// confirm.
func (state *State) copyCredentialConfirmKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if state.modal != modalCopyCredentialConfirm || event.Repeat {
		return gfx.EventResult{}, false
	}
	if event.Key == gfx.KeyEscape {
		state.clickCopyCredentialConfirmDialog(hitCopyCredentialConfirmCancel)
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	if event.Key == gfx.KeyEnter && event.Target == hitCopyCredentialConfirmOK {
		state.clickCopyCredentialConfirmDialog(hitCopyCredentialConfirmOK)
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	return gfx.EventResult{}, false
}

// declareCopyCredentialConfirmDialog warns that plaintext password — with the
// connection info or on its own — will be placed on the system clipboard with
// platform privacy markers and automatically cleared after a short TTL.
func (state *State) declareCopyCredentialConfirmDialog() {
	m := state.messages
	pending := state.copyCredentialConfirm
	target := strings.TrimSpace(pending.host.Label)
	if target == "" {
		target = strings.TrimSpace(pending.host.Address)
	}
	title, descriptionFormat := m.CopyCredentialInfoConfirmTitle, m.CopyCredentialConfirmDescriptionFmt
	if pending.kind == credentialCopyPassword {
		title, descriptionFormat = m.CopyPassword, m.CopyPasswordConfirmDescriptionFmt
	}
	seconds := secretClipboardDisplaySeconds(state.secretClipboardClearAfter())
	description := fmt.Sprintf(descriptionFormat, target, seconds)
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), dialogViewport(), 520, description, dialogCheckRowHeight)
	dialog := ui.Dialog(ui.DialogSpec{
		Title: title, Description: description, Width: 520, Height: height, Layer: dialogLayer,
		Scope: dialogScope, DismissID: hitCopyCredentialConfirmDismiss, CloseID: hitCopyCredentialConfirmClose, InitialFocusID: hitCopyCredentialConfirmCancel,
	})
	dialog.Body(func() {
		ui.Column().Fill().Children(func() {
			state.declareDialogCheck(hitCopyCredentialConfirmQuiet, m.CloseRunningAsk, pending.quiet, dialogCheckGapAbove, dialogCheckGapBelow)
		})
	})
	dialog.Footer(func() {
		state.dialogActionFooter(components.ButtonAction{ID: hitCopyCredentialConfirmCancel, Label: m.Cancel, Variant: components.ButtonSecondary},
			components.ButtonAction{ID: hitCopyCredentialConfirmOK, Label: m.CopyCredentialConfirmAction, Variant: components.ButtonPrimary},
		)
	})
}

func (state *State) copyHostConnectionInfoWithPassword(host Host) {
	title := state.messages.CopyConnectionInfoWithPassword
	password, ok := state.resolveHostPasswordForCopy(host, title, func() {
		state.copyHostConnectionInfoWithPassword(host)
	})
	if !ok {
		return
	}
	if password == "" {
		state.showActionInfo(title, state.messages.CopyCredentialMissing)
		return
	}
	state.copySecretClipboardText(title, state.formatConnectionInfoWithPassword(host, password))
}

// copyHostPassword copies the host's saved password alone, for a prompt that
// takes nothing else, such as sudo's.
func (state *State) copyHostPassword(host Host) {
	title := state.messages.CopyPassword
	password, ok := state.resolveHostPasswordForCopy(host, title, func() {
		state.copyHostPassword(host)
	})
	if !ok {
		return
	}
	if password == "" {
		state.showActionInfo(title, state.messages.CopyCredentialMissing)
		return
	}
	state.copySecretClipboardText(title, password)
}

func (state *State) secretClipboardClearAfter() time.Duration {
	if state.secretClipboardTTL > 0 {
		return state.secretClipboardTTL
	}
	return defaultSecretClipboardTTL
}

func secretClipboardDisplaySeconds(d time.Duration) int {
	seconds := int(math.Ceil(d.Seconds()))
	if seconds < 1 {
		return 1
	}
	return seconds
}

// copySecretClipboardText copies a sensitive value to the system clipboard
// through Viva's sensitive clipboard integration (setting platform history/sync
// exclusion hints) and schedules a one-shot clear callback through PostAfter
// that clears the clipboard only if its sequence or ownership has not changed.
func (state *State) copySecretClipboardText(title, value string) {
	if value == "" || state.options.SetSensitiveClipboardText == nil {
		return
	}
	clearFn, err := state.options.SetSensitiveClipboardText(value)
	if err != nil {
		state.showActionFailure(title, err, state.messages.ActionFeedback.ClipboardFailed)
		return
	}
	state.stopSecretClipboardClear()
	ttl := state.secretClipboardClearAfter()
	state.secretClipboard.serial++
	serial := state.secretClipboard.serial
	state.secretClipboard.clear = clearFn
	state.secretClipboard.active = true
	if state.options.PostAfter != nil {
		state.secretClipboard.stop = state.options.PostAfter(ttl, func() {
			state.expireSecretClipboard(serial)
		})
	}
	state.showActionInfo(title, fmt.Sprintf(state.messages.CopyCredentialCopiedAutoClearFmt, secretClipboardDisplaySeconds(ttl)))
}

// expireSecretClipboard invokes the platform clear handle if this timer is
// still current. The platform handle checks clipboard sequence/ownership before
// clearing, without reading back clipboard plaintext. A clear that fails keeps
// the handle and tries again shortly, a bounded number of times.
func (state *State) expireSecretClipboard(serial uint64) {
	state.clearSecretClipboard(serial, true)
}

// clearSecretClipboard runs the clear handle of the copy serial names. A failed
// clear keeps the handle: with retry it is tried again after a short delay, and
// either way clearSecretClipboardNow can still use it when the window closes.
func (state *State) clearSecretClipboard(serial uint64, retry bool) {
	if !state.secretClipboard.active || state.secretClipboard.serial != serial {
		return
	}
	clearFn := state.secretClipboard.clear
	if clearFn == nil {
		state.stopSecretClipboardClear()
		return
	}
	cleared, err := clearFn()
	if err != nil {
		log.Printf("motty: clear copied credential: %v", err)
		if retry && state.options.PostAfter != nil && state.secretClipboard.retries < secretClipboardClearRetries {
			state.secretClipboard.retries++
			state.secretClipboard.stop = state.options.PostAfter(secretClipboardClearRetryDelay, func() {
				state.expireSecretClipboard(serial)
			})
		}
		return
	}
	state.stopSecretClipboardClear()
	if cleared {
		state.status = state.messages.CopyCredentialCleared
	}
}

// clearSecretClipboardNow clears the system clipboard immediately if it still
// holds a pending copied credential, then stops the auto-clear timer. Called
// when the window closes so copied plaintext never outlives the window.
func (state *State) clearSecretClipboardNow() {
	if state.secretClipboard.active {
		state.clearSecretClipboard(state.secretClipboard.serial, false)
	}
	state.stopSecretClipboardClear()
}

// stopSecretClipboardClear cancels any pending credential auto-clear timer and
// drops the platform clear handle.
func (state *State) stopSecretClipboardClear() {
	if state.secretClipboard.stop != nil {
		state.secretClipboard.stop()
		state.secretClipboard.stop = nil
	}
	state.secretClipboard.clear = nil
	state.secretClipboard.retries = 0
	state.secretClipboard.active = false
}
