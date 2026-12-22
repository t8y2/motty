package workbench

import (
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/ui"
	"motty/internal/portforward"
)

// forwardBrowserRow is one running SSH browser the forwards page lists after
// the saved forwards: the loopback SOCKS5 proxy the browser goes through on its
// tab's connection. It is never saved, is never the page's selection, and its
// only action stops the browser.
type forwardBrowserRow struct {
	sessionID uint32
	host      string
	listener  string
}

// forwardBrowserKeyBase sets the browser rows' list keys apart from the
// forwards', which are their forward numbers.
const forwardBrowserKeyBase = 1 << 30

// syncForwardBrowsers lists the SSH browsers of this window's tabs that are
// still running. The page calls it as it is declared, so a browser whose
// window was closed leaves the list on the next paint. The strings are the
// ones the tab and the browser already hold: listing builds none.
func (state *State) syncForwardBrowsers() {
	listed := len(state.forwardBrowsers)
	rows := state.forwardBrowsers[:0]
	for index := range state.sessions {
		session := &state.sessions[index]
		if session.browser == nil || !session.browser.Running() {
			continue
		}
		host := session.host.Label
		if host == "" {
			host = session.host.Address
		}
		rows = append(rows, forwardBrowserRow{sessionID: session.ID, host: host, listener: session.browser.ListenAddress()})
	}
	if len(rows) < len(state.forwardBrowsers) {
		clear(state.forwardBrowsers[len(rows):])
	}
	state.forwardBrowsers = rows
	if len(rows) != listed {
		state.refreshForwardCount() // the count includes the browsers
	}
}

// forwardListRows is how many rows the forwards page's list has: the saved
// forwards, then the running SSH browsers.
func (state *State) forwardListRows() int {
	return len(state.forwards) + len(state.forwardBrowsers)
}

// forwardBrowserAt is the SSH browser row at list row index, if the row is one.
func (state *State) forwardBrowserAt(index int) (*forwardBrowserRow, bool) {
	index -= len(state.forwards)
	if index < 0 || index >= len(state.forwardBrowsers) {
		return nil, false
	}
	return &state.forwardBrowsers[index], true
}

// stopForwardBrowser closes the SSH browser of the tab the forwards page's
// row named. A browser that already stopped, or a tab that has closed, is left
// as it is.
func (state *State) stopForwardBrowser(sessionID uint32) {
	if session, ok := state.sessionByIDPointer(sessionID); ok {
		session.closeSSHBrowser()
	}
}

// declareForwardBrowserRow declares an SSH browser's row of the forwards page:
// the cells a forward row has, the running badge, and a stop button.
func (state *State) declareForwardBrowserRow(row ui.ListRow, browser *forwardBrowserRow) {
	theme, messages := state.Theme(), state.messages
	height := components.TableRowHeight(theme)
	pad := theme.Metrics.GapItem
	element := row.Element.Height(height).Shrink(0).FillWidth().Gap(0).Items(ui.Center).
		Hover(ui.Look{}.Background(theme.Hover)).Pressed(ui.Look{}.Background(theme.Muted))
	element.Children(func() {
		cells := [4]string{messages.ForwardSSHBrowser, browser.host, browser.listener, state.forwardModeLabel(portforward.ModeSOCKS5)}
		for column, label := range cells {
			if width := state.forwardColumns[column].Width; width > 0 {
				ui.Text(label).PadX(pad).Width(width).Shrink(0).Ellipsis()
			}
		}
		state.declareForwardBadge(pad, messages.ForwardRunning, state.pal.success)
		ui.Row().Width(state.forwardColumns[5].Width).Height(height).Shrink(0).Justify(ui.End).Items(ui.Center).
			PadSides(0, 10, 0, 0).Gap(2).Children(func() {
			state.declareIconButton(hitForwardBrowserStopList.At(int(browser.sessionID)), iconStop, messages.ForwardStop, false, iconButtonQuiet).Size(24, 24)
		})
		ui.Slot().Absolute().Left(0).Right(0).Bottom(0).Height(1).Background(theme.Border)
	})
	element.Hit(hitForwardRowList.At(row.Index), messages.ForwardSSHBrowser)
}
