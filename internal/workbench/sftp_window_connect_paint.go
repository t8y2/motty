package workbench

import (
	"crypto/tls"
	"errors"
	"fmt"
	"motty/internal/ftpclient"
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/sshconn"
)

// paintPaneConnectingDetails paints the animated connection ring inside one
// pane while that pane's active remote tab is dialing or awaiting auth.
func (w *sftpWindow) paintPaneConnectingDetails(canvas *gfx.Canvas, side int, tab *sftpPaneTab) {
	if tab == nil || tab.isLocal() || tab.pendingConnect || tab.view.worker != nil {
		return
	}
	if !w.ui.connect[side].badge.Valid() {
		return
	}
	state, s := w.owner, &tab.session
	pal := state.pal
	failed := s.failed() || s.phase == sshconn.PhaseClosed
	waiting := isPromptPhase(s.phase)
	bounds := w.ui.connect[side].badge.Rect()
	cx, cy := bounds.X+bounds.Width/2, bounds.Y+bounds.Height/2
	tint := pal.accent
	icon := uint8(iconSFTPTransfer)
	if failed {
		tint = pal.danger
		icon = iconAlert
	}
	canvas.Rounded(gfx.Rect{X: cx - 25, Y: cy - 25, Width: 50, Height: 50}, cornerPx(14), withAlpha(tint, .12))
	paintIcon(canvas, icon, gfx.Rect{X: cx - 12, Y: cy - 12, Width: 24, Height: 24}, tint)
	if !failed {
		paintConnectionRing(canvas, cx, cy, 32, tint)
		if !waiting && !canvas.ReduceMotion() {
			canvas.RequestFrameIn(time.Second / 30)
		}
	}
}

// declarePaneConnecting declares an inline connecting/auth/retry view scoped
// strictly to one pane so the opposite pane remains fully interactive.
func (w *sftpWindow) declarePaneConnecting(side int, tab *sftpPaneTab, bounds gfx.Rect) {
	state, s := w.owner, &tab.session
	m, pal := state.messages, state.pal
	failed := s.failed() || s.phase == sshconn.PhaseClosed
	waiting := isPromptPhase(s.phase)
	title, detail := fmt.Sprintf(m.SFTPWindow.ConnectingFmt, s.Title), s.Address
	if state.hostPrivacy.enabled && detail != "" {
		detail = "••••••"
	}
	if waiting {
		detail = m.SFTPWindow.AuthenticationHint
		if s.host.Protocol == protocolFTP {
			detail = m.PasswordTitle
		}
	}
	if failed {
		title = m.HostStateFailed
		if s.err != nil {
			detail = s.err.Error()
			if s.host.Protocol == protocolFTP {
				var certificate *tls.CertificateVerificationError
				switch {
				case errors.As(s.err, &certificate):
					detail = m.Tools.FTPCertificateError
				case errors.Is(s.err, ftpclient.ErrNoTLS):
					detail = m.Tools.FTPTLSUnavailable
				}
			}
		}
	}
	ui.Column().Fill().Center().Pad(20).Background(state.sftpPaneListBg()).Children(func() {
		ui.Column().Width(min(400, max(bounds.Width-40, 160))).Gap(12).Items(ui.Center).Children(func() {
			w.ui.connect[side].badge = ui.Slot().Size(72, 72)
			ui.Text(title).FontSize(16).Weight(gfx.WeightSemibold).Color(pal.text).FillWidth().Ellipsis().TextCenter().LineHeight(24)
			ui.Text(detail).FontSize(metrics.FontSizeS).Color(pal.muted).FillWidth().Ellipsis().TextCenter().LineHeight(20)
			ui.Row().Gap(8).MarginSides(10, 0, 0, 0).Children(func() {
				ui.Button(m.ConnClose).Outline().Hit(sftpPaneConnectClose[side], m.ConnClose)
				if failed {
					ui.Button(m.ConnRetry).Primary().Hit(sftpPaneConnectRetry[side], m.ConnRetry)
				} else if waiting {
					ui.Button(m.SFTPWindow.Authenticate).Primary().Hit(sftpPaneConnectAuth[side], m.SFTPWindow.Authenticate)
				}
			})
		})
	})
}
