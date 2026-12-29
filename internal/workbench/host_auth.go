package workbench

import (
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/field"
	"github.com/vivaui/viva/gfx"
)

// hostAuth is the authentication policy of one SSH host. The zero value keeps
// the long-standing automatic order for existing catalogs.
type hostAuth uint8

const (
	authAutomatic hostAuth = iota
	authPassword
	authPrivateKey
	authAgent
	authBitwarden
	authKerberos
	authCount
)

var hostAuthUiHits = tree.Feature("host-auth-ui")

var (
	hitDialogAuth             = tree.ID(hostAuthUiHits, "dialog-auth")
	hitDialogAuthDismiss      = tree.ID(hostAuthUiHits, "dialog-auth-dismiss")
	hitDialogAuthItemList     = tree.Sub(hostAuthUiHits, tree.Name("dialog-auth-item"))
	hitDialogIdentity         = tree.ID(hostAuthUiHits, "dialog-identity")
	hitDialogAgentHelp        = tree.ID(hostAuthUiHits, "dialog-agent-help")
	hitDialogBitwardenHelp    = tree.ID(hostAuthUiHits, "dialog-bitwarden-help")
	hitDialogIdentityDismiss  = tree.ID(hostAuthUiHits, "dialog-identity-dismiss")
	hitDialogIdentityAll      = tree.ID(hostAuthUiHits, "dialog-identity-all")
	hitDialogIdentityHelp     = tree.ID(hostAuthUiHits, "dialog-identity-help")
	hitDialogIdentityImport   = tree.ID(hostAuthUiHits, "dialog-identity-import")
	hitDialogIdentityItemList = tree.Sub(hostAuthUiHits, tree.Name("dialog-identity-item"))
	// hitDialogIdentityCredList names the key identities: a saved login name and
	// key a host can share, listed above the raw keys the key library holds.
	hitDialogIdentityCredList = tree.Sub(hostAuthUiHits, tree.Name("dialog-identity-cred"))
)

func (authentication hostAuth) usesPassword() bool {
	return authentication == authAutomatic || authentication == authPassword
}

func (authentication hostAuth) saved() string {
	switch authentication {
	case authPassword:
		return "password"
	case authPrivateKey:
		return "key"
	case authAgent:
		return "agent"
	case authBitwarden:
		return "bitwarden"
	case authKerberos:
		return "kerberos"
	default:
		return ""
	}
}

func parseHostAuth(value string) (hostAuth, bool) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", "auto":
		return authAutomatic, true
	case "password":
		return authPassword, true
	case "key":
		return authPrivateKey, true
	case "agent":
		return authAgent, true
	case "bitwarden":
		return authBitwarden, true
	case "kerberos":
		return authKerberos, true
	default:
		return authAutomatic, false
	}
}

func (state *State) authLabel(authentication hostAuth) string {
	switch authentication {
	case authPassword:
		return state.messages.AuthPassword
	case authPrivateKey:
		return state.messages.AuthPrivateKey
	case authAgent:
		return state.messages.AuthAgent
	case authBitwarden:
		return state.messages.AuthBitwarden
	case authKerberos:
		return state.messages.AuthKerberos
	default:
		return state.messages.AuthAutomatic
	}
}

// paintHostAgentHelp draws the question mark beside the authentication choice
// that says which agent SSH Agent will use. The form has no field for a global
// setting, so the detail stays in a hover instead of taking a row.
func (state *State) paintHostAgentHelp(canvas *gfx.Canvas, bounds gfx.Rect) {
	theme, m := state.Theme(), state.messages
	layout := field.Measure(theme, bounds, field.Spec{Title: m.FieldAuthentication})
	labelWidth := canvas.TextWidthWeight(m.FieldAuthentication, theme.Metrics.FontSizeM, gfx.WeightMedium)
	help := gfx.Rect{
		X: layout.Label.X + labelWidth + 6, Y: layout.Label.Y + (layout.Label.Height-16)/2,
		Width: 16, Height: 16,
	}
	state.paintHelpIcon(canvas, hitDialogAgentHelp, state.hostAgentHint(), help)
}

// paintHostBitwardenHelp draws the question mark beside the authentication
// choice that says where a Bitwarden host's password comes from.
func (state *State) paintHostBitwardenHelp(canvas *gfx.Canvas, bounds gfx.Rect) {
	theme, m := state.Theme(), state.messages
	layout := field.Measure(theme, bounds, field.Spec{Title: m.FieldAuthentication})
	labelWidth := canvas.TextWidthWeight(m.FieldAuthentication, theme.Metrics.FontSizeM, gfx.WeightMedium)
	help := gfx.Rect{
		X: layout.Label.X + labelWidth + 6, Y: layout.Label.Y + (layout.Label.Height-16)/2,
		Width: 16, Height: 16,
	}
	state.paintHelpIcon(canvas, hitDialogBitwardenHelp, m.HostBitwardenHint, help)
}

