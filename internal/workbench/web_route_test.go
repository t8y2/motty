package workbench

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"testing"

	"motty/internal/portforward"
	"motty/internal/sshbrowser"
	"motty/internal/sshconn"
)

type startedWebBrowser struct {
	dial     portforward.DialFunc
	pipe     sshbrowser.PipeFunc
	family   sshbrowser.Family
	startURL string
	browser  *fakeSSHBrowser
}

func stubWebBrowserStart(t *testing.T) *[]startedWebBrowser {
	t.Helper()
	var started []startedWebBrowser
	previous := startSSHBrowser
	startSSHBrowser = func(dial portforward.DialFunc, pipe sshbrowser.PipeFunc, family sshbrowser.Family, startURL string) (sshBrowser, error) {
		browser := &fakeSSHBrowser{listen: "127.0.0.1:43000", stopped: make(chan struct{})}
		started = append(started, startedWebBrowser{dial: dial, pipe: pipe, family: family, startURL: startURL, browser: browser})
		return browser, nil
	}
	t.Cleanup(func() { startSSHBrowser = previous })
	return &started
}

func webRouteState(t *testing.T, options Options) (*State, Host, Host) {
	t.Helper()
	jump := Host{ID: 101, CatalogID: "host_jump", Label: "Jump", Protocol: protocolSSH, Address: "jump.example.com", User: "ops", Port: 22}
	web := Host{ID: 102, CatalogID: "host_web", Label: "Panel", Protocol: protocolWeb, Address: "https://panel.internal/login"}
	jump.finish()
	web.normalizeEndpoint()
	web.finish()
	state := newTestState(t, options)
	state.hosts = []Host{jump, web}
	state.indexHosts()
	return state, jump, web
}

func setWebRoute(state *State, route proxyRecord) {
	state.proxies = []proxyRecord{route}
	state.refreshProxies()
}

func TestWebLinkRouteOpensTheSSHBrowserThroughItsJumpHost(t *testing.T) {
	world, options := newWorld(t)
	var opened []string
	options.OpenURL = func(url string) error {
		opened = append(opened, url)
		return nil
	}
	state, jump, web := webRouteState(t, options)
	started := stubWebBrowserStart(t)
	setWebRoute(state, proxyRecord{ID: 1, TargetID: web.ID, JumpID: jump.ID})

	state.openWebHost(web)
	if len(opened) != 0 {
		t.Fatalf("routed web link still opened the system browser: %q", opened)
	}
	if len(world.configs) != 1 {
		t.Fatalf("dialed %d connections for the jump host, want 1", len(world.configs))
	}
	config := world.configs[0]
	if config.Host != jump.Address || config.Port != jump.Port || config.User != jump.User {
		t.Fatalf("jump connection config = %+v, want %s@%s:%d", config, jump.User, jump.Address, jump.Port)
	}
	if len(*started) != 0 {
		t.Fatal("the browser started before the jump host connected")
	}

	var dialed []string
	world.conns[0].mu.Lock()
	world.conns[0].dial = func(_ context.Context, network, address string) (net.Conn, error) {
		dialed = append(dialed, network+" "+address)
		return nil, errors.New("test stop")
	}
	world.conns[0].mu.Unlock()
	world.conns[0].set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()

	if len(*started) != 1 {
		t.Fatalf("started %d browsers after the jump host connected, want 1", len(*started))
	}
	browser := (*started)[0]
	if browser.startURL != web.Address || browser.family != state.sshBrowser || browser.pipe == nil {
		t.Fatalf("started browser = %+v, want URL %q with the chosen family and SSH pipe", browser, web.Address)
	}
	if _, err := browser.dial(context.Background(), "tcp", "panel.internal:443"); err == nil {
		t.Fatal("the test stop dialer did not fail")
	}
	if !slices.Equal(dialed, []string{"tcp panel.internal:443"}) {
		t.Fatalf("browser dialed %q, want it through the jump connection", dialed)
	}

	browser.browser.Close()
	state.Wake()
	if len(state.webBrowsers) != 0 {
		t.Fatalf("closing the browser left %d route browsers", len(state.webBrowsers))
	}
	world.conns[0].mu.Lock()
	canceled := world.conns[0].canceled
	world.conns[0].mu.Unlock()
	if canceled != 1 {
		t.Fatalf("jump connection canceled %d times after the browser closed, want 1", canceled)
	}
}

