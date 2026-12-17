package workbench

import (
	"github.com/vivaui/viva/ui"
	"motty/internal/i18n"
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

// forwardBrowserKeyBase sets the browser rows' tree keys apart from the others:
// a rule's and a port's keys are twice their record number (plus one), the
// headings' count from forwardPortHeadingKeyBase and the hosts' from
// forwardHostKeyBase. forwardBrowserKeyMask keeps a tab number inside the range
// left above them, under the largest key gfx.Index names (2^31-1).
const (
	forwardBrowserKeyBase = 7 << 28
	forwardBrowserKeyMask = 1<<28 - 1
)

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

// matchesSearch says whether a browser's row names what the search box holds:
// what the row calls it, its host, its listener, or the SOCKS5 type it is.
func (browser forwardBrowserRow) matchesSearch(messages i18n.Messages, query string) bool {
	return query == "" || foldContains(messages.ForwardSSHBrowser, query) || foldContains(browser.host, query) ||
		foldContains(browser.listener, query) || foldContains(forwardModeName(portforward.ModeSOCKS5), query)
}

// stopForwardBrowser closes the SSH browser of the tab the forwards page's
// row named. A browser that already stopped, or a tab that has closed, is left
// as it is.
func (state *State) stopForwardBrowser(sessionID uint32) {
	if session, ok := state.sessionByIDPointer(sessionID); ok {
		session.closeSSHBrowser()
	}
}

// declareForwardBrowserCells declares an SSH browser's row of the forwards
// tree: the cells a single-port rule has, the running badge, and a stop button
// where a rule's buttons are.
func (state *State) declareForwardBrowserCells(view forwardRowView, height, pad float32) {
	browser, messages := view.Browser, state.messages
	cells := [4]string{messages.ForwardSSHBrowser, browser.host, browser.listener, state.forwardModeLabel(portforward.ModeSOCKS5)}
	for column, label := range cells {
		if width := state.forwardColumns[column].Width; width > 0 {
			ui.Text(label).PadX(pad).Width(width).Shrink(0).Ellipsis()
		}
	}
	if width := state.forwardColumns[4].Width; width > 0 {
		state.declareForwardBadge(messages.ForwardRunning, state.pal.success, width, height, pad)
	}
	ui.Row().Width(state.forwardColumns[5].Width).Height(height).Shrink(0).Justify(ui.End).Items(ui.Center).
		PadSides(0, 10, 0, 0).Gap(2).Children(func() {
		state.declareIconButton(hitForwardBrowserStopList.At(int(browser.sessionID)), iconStop, messages.ForwardStop, false, iconButtonQuiet).Size(24, 24)
	})
}
