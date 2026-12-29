package workbench

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/portforward"
	"motty/internal/sshbrowser"
	"motty/internal/sshconn"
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
	startSSHBrowser = func(portforward.DialFunc, sshbrowser.PipeFunc, sshbrowser.Family, string) (sshBrowser, error) {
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
	if count := fmt.Sprintf(m.ForwardCountFmt, 1); !contains(texts, count) {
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
	waitUntil(t, state, "the rz probe", func() bool {
		return state.sessions[0].shellRZ != sshconn.RZNotProbed
	})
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
	if count := fmt.Sprintf(state.messages.ForwardCountFmt, 2); !contains(texts, count) {
		t.Fatalf("the footer does not count the forward and the browser as %q: %q", count, texts)
	}

	// The browser's row is not a forward: a click or the keys on it select
	// no forward but the saved one, and nothing panics.
	state.Click(hitForwardRowList.At(1))
	if state.selectedForwardID != forwardID {
		t.Fatalf("selected forward after clicking the browser row = %d, want %d", state.selectedForwardID, forwardID)
	}
	for _, key := range []gfx.Key{gfx.KeyDown, gfx.KeyEnd, gfx.KeyUp} {
		if result, handled := state.forwardListKey(gfx.KeyEvent{Key: key, Target: hitForwardRowList.At(1)}); handled && result.Focus != state.forwardList.RowID(0) {
			t.Fatalf("key %v from the browser row focused %v", key, result.Focus)
		}
		if state.selectedForwardID != forwardID {
			t.Fatalf("key %v selected forward %d, want %d", key, state.selectedForwardID, forwardID)
		}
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
	if count := fmt.Sprintf(state.messages.ForwardCountFmt, 1); !contains(texts, count) {
		t.Fatalf("the footer still counts the closed browser: want %q in %q", count, texts)
	}
	state.Click(hitForwardBrowserStopList.At(int(state.sessions[0].ID)))
	if state.selectedForwardID != forwardID || len(state.forwards) != 1 {
		t.Fatalf("stopping a stopped browser changed the forwards: selected=%d forwards=%d", state.selectedForwardID, len(state.forwards))
	}
}