func TestWebLinkRouteThroughShellRelaysTheBrowserStreams(t *testing.T) {
	world, options := newWorld(t)
	state, jump, web := webRouteState(t, options)
	started := stubWebBrowserStart(t)
	setWebRoute(state, proxyRecord{ID: 1, TargetID: web.ID, JumpID: jump.ID, ViaShell: true, Relay: "ncat %h %p"})

	state.openWebHost(web)
	world.conns[0].set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	if len(*started) != 1 {
		t.Fatalf("started %d browsers, want 1", len(*started))
	}
	_, _ = (*started)[0].dial(context.Background(), "tcp", "panel.internal:443")
	world.conns[0].mu.Lock()
	calls := append([]fakeShellDialCall(nil), world.conns[0].shellDialCalls...)
	world.conns[0].mu.Unlock()
	if len(calls) != 1 || calls[0].command != "ncat %h %p" || calls[0].address != "panel.internal:443" {
		t.Fatalf("shell relay calls = %+v, want the route's relay command", calls)
	}
}

func TestWebLinkRouteJumpHostKeepsItsOwnJumpChain(t *testing.T) {
	world, options := newWorld(t)
	state, jump, web := webRouteState(t, options)
	started := stubWebBrowserStart(t)
	upper := Host{ID: 103, CatalogID: "host_upper", Label: "Upper", Protocol: protocolSSH, Address: "upper.example.com", User: "ops", Port: 2222}
	upper.finish()
	state.hosts = append(state.hosts, upper)
	state.indexHosts()
	state.proxies = []proxyRecord{
		{ID: 1, TargetID: web.ID, JumpID: jump.ID},
		{ID: 2, TargetID: jump.ID, JumpID: upper.ID},
	}
	state.refreshProxies()

	state.openWebHost(web)
	if len(world.configs) != 1 {
		t.Fatalf("dialed %d jump connections, want 1", len(world.configs))
	}
	config := world.configs[0]
	if config.Host != jump.Address || config.Port != jump.Port {
		t.Fatalf("jump connection config = %+v, want the immediate jump host %s:%d", config, jump.Address, jump.Port)
	}
	if len(config.ProxyJumps) != 1 || config.ProxyJumps[0].Host != upper.Address || config.ProxyJumps[0].Port != upper.Port {
		t.Fatalf("jump host chain = %+v, want its own jump through %s:%d", config.ProxyJumps, upper.Address, upper.Port)
	}
	if len(*started) != 0 {
		t.Fatal("the browser started before the chained jump connected")
	}
}

func TestStoppedWebLinkRouteOpensTheSystemBrowserDirectly(t *testing.T) {
	world, options := newWorld(t)
	var opened []string
	options.OpenURL = func(url string) error {
		opened = append(opened, url)
		return nil
	}
	state, jump, web := webRouteState(t, options)
	started := stubWebBrowserStart(t)
	setWebRoute(state, proxyRecord{ID: 1, TargetID: web.ID, JumpID: jump.ID, Stopped: true})

	state.openWebHost(web)
	if !slices.Equal(opened, []string{web.Address}) {
		t.Fatalf("opened URLs = %q, want the direct link", opened)
	}
	if len(world.configs) != 0 || len(*started) != 0 {
		t.Fatalf("stopped route dialed %d connections and started %d browsers", len(world.configs), len(*started))
	}
}