func (state *State) paintHostIdentityChoice(canvas *gfx.Canvas, bounds gfx.Rect) {
	editor, theme := &state.editor, state.Theme()
	value := state.messages.AuthAllKeys
	if entry, ok := state.credentialByID(editor.credential); ok && entry.usesKey() {
		value = entry.Name
	} else if editor.identity != "" {
		value = state.messages.AuthKeyUnavailable
		if identity, ok := state.identityForFingerprint(editor.identity); ok {
			value = identity.Name
		}
	}
	content := components.BeginField(canvas, theme, bounds).Paint(state.messages.FieldIdentity, "", "")
	if state.hostKeyNeedsPassphrase(editor.identity) && !state.hostAsksKeyPassphrase() {
		// A question mark after the label: a line under the field would crowd the row below.
		labelWidth := canvas.TextWidthWeight(state.messages.FieldIdentity, theme.Metrics.FontSizeM, gfx.WeightMedium)
		titleHeight := content.Y - bounds.Y - theme.Metrics.GapItem/2
		state.paintHelpIcon(canvas, hitDialogIdentityHelp, state.messages.KeyPassphraseHostHint,
			gfx.Rect{X: bounds.X + labelWidth + 6, Y: bounds.Y + (titleHeight-16)/2, Width: 16, Height: 16})
	}
	state.rememberHostControl(hitDialogIdentity, content)
	portal := state.beginHostFormPopup(canvas, editor.identityOpen)
	defer state.endHostFormPopup(canvas, portal)
	keyIdentities := 0
	for _, entry := range state.credentials {
		if entry.usesKey() {
			keyIdentities++
		}
	}
	rows := min(len(state.identities)+keyIdentities+2, 8)
	list := state.hostAuthListBounds(content, rows)
	var scroll *components.MenuScroll
	if editor.identityOpen {
		scroll = state.menuScrollFor(hitDialogIdentityDismiss)
		state.menuPlaced(list)
	}
	selectControl := components.BeginSelect(canvas, theme, content, components.SelectOptions{
		TriggerID: hitDialogIdentity, Label: state.messages.FieldIdentity, Value: value,
		Open: editor.identityOpen, Content: list, Scroll: scroll,
		Layer: dialogLayer + 1, Scope: dialogScope, DismissID: hitDialogIdentityDismiss, Viewport: state.windowRect(),
	})
	defer selectControl.End()
	selectControl.AddItem(components.SelectItem{
		ID: hitDialogIdentityAll, Label: state.messages.AuthAllKeys, Selected: editor.credential == "" && editor.identity == "",
	})
	// Key identities first: they bring a login name and a key the user named,
	// where a raw key only pins the key and leaves the login to the host.
	for index, entry := range state.credentials {
		if !entry.usesKey() {
			continue
		}
		_, keyKnown := state.identityForFingerprint(entry.Key)
		selectControl.AddItem(components.SelectItem{
			ID: hitDialogIdentityCredList.At(index), Label: entry.Name,
			Selected: entry.ID == editor.credential, Disabled: !keyKnown,
		})
	}
	for _, identity := range state.identities {
		selectControl.AddItem(components.SelectItem{
			ID: hitDialogIdentityItemList.At(int(identity.ID)), Label: identity.Name,
			// A key whose fingerprint is unknown until it is unlocked (an encrypted
			// PKCS#8 or old PEM file) cannot be told apart from "any key" here.
			Selected: editor.credential == "" && identity.Fingerprint != "" && editor.identity == identity.Fingerprint,
			Disabled: identity.Error != "" || identity.Fingerprint == "",
		})
	}
	selectControl.AddItem(components.SelectItem{ID: hitDialogIdentityImport, Label: state.messages.AuthImportKey})
}

func (state *State) hostAuthListBounds(content gfx.Rect, rows int) gfx.Rect {
	list, _ := components.PlaceOverlay(content, gfx.Size{Width: content.Width, Height: float32(8 + max(rows, 1)*32)}, state.windowRect(),
		components.OverlayPlacement{Side: components.OverlayBottom, Align: components.OverlayAlignStart, SideOffset: 4, Margin: 8, Fit: true})
	return list
}

func (state *State) clickHostAuthentication(id gfx.ID) bool {
	editor := &state.editor
	switch {
	case id == hitDialogIdentity:
		if !editor.identityOpen {
			_ = state.loadVaultIdentities()
		}
		editor.identityOpen = !editor.identityOpen
		editor.authOpen, editor.credentialOpen = false, false
	case id == hitDialogIdentityDismiss:
		editor.identityOpen = false
	case id == hitDialogIdentityAll:
		editor.identity, editor.credential = "", ""
		editor.identityOpen = false
	case id == hitDialogIdentityImport:
		before := len(state.identities)
		state.importKeys()
		if len(state.identities) > before {
			if identity, ok := state.identityByID(state.selectedIdentityID); ok {
				editor.identity = identity.Fingerprint
			}
		}
		editor.credential = ""
		editor.identityOpen = false
	case id.Scope() == hitDialogIdentityCredList:
		index := item(id)
		if index < 0 || index >= len(state.credentials) {
			return false
		}
		entry := state.credentials[index]
		if !entry.usesKey() {
			return false
		}
		if _, ok := state.identityForFingerprint(entry.Key); !ok {
			return false
		}
		editor.credential, editor.identity = entry.ID, entry.Key
		editor.identityOpen = false
	case id.Scope() == hitDialogIdentityItemList:
		identity, ok := state.identityByID(uint32(item(id)))
		if !ok || identity.Error != "" {
			return false
		}
		editor.identity = identity.Fingerprint
		editor.credential = ""
		editor.identityOpen = false
	default:
		return false
	}
	state.dialogError = ""
	state.prefillKeyPassphrase()
	return true
}

// hostKeyNeedsPassphrase reports whether connecting with the key pinned by
// fingerprint, or with any imported key when it is empty, may ask for a
// passphrase.
func (state *State) hostKeyNeedsPassphrase(fingerprint string) bool {
	for _, identity := range state.identities {
		if identity.Error == "" && identity.Encrypted && !identity.SecurityKey && (fingerprint == "" || identity.Fingerprint == fingerprint) {
			return true
		}
	}
	return false
}
