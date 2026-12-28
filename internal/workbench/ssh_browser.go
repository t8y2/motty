package workbench

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/portforward"
	"motty/internal/sshbrowser"
	"motty/internal/sshconn"
	"motty/internal/workbench/icons"
)

// sshBrowser is the isolated browser a tab opened through its connection, as
// the workbench uses it: *sshbrowser.Browser, or a fake in tests.
type sshBrowser interface {
	Running() bool
	Close()
	// ListenAddress is the loopback SOCKS5 proxy the browser goes through.
	ListenAddress() string
	// Done is closed once the browser has stopped.
	Done() <-chan struct{}
}

// startSSHBrowser launches the isolated browser the tab menu or a routed web
// link opens, at startURL or an empty new tab when startURL is empty. Tests
// replace it to observe the chosen family without a real browser.
var startSSHBrowser = func(dial portforward.DialFunc, pipe sshbrowser.PipeFunc, family sshbrowser.Family, startURL string) (sshBrowser, error) {
	browser, err := sshbrowser.Start(dial, pipe, family, startURL)
	if err != nil {
		return nil, err
	}
	return browser, nil
}

// sshBrowserChoices is every family the setting offers, in the order it lists them.
var sshBrowserChoices = sshbrowser.Families[:]

// sshBrowserIcons is what the setting paints before each choice, indexed like
// sshBrowserChoices.
var sshBrowserIcons = []gfx.Icon{icons.Globe, icons.BrowserChrome, icons.BrowserEdge, icons.BrowserChromium}

// paintSSHBrowserSetting is the SSH browser row: the chosen family, with its
// mark and the mark of each option.
func (state *State) paintSSHBrowserSetting(page *settingsPage) {
	m := state.messages
	page.lineWith(m.SettingsSSHBrowser, m.SettingsSSHBrowserDescription, 0, func() {
		selector := ui.Select(&state.sshBrowser, sshBrowserChoices, state.settingsSSHBrowserLabel).
			Label(m.SettingsSSHBrowser).Icons(sshBrowserIcons)
		if selector.Changed() {
			ui.After(state.save)
		}
	})
}

func (session *Session) canOpenSSHBrowser() bool {
	return session.hasServer() && !session.disconnected && session.conn != nil && session.phase == sshconn.PhaseConnected
}

func (state *State) openSSHBrowser(session *Session) {
	if !session.canOpenSSHBrowser() || session.browser != nil && session.browser.Running() {
		return
	}
	browser, err := startSSHBrowser(session.conn.DialContext, sshBrowserPipe(session.conn), state.sshBrowser, "")
	if err != nil {
		state.showSSHBrowserFailure(state.messages.MenuOpenSSHBrowser, err)
		return
	}
	session.browser = browser
	// The forwards page lists the browser's proxy while it runs: a window
	// the user closes must repaint the page without it.
	// The session's relay follows it to whichever window it moves to.
	notify := state.notifyFor(session)
	go func() {
		<-browser.Done()
		notify()
	}()
}

// showSSHBrowserFailure tells the user why the isolated browser could not be
// started, naming the chosen family when that one is missing.
func (state *State) showSSHBrowserFailure(title string, err error) {
	m := state.messages
	if errors.Is(err, sshbrowser.ErrBrowserNotFound) {
		detail := m.SSHBrowserNotFound
		if state.sshBrowser != sshbrowser.FamilyAuto {
			detail = fmt.Sprintf(m.SSHBrowserChosenNotFoundFmt, state.settingsSSHBrowserLabel(state.sshBrowser))
		}
		state.showActionError(title, detail)
		return
	}
	state.showActionFailure(title, err, m.SSHBrowserStartFailed)
}

// sshBrowserPipe runs the browser's name lookup helper on conn, or is nil
// when conn cannot run one and names are left to sshd.
func sshBrowserPipe(conn Connection) sshbrowser.PipeFunc {
	piper, ok := conn.(interface {
		PipeCommand(context.Context, string, io.Reader, io.Writer) error
	})
	if !ok {
		return nil
	}
	return piper.PipeCommand
}

func (session *Session) closeSSHBrowser() {
	if session.browser != nil {
		session.browser.Close()
		session.browser = nil
	}
}

// settingsSSHBrowserLabel is how the setting names one browser family.
func (state *State) settingsSSHBrowserLabel(family sshbrowser.Family) string {
	m := state.messages
	switch family {
	case sshbrowser.FamilyChrome:
		return m.SSHBrowserChrome
	case sshbrowser.FamilyEdge:
		return m.SSHBrowserEdge
	case sshbrowser.FamilyChromium:
		return m.SSHBrowserChromium
	}
	return m.SSHBrowserAuto
}