func TestBrokenWebLinkRouteDoesNotOpenTheSystemBrowserDirectly(t *testing.T) {
	world, options := newWorld(t)
	var opened []string
	options.OpenURL = func(url string) error {
		opened = append(opened, url)
		return nil
	}
	state, _, web := webRouteState(t, options)
	started := stubWebBrowserStart(t)
	setWebRoute(state, proxyRecord{ID: 1, TargetID: web.ID, JumpID: 999})

	state.openWebHost(web)
	if len(opened) != 0 {
		t.Fatalf("broken route opened the system browser directly: %q", opened)
	}
	if len(world.configs) != 0 || len(*started) != 0 {
		t.Fatalf("broken route dialed %d connections and started %d browsers", len(world.configs), len(*started))
	}
	if state.status != state.messages.HostTestBrokenRoute {
		t.Fatalf("status = %q, want the broken route message", state.status)
	}
}

func TestWebLinkRouteJumpHostUsesTheOrdinaryPasswordPrompt(t *testing.T) {
	world, options := newWorld(t)
	state, jump, web := webRouteState(t, options)
	started := stubWebBrowserStart(t)
	setWebRoute(state, proxyRecord{ID: 1, TargetID: web.ID, JumpID: jump.ID})

	state.openWebHost(web)
	session := &state.webBrowsers[0].session
	world.conns[0].set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhasePasswordPrompt
		status.Attempt = 1
		status.Questions = []sshconn.Question{{Secret: true}}
		status.Endpoint = sshconn.Endpoint{Host: jump.Address, Port: jump.Port, User: jump.User}
	})
	state.Wake()
	if state.modal != modalPassword || state.modalSession != session.ID {
		t.Fatalf("modal=%v for session %d, want the password prompt for %d", state.modal, state.modalSession, session.ID)
	}
	if prompt := state.promptSession(); prompt == nil || prompt.HostID != jump.ID {
		t.Fatalf("prompt session = %+v, want the jump host", prompt)
	}
	typeInto(state, hitPasswordField, "secret")
	state.Click(hitPasswordSubmit)
	world.conns[0].mu.Lock()
	passwords := append([]string(nil), world.conns[0].passwords...)
	world.conns[0].mu.Unlock()
	if !slices.Equal(passwords, []string{"secret"}) {
		t.Fatalf("submitted passwords = %q, want the typed password on the jump connection", passwords)
	}

	world.conns[0].set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	if len(*started) != 1 || (*started)[0].startURL != web.Address {
		t.Fatalf("started browsers = %+v, want the web link after authentication", *started)
	}
}

func TestWebLinkCanBeAJumpRouteTarget(t *testing.T) {
	state, jump, web := webRouteState(t, freshOptions(t))
	if !web.isRouteTarget() {
		t.Fatal("a web link is not a jump route target")
	}
	if choices := state.proxyTargetChoices(); !slices.Contains(choices, web.ID) {
		t.Fatalf("route target choices = %v, want the web link %d", choices, web.ID)
	}
	state.hostDialogMode, state.hostDialogID = hostDialogEdit, web.ID
	if got := state.hostJumpDescription(); got != state.messages.Tools.HostJumpDescriptionDirect {
		t.Fatalf("direct route summary = %q, want the direct description", got)
	}
	if !state.hostJumpConfigureEnabled() {
		t.Fatal("the web host form cannot open a route with one SSH host")
	}

	state.proxies = []proxyRecord{{ID: 1, TargetID: web.ID, JumpID: jump.ID}}
	state.refreshProxies()
	if got := state.hostJumpDescription(); got != fmt.Sprintf(state.messages.Tools.HostJumpDescriptionFmt, jump.Label) {
		t.Fatalf("routed summary = %q, want it naming the jump host %q", got, jump.Label)
	}
	if routes := decodeProxies([]savedProxy{{
		ID: 1, TargetID: web.CatalogID, JumpID: jump.CatalogID, TargetAddress: web.Address, JumpAddress: jump.Address, JumpPort: jump.Port,
	}}, []Host{jump, web}); len(routes) != 1 || routes[0].TargetID != web.ID || routes[0].JumpID != jump.ID {
		t.Fatalf("saved web route decoded as %+v, want target %d through %d", routes, web.ID, jump.ID)
	}
}
