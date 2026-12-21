package workbench

import (
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/sshconn"
)

var timingHits = tree.Feature("connection-timings")
var (
	hitConnectionTimings = tree.ID(timingHits, "open")
	hitTimingsDismiss    = tree.ID(timingHits, "dismiss")
	hitTimingsClose      = tree.ID(timingHits, "close")
	hitTimingsCopy       = tree.ID(timingHits, "copy")
)

type connectionTimer interface {
	ConnectionTimings() []sshconn.ConnectTiming
}
type connectionTimingsDialog struct {
	session   uint32
	selection ui.TextSelectionState
}

func (state *State) openConnectionTimings(session *Session) {
	source, ok := session.conn.(connectionTimer)
	if !ok || len(source.ConnectionTimings()) == 0 {
		return
	}
	state.connectionTimings = connectionTimingsDialog{session: session.ID}
	state.modal = modalConnectionTimings
}
func (state *State) connectionTimingsText() string {
	session, ok := state.sessionByIDPointer(state.connectionTimings.session)
	if !ok {
		return ""
	}
	source, ok := session.conn.(connectionTimer)
	if !ok {
		return ""
	}
	m := state.messages.ConnectionTimings
	var out strings.Builder
	last := ""
	for _, value := range source.ConnectionTimings() {
		endpoint := net.JoinHostPort(value.Endpoint.Host, strconv.Itoa(int(value.Endpoint.Port)))
		if endpoint != last {
			if out.Len() > 0 {
				out.WriteByte('\n')
			}
			fmt.Fprintln(&out, endpoint)
			last = endpoint
		}
		name := m.Transport
		switch value.Stage {
		case sshconn.ConnectDNS:
			name = "DNS"
		case sshconn.ConnectTCP:
			name = "TCP"
		case sshconn.ConnectPreparation:
			name = m.Preparation
		case sshconn.ConnectKeyExchange:
			name = m.KeyExchange
		case sshconn.ConnectAuthentication:
			name = m.Authentication
		}
		result := m.Completed
		if value.Running {
			result = m.Running
		} else if value.Failed {
			result = m.Failed
		}
		fmt.Fprintf(&out, "%s  %s  %s\n", name, value.Elapsed.Round(time.Millisecond), result)
	}
	return strings.TrimSpace(out.String())
}
func (state *State) declareConnectionTimings() {
	m := state.messages
	body := state.connectionTimingsText()
	bodyHeight := min(float32(240), max(float32(80), dialogViewport().Height-200))
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), dialogViewport(), 520, m.ConnectionTimings.IncludesPrompts, bodyHeight)
	dialog := ui.Dialog(ui.DialogSpec{
		Title: m.ConnectionTimings.Title, Description: m.ConnectionTimings.IncludesPrompts, Width: 520, Height: height, Layer: dialogLayer,
		Scope: dialogScope, DismissID: hitTimingsDismiss, CloseID: hitTimingsClose, InitialFocusID: hitTimingsClose,
	})
	dialog.Body(func() {
		ui.Scroll().FillWidth().Height(bodyHeight).Scrollbars().Children(func() {
			ui.TextSelectionArea(&state.connectionTimings.selection).Children(func() {
				ui.Paragraph(body, 0).Mono().FontSize(state.theme.Metrics.FontSizeS).LineHeight(22).Color(state.pal.text)
			})
		})
	})
	dialog.Footer(func() {
		state.dialogActionFooter(
			components.ButtonAction{ID: hitTimingsCopy, Label: m.MenuCopy, Variant: components.ButtonSecondary},
			components.ButtonAction{ID: hitTimingsClose, Label: m.LabelWindowClose, Variant: components.ButtonDefault},
		)
	})
}
func (state *State) clickConnectionTimings(id gfx.ID) {
	switch id {
	case hitTimingsClose, hitTimingsDismiss:
		state.modal = modalNone
		state.connectionTimings = connectionTimingsDialog{}
	case hitTimingsCopy:
		if err := state.options.SetClipboardText(state.connectionTimingsText()); err != nil {
			state.showActionFailure(state.messages.MenuCopy, err, state.messages.ActionFeedback.ClipboardFailed)
		} else {
			state.stopSecretClipboardClear()
		}
	}
}
func (state *State) connectionTimingsKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if state.modal != modalConnectionTimings || event.Repeat || event.Key != gfx.KeyEnter {
		return gfx.EventResult{}, false
	}
	if event.Target != hitTimingsClose && event.Target != hitTimingsCopy {
		return gfx.EventResult{}, false
	}
	state.clickConnectionTimings(event.Target)
	return gfx.EventResult{Handled: true, Repaint: true}, true
}
