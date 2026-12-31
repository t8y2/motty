package workbench

import (
	"context"
	"errors"
	"net"

	"motty/internal/sshconn"
)

// webRouteBrowser is one opening of a web link through its jump route: the
// background SSH connection to the route's immediate jump host, and the
// isolated browser whose SOCKS5 proxy dials from it. It has no terminal, pane
// or saved tab; it lives while the browser window does, and the jump host's
// host-key and password questions use the ordinary dialogs under the session ID
// reserved here.
type webRouteBrowser struct {
	host     Host
	jump     Host
	viaShell bool
	relay    string
	session  Session
	browser  sshBrowser
	started  bool
	closed   bool
}

// openRoutedWebHost opens a web link through its jump route and returns true
// when a route applies. A stopped route, like no route, returns false so the
// link opens directly; a broken route is refused instead of going direct.
func (state *State) openRoutedWebHost(host Host) bool {
	chain, valid, pendingRelayTarget := state.hostCatalog.resolveProxyChain(host, true, nil)
	if !valid {
		reason := state.messages.HostTestBrokenRoute
		if pendingRelayTarget != "" {
			reason = state.relayApprovalError(pendingRelayTarget).Error()
		}
		state.showActionError(state.messages.OpenLink, reason)
		return true
	}
	if len(chain) == 0 {
		return false
	}
	route, ok := state.hostCatalog.proxyRoute(host.ID)
	if !ok {
		state.showActionError(state.messages.OpenLink, state.messages.HostTestBrokenRoute)
		return true
	}
	state.startWebRouteBrowser(host, chain[0], route)
	return true
}

// startWebRouteBrowser reserves the session ID the jump host's prompts are
// answered under and starts dialing it.
func (state *State) startWebRouteBrowser(host, jump Host, route proxyRecord) {
	id := state.nextSessionID
	state.nextSessionID++
	web := &webRouteBrowser{
		host:     host,
		jump:     jump,
		viaShell: route.ViaShell,
		relay:    route.relayCommand(),
		session: Session{
			ID: id, HostID: jump.ID, Title: jump.Label,
			Address: state.sessionAddress(jump), host: jump, phase: sshconn.PhaseConnecting,
		},
	}
	state.webBrowsers = append(state.webBrowsers, web)
	state.dialWebRouteBrowser(web)
}

// dialWebRouteBrowser connects to the jump host as its own saved SSH host,
// including any route that host has.
func (state *State) dialWebRouteBrowser(web *webRouteBrowser) {
	session := &web.session
	if state.connectionNeedsVaultIdentities(web.jump) {
		_ = state.loadVaultIdentities()
	}
	config, valid := state.sshConfigFor(session, web.jump)
	if !valid {
		state.showActionError(state.messages.OpenLink, state.messages.HostTestBrokenRoute)
		state.closeWebRouteBrowser(web)
		return
	}
	// The browser opens channels over this transport; it runs no shell or
	// command probes of its own.
	config.PrimaryShell = false
	config.NoProbes = true
	session.conn = state.options.Dial(config)
}

// pumpWebBrowsers reads every routed web browser's jump connection and notices
// a browser window the user closed. It runs in the window's own pump.
func (state *State) pumpWebBrowsers() {
	for index := 0; index < len(state.webBrowsers); {
		web := state.webBrowsers[index]
		if web.browser != nil && !web.browser.Running() {
			state.closeWebRouteBrowser(web)
			continue
		}
		session := &web.session
		if session.conn != nil {
			status := session.conn.Status()
			if status.Version != session.version || status.Phase != session.phase {
				state.adoptWebRouteStatus(web, status)
				if web.closed {
					continue
				}
			}
		}
		index++
	}
}

