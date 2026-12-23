package workbench

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"motty/internal/portforward"
	"motty/internal/sshbrowser"
)

// fakeSSHBrowser stands for a browser the tab menu opened: it runs until it is
// closed, by the workbench or as if the user closed its window.
type fakeSSHBrowser struct {
	listen  string
	stopped chan struct{}
	stop    sync.Once
}

func (browser *fakeSSHBrowser) Running() bool {
	select {
	case <-browser.stopped:
		return false
	default:
		return true
	}
}

func (browser *fakeSSHBrowser) Close()                { browser.stop.Do(func() { close(browser.stopped) }) }
func (browser *fakeSSHBrowser) ListenAddress() string { return browser.listen }
func (browser *fakeSSHBrowser) Done() <-chan struct{} { return browser.stopped }

// openFakeSSHBrowser opens an SSH browser on the first tab with the start
// replaced by a fake whose proxy listens on listen.
func openFakeSSHBrowser(t *testing.T, state *State, listen string) *fakeSSHBrowser {
	t.Helper()
	browser := &fakeSSHBrowser{listen: listen, stopped: make(chan struct{})}
	previous := startSSHBrowser
	startSSHBrowser = func(portforward.DialFunc, sshbrowser.PipeFunc, sshbrowser.Family) (sshBrowser, error) {
		return browser, nil
	}
	t.Cleanup(func() { startSSHBrowser = previous })
	session := &state.sessions[0]
	state.openSSHBrowser(session)
	if session.browser != sshBrowser(browser) {
		t.Fatalf("the tab did not keep the browser it opened: %v", session.browser)
	}
	return browser
}

// clickForwardTreeRow presses a row of the forwards tree the way the page reads
// it: the paint's event pass reports the row chosen.
func clickForwardTreeRow(t *testing.T, state *State, row int) {
	t.Helper()
	paintedTexts(state)
	id := state.forwardTree.RowID(row)
	if id.IsZero() {
		t.Fatalf("tree row %d has no identity: %+v", row, state.forwardRows)
	}
	var click gfx.Canvas
	click.BeginEventPass(id, gfx.ClickInfo{Clicks: 1})
	state.Paint(&click, gfx.Size{Width: 1400, Height: 900})
	click.EndEventPass()
	click.RunAfterPaint()
	paintedTexts(state)
}

func forwardsPage(state *State) (*gfx.Canvas, []string) {
	state.Click(hitPortForwarding)
	return paintedTexts(state)
}

func TestTheForwardsPageListsARunningSSHBrowserUntilItsStopIsClicked(t *testing.T) {
	state, _, _, _ := reconnectingSession(t, reconnectOff)
	const listen = "127.0.0.1:43127"
	browser := openFakeSSHBrowser(t, state, listen)
	session := &state.sessions[0]
	stop := hitForwardBrowserStopList.At(int(session.ID))
	m := state.messages

	canvas, texts := forwardsPage(state)
	if !contains(texts, listen) || !contains(texts, m.ForwardSSHBrowser) || !contains(texts, m.ForwardRunning) {
		t.Fatalf("the forwards page does not list the SSH browser's proxy: %q", texts)
	}
	if !contains(texts, state.forwardModeLabel(portforward.ModeSOCKS5)) {
		t.Fatalf("the SSH browser's row does not say it is a SOCKS5 proxy: %q", texts)
	}
	if host := session.host.Label; host == "" || !contains(texts, host) {
		t.Fatalf("the SSH browser's row does not name its host %q: %q", host, texts)
	}
	if contains(texts, m.ForwardEmpty) {
		t.Fatalf("the empty page hides the SSH browser: %q", texts)
	}
	if count := fmt.Sprintf(m.ForwardRuleCountFmt, 1, 1); !contains(texts, count) {
		t.Fatalf("the footer does not count the SSH browser as %q: %q", count, texts)
	}
	if !hasHit(canvas, stop) {
		t.Fatal("the SSH browser's row has no stop button")
	}
	for _, scope := range []gfx.Scope{hitForwardRowEditList, hitForwardRowToggleList, hitForwardRowRemoveList} {
		for _, hit := range canvas.Hits() {
			if hit.ID.Scope() == scope {
				t.Fatalf("the SSH browser's row offers %v", hit.ID)
			}
		}
	}

	state.Click(stop)
	if browser.Running() || session.browser != nil {
		t.Fatalf("stop left the browser running=%v kept=%v", browser.Running(), session.browser != nil)
	}
	canvas, texts = paintedTexts(state)
	if contains(texts, listen) || hasHit(canvas, stop) {
		t.Fatalf("the stopped SSH browser is still listed: %q", texts)
	}
	if !contains(texts, m.ForwardEmpty) {
		t.Fatalf("the page without forwards or browsers is not empty: %q", texts)
	}
	if count := fmt.Sprintf(m.ForwardCountFmt, 0); !contains(texts, count) {
		t.Fatalf("the footer does not count the stopped browser out as %q: %q", count, texts)
	}
	// A second click on a stale button changes nothing.
	state.Click(stop)
}

