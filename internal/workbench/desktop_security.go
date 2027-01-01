package workbench

import (
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/desktop"
)

var (
	hitDesktopSecurityDismiss = tree.ID(desktopHits, "security-dismiss")
	hitDesktopSecurityClose   = tree.ID(desktopHits, "security-close")
	hitDesktopSecurityCopy    = tree.ID(desktopHits, "security-copy")
	hitDesktopSecurityText    = tree.ID(desktopHits, "security-text")
)

type desktopSecurityDialog struct {
	text   string
	scroll ui.Box
	err    string
}

func (state *State) vncProtection(info desktop.Info) string {
	m := state.messages.Desktop
	if info.ProtocolEncrypted {
		return m.StripVNCEncrypted
	}
	switch info.Security {
	case "ARD", "MS-Logon II":
		return m.SecurityCredentialsOnly
	case "RA2ne", "RA256ne":
		return m.SecurityAuthOnly
	default:
		return m.StripPlain
	}
}

// vncSecurityStatus formats stable connection metadata only when it or the
// language changes. The picture's paint path then reuses the same string.
func (state *State) vncSecurityStatus(view *desktopView) string {
	info, m := view.session.Info(), state.messages.Desktop
	if info != view.securityInfo || view.securityLocale != m.SecurityDetails {
		view.securityInfo, view.securityLocale = info, m.SecurityDetails
		view.securityStatus = state.vncProtection(info)
		if info.Security != "" {
			view.securityStatus = info.Security + " (" + view.securityStatus + ")"
		}
	}
	return view.securityStatus
}

func (state *State) vncSecurityDetails(session *Session) string {
	m := state.messages.Desktop
	info := session.desk.session.Info()
	auth := m.SecurityNotReported
	switch info.Authentication {
	case "none":
		auth = m.SecurityAuthNone
	case "vnc-password":
		auth = m.VNCPassword
	case "user-password":
		auth = m.VNCSystemPassword
	}
	fingerprint := ""
	key := session.hostKey
	if conn, ok := session.conn.(*desktopConn); ok {
		if verified := conn.verifiedServerIdentity(); verified.Fingerprint != "" {
			key = verified
		}
	}
	if vncIdentityKind(key.Type) && key.Fingerprint != "" {
		fingerprint = key.Type + " " + key.Fingerprint
	}
	endpoint := net.JoinHostPort(session.host.Address, strconv.Itoa(int(session.host.Port)))
	rows := [...]struct{ label, value string }{
		{m.SecurityEndpoint, endpoint},
		{m.SecurityMode, info.Security},
		{m.SecurityProtection, state.vncProtection(info)},
		{m.SecurityAuthentication, auth},
		{m.SecurityCipher, info.Cipher},
		{m.SecurityTLSVersion, info.TLSVersion},
		{m.SecurityOffered, info.SecurityTypes},
		{m.SecuritySubtypes, info.SecuritySubtypes},
		{m.SecurityIdentity, fingerprint},
	}
	var result strings.Builder
	for _, row := range rows {
		value := row.value
		if value == "" {
			value = m.SecurityNotReported
		}
		result.WriteString(row.label + ": " + value + "\n\n")
	}
	if session.host.tunneled() || session.desktopTunnel {
		result.WriteString(m.StripEncrypted + "\n")
	}
	return strings.TrimSpace(result.String())
}

func (state *State) openDesktopSecurity(session *Session) {
	if session == nil || session.desk == nil || session.host.Protocol != protocolVNC {
		return
	}
	// Opening local controls releases any held remote keys. Closing the dialog
	// leaves capture released until the user deliberately resumes it.
	if !session.desk.released {
		state.toggleCapture(session.desk)
	}
	state.desktopSecurity = desktopSecurityDialog{text: state.vncSecurityDetails(session)}
	state.modal = modalDesktopSecurity
}

func (state *State) clickDesktopSecurity(id gfx.ID) {
	switch id {
	case hitDesktopSecurityClose, hitDesktopSecurityDismiss:
		state.desktopSecurity = desktopSecurityDialog{}
		state.closeModal()
	case hitDesktopSecurityCopy:
		copy := state.options.SetClipboardText
		if copy == nil {
			return
		}
		if err := copy(state.desktopSecurity.text); err != nil {
			state.desktopSecurity.err = fmt.Sprintf(state.messages.StatusClipboardFailedFmt, err)
			return
		}
		state.desktopSecurity.err = ""
		state.status = state.messages.Desktop.SecurityCopied
	}
}

func (state *State) declareDesktopSecurityDialog() {
	m, details := state.messages.Desktop, &state.desktopSecurity
	viewport := dialogViewport()
	const width = 620
	body := min(float32(460), max(viewport.Height-200, 100))
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), viewport, width, "", body)
	dialog := ui.Dialog(ui.DialogSpec{
		Title: m.SecurityDetails, Width: width, Height: height, Layer: dialogLayer,
		Scope: dialogScope, DismissID: hitDesktopSecurityDismiss, CloseID: hitDesktopSecurityClose,
		InitialFocusID: hitDesktopSecurityText,
	})
	dialog.Body(func() {
		ui.Column().Fill().Gap(8).Children(func() {
			details.scroll = ui.Scroll().Grow(1).MinHeight(0).FillWidth().Scrollbars().
				HitWith(hitDesktopSecurityText, m.SecurityDetails, gfx.HitOptions{Role: gfx.RoleGroup, Value: details.text})
			details.scroll.Children(func() {
				ui.Paragraph(details.text, 0).FillWidth().MarginSides(0, 14, 0, 0).FontSize(metrics.FontSizeM).LineHeight(20).Color(state.pal.text)
			})
			if details.err != "" {
				ui.Paragraph(details.err, 2).FontSize(metrics.FontSizeS).LineHeight(18).Color(state.pal.danger)
			}
		})
	})
	dialog.Footer(func() {
		state.dialogActionFooter(
			components.ButtonAction{ID: hitDesktopSecurityClose, Label: state.messages.ConnClose, Variant: components.ButtonSecondary},
			components.ButtonAction{ID: hitDesktopSecurityCopy, Label: m.SecurityCopy},
		)
	})
}