// adoptWebRouteStatus takes what the jump host's connection reports, so the
// shared prompt dialogs can answer for it, and launches the browser once the
// connection is up.
func (state *State) adoptWebRouteStatus(web *webRouteBrowser, status sshconn.Status) {
	session := &web.session
	session.version = status.Version
	session.phase = status.Phase
	state.adoptAuthPrompt(session, status)
	session.hostKey = status.HostKey
	session.questions = status.Questions
	session.identity = status.IdentityPath
	if status.Endpoint.Host != "" {
		session.endpoint = status.Endpoint
		session.role = status.EndpointRole
	}
	if status.ServerVersion != "" {
		session.serverVersion = status.ServerVersion
	}
	if status.Method != "" {
		session.method = status.Method
	}
	session.err = status.Err
	if state.modalSession == session.ID &&
		(state.modal == modalHostKey || state.modal == modalKeyPassphrase || state.modal == modalPassword || (state.modal == modalForm && state.bitwarden.unlockFormOpen)) &&
		!isPromptPhase(session.phase) {
		state.closeModal()
	}
	switch status.Phase {
	case sshconn.PhaseConnected:
		state.rememberSecret(session)
		state.launchWebRouteBrowser(web)
	case sshconn.PhaseFailed, sshconn.PhaseClosed:
		state.failWebRouteBrowser(web, status.Err)
	}
}

// launchWebRouteBrowser opens the isolated SSH browser at the web link over
// the jump host's connection. A via-shell route carries each SOCKS stream
// through a relay program run on the jump host instead of a forwarded channel.
func (state *State) launchWebRouteBrowser(web *webRouteBrowser) {
	if web.started || web.closed {
		return
	}
	web.started = true
	conn := web.session.conn
	if conn == nil {
		state.failWebRouteBrowser(web, nil)
		return
	}
	dial := conn.DialContext
	if web.viaShell {
		command := web.relay
		dial = func(ctx context.Context, network, address string) (net.Conn, error) {
			return conn.DialShellContext(ctx, command, address)
		}
	}
	browser, err := startSSHBrowser(dial, sshBrowserPipe(conn), state.sshBrowser, web.host.Address)
	if err != nil {
		state.showSSHBrowserFailure(state.messages.OpenLink, err)
		state.failWebRouteBrowser(web, nil)
		return
	}
	web.browser = browser
	// The browser's window closing wakes the window, whose pump then releases
	// the jump connection.
	notify := state.notifyFor(&web.session)
	go func() {
		<-browser.Done()
		notify()
	}()
}

// failWebRouteBrowser answers a jump connection that failed or ended while its
// browser was waiting or open. Cancelling the dialogs is not an error to show.
func (state *State) failWebRouteBrowser(web *webRouteBrowser, err error) {
	if web == nil || web.closed {
		return
	}
	if err != nil && !errors.Is(err, sshconn.ErrCanceled) {
		state.showActionFailure(state.messages.OpenLink, err, state.messages.SSHBrowserStartFailed)
	}
	state.closeWebRouteBrowser(web)
}

// closeWebRouteBrowser closes the browser, cancels the jump connection and
// drops any prompt that belongs to it.
func (state *State) closeWebRouteBrowser(web *webRouteBrowser) {
	if web == nil || web.closed {
		return
	}
	web.closed = true
	if web.browser != nil {
		web.browser.Close()
		web.browser = nil
	}
	state.closeBitwardenSession(web.session.ID)
	if web.session.conn != nil {
		web.session.conn.Cancel()
		web.session.conn = nil
	}
	if state.modalSession == web.session.ID &&
		(state.modal == modalHostKey || state.modal == modalKeyPassphrase || state.modal == modalPassword) {
		state.closeModal()
	}
	for index, other := range state.webBrowsers {
		if other == web {
			state.webBrowsers = append(state.webBrowsers[:index], state.webBrowsers[index+1:]...)
			break
		}
	}
}

// closeWebBrowsers releases every routed web browser of a window that is closing.
func (state *State) closeWebBrowsers() {
	for len(state.webBrowsers) > 0 {
		state.closeWebRouteBrowser(state.webBrowsers[0])
	}
}

// webRouteBrowserBySession returns the open route browser whose prompts the
// given session ID identifies.
func (state *State) webRouteBrowserBySession(id uint32) *webRouteBrowser {
	for _, web := range state.webBrowsers {
		if !web.closed && web.session.ID == id {
			return web
		}
	}
	return nil
}