func TestAnSSHBrowserWhoseWindowClosedLeavesTheForwardsPage(t *testing.T) {
	state, _, _, _ := reconnectingSession(t, reconnectOff)
	invalidated := make(chan struct{}, 1)
	invalidate := func() {
		select {
		case invalidated <- struct{}{}:
		default:
		}
	}
	state.options.Invalidate = invalidate
	// The session wakes its window through its relay, made at connect.
	for _, session := range state.sessions {
		if session.relay != nil {
			session.relay.set(invalidate)
		}
	}
	const listen = "127.0.0.1:43128"
	browser := openFakeSSHBrowser(t, state, listen)
	addForwardRule(t, state, "Database", freePort(t), "database.internal", 5432)
	forwardID := state.selectedForwardID
	select {
	case <-invalidated:
	default:
	}

	_, texts := forwardsPage(state)
	if !contains(texts, "Database") || !contains(texts, listen) {
		t.Fatalf("the forwards page does not list both the forward and the browser: %q", texts)
	}
	if len(state.forwardBrowsers) != 1 || state.forwardListRows() != 2 {
		t.Fatalf("browser rows = %d, list rows = %d", len(state.forwardBrowsers), state.forwardListRows())
	}
	if count := fmt.Sprintf(state.messages.ForwardRuleCountFmt, 2, 2); !contains(texts, count) {
		t.Fatalf("the footer does not count the forward and the browser as %q: %q", count, texts)
	}

	// The browser's row is not a forward: a click on it selects no forward
	// but the saved one, the tree never marks it selected, and nothing panics.
	row := -1
	for index, view := range state.forwardRows {
		if view.Kind == forwardRowBrowser {
			row = index
		}
	}
	if row < 0 {
		t.Fatalf("the tree has no browser row: %+v", state.forwardRows)
	}
	clickForwardTreeRow(t, state, row)
	if state.selectedForwardID != forwardID {
		t.Fatalf("selected forward after clicking the browser row = %d, want %d", state.selectedForwardID, forwardID)
	}
	if state.forwardRowNode(row).Selected {
		t.Fatal("the browser row reads as the selected row")
	}
	// The user closes the browser's window.
	browser.Close()
	select {
	case <-invalidated:
	case <-time.After(5 * time.Second):
		t.Fatal("a browser that stopped did not repaint the window")
	}
	canvas, texts := paintedTexts(state)
	if contains(texts, listen) || hasHit(canvas, hitForwardBrowserStopList.At(int(state.sessions[0].ID))) {
		t.Fatalf("the stopped SSH browser is still listed: %q", texts)
	}
	if !contains(texts, "Database") || len(state.forwardBrowsers) != 0 {
		t.Fatalf("the forward is not listed alone: %q", texts)
	}
	if count := fmt.Sprintf(state.messages.ForwardRuleCountFmt, 1, 1); !contains(texts, count) {
		t.Fatalf("the footer still counts the closed browser: want %q in %q", count, texts)
	}
	state.Click(hitForwardBrowserStopList.At(int(state.sessions[0].ID)))
	if state.selectedForwardID != forwardID || len(state.forwards) != 1 {
		t.Fatalf("stopping a stopped browser changed the forwards: selected=%d forwards=%d", state.selectedForwardID, len(state.forwards))
	}
}

// TestAnSSHBrowserRowFollowsTheRuleTreeAndItsSearch checks the browser's row in
// the tree the forwards page groups by host: it follows the hosts at the top
// level, takes no record number, and the search box keeps it only while the
// text names it.
func TestAnSSHBrowserRowFollowsTheRuleTreeAndItsSearch(t *testing.T) {
	state, _, _, _ := reconnectingSession(t, reconnectOff)
	const listen = "127.0.0.1:43129"
	openFakeSSHBrowser(t, state, listen)
	addForwardRule(t, state, "Database", freePort(t), "database.internal", 5432)
	forwardsPage(state)

	last := state.forwardRows[len(state.forwardRows)-1]
	if last.Kind != forwardRowBrowser || last.id() != 0 || last.Browser.listener != listen {
		t.Fatalf("last row = %+v, want the browser after the hosts", last)
	}
	if node := state.forwardRowNode(len(state.forwardRows) - 1); node.Depth != 0 || node.Branch || node.Selected {
		t.Fatalf("browser node = %+v, want a top-level leaf that is never selected", node)
	}
	keys := make(map[int]bool, len(state.forwardRows))
	for row := range state.forwardRows {
		key := state.forwardTree.Key(row)
		if keys[key] {
			t.Fatalf("row %d shares tree key %d with another row", row, key)
		}
		keys[key] = true
	}

	browserShown := func(query string) bool {
		state.forwardSearch = text.Editor{}
		typeInto(state, hitForwardSearch, query)
		state.rebuildForwardRows()
		for _, row := range state.forwardRows {
			if row.Kind == forwardRowBrowser {
				return true
			}
		}
		return false
	}
	if browserShown("database.internal") {
		t.Fatal("a search for the forward's destination still lists the browser")
	}
	for _, query := range []string{"43129", "socks", state.sessions[0].host.Label} {
		if !browserShown(query) {
			t.Fatalf("a search for %q hides the browser", query)
		}
	}
}
