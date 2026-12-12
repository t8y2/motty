package workbench

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/desktop"
	rdpdesktop "motty/internal/desktop/rdp"
	"motty/internal/i18n"
	"motty/internal/sshconn"
)

// pictureOnly is a desktop session with a picture and nothing else: what a
// workbench test needs from a server that already accepted the connection.
type pictureOnly struct {
	done chan struct{}
	once sync.Once
}

func newPictureOnly() *pictureOnly { return &pictureOnly{done: make(chan struct{})} }

func (s *pictureOnly) Info() desktop.Info                                       { return desktop.Info{Protocol: "RDP", Encrypted: true} }
func (s *pictureOnly) Size() (int, int)                                         { return 64, 32 }
func (s *pictureOnly) Present(dst desktop.Presenter) bool                       { dst.Resize(64, 32); return true }
func (s *pictureOnly) Done() <-chan struct{}                                    { return s.done }
func (s *pictureOnly) Err() error                                               { return nil }
func (s *pictureOnly) SendPointer(int, int, desktop.Buttons) error              { return nil }
func (s *pictureOnly) SendWheel(int, int, desktop.Wheel, desktop.Buttons) error { return nil }
func (s *pictureOnly) SendKey(desktop.KeyEvent) error                           { return nil }
func (s *pictureOnly) SendText(string) error                                    { return nil }
func (s *pictureOnly) SetClipboard(string) error                                { return nil }
func (s *pictureOnly) RemoteClipboard() (string, bool)                          { return "", false }
func (s *pictureOnly) Bells() int                                               { return 0 }
func (s *pictureOnly) SetActive(bool)                                           {}
func (s *pictureOnly) Close() error                                             { s.once.Do(func() { close(s.done) }); return nil }

func (s *pictureOnly) Snapshot(dst []byte) ([]byte, int, int) {
	return append(dst[:0], make([]byte, 64*32*4)...), 64, 32
}

// rdpState opens an RDP host whose "server" presents the certificate that
// *certificate holds when it is dialed, through the real certificate question,
// and records what the opener was asked.
func rdpState(t *testing.T, certificate *[]byte, opened *[]desktopRequest) (*State, *Session) {
	t.Helper()
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.options.Invalidate = func() {}
	state.connectionReconnect = reconnectOff
	state.dialDesktop = func(ctx context.Context, request desktopRequest) (desktop.Session, error) {
		*opened = append(*opened, request)
		if err := request.Verify("win.example.com:3389", *certificate); err != nil {
			return nil, err
		}
		return newPictureOnly(), nil
	}
	addStreamHost(state, Host{Label: "Win", Address: "win.example.com", User: `CORP\alice`, Protocol: protocolRDP})
	openHost(state)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	return state, session
}

func TestRDPHostIsSavedWithItsAccountAndDefaultPort(t *testing.T) {
	host := Host{Label: "Win", Address: "win.example.com", User: `CORP\alice`, Protocol: protocolRDP, Clipboard: true, Console: true, StandardSecurity: true, LegacyTLS: true}
	host.normalizeEndpoint()
	host.finish()
	if host.Port != 3389 || host.User != `CORP\alice` || host.target != "rdp://win.example.com" {
		t.Fatalf("host = %+v", host)
	}
	var restored Host
	if !restored.applyTransport(host.transport()) || restored.Protocol != protocolRDP || !restored.Clipboard || !restored.Console || !restored.StandardSecurity || !restored.LegacyTLS {
		t.Fatalf("restored = %+v", restored)
	}
	if user, domain := rdpAccount(`CORP\alice`); user != "alice" || domain != "CORP" {
		t.Errorf("account split into %q and %q", user, domain)
	}
	if user, domain := rdpAccount("alice@corp.example"); user != "alice@corp.example" || domain != "" {
		t.Errorf("a principal name was split into %q and %q", user, domain)
	}
}

func TestRDPCertificateIsAskedOnceThenPinnedAndAChangeIsAskedLoudly(t *testing.T) {
	certificate := []byte("first certificate")
	var opened []desktopRequest
	state, session := rdpState(t, &certificate, &opened)

	// A server never seen before: the question says so, and trusting it connects.
	waitUntil(t, state, "the certificate question", func() bool { return state.modal == modalHostKey })
	if description := state.hostKeyDescription; strings.Contains(description, "CHANGED") || !strings.Contains(description, "win.example.com:3389") {
		t.Fatalf("a new certificate was described as %q", description)
	}
	if session.hostKey.Fingerprint == "" || !strings.HasPrefix(session.hostKey.Fingerprint, "SHA256:") {
		t.Fatalf("the dialog has no fingerprint: %+v", session.hostKey)
	}
	state.Click(hitHostKeyTrust)
	waitUntil(t, state, "the picture", func() bool { return session.desk != nil })
	pinned, _ := os.ReadFile(filepath.Join(filepath.Dir(state.options.KnownHostsPath), rdpCertificatesFile))
	if !strings.HasPrefix(string(pinned), "rdp:win.example.com:3389 SHA256:") {
		t.Fatalf("pinned file = %q", pinned)
	}
	if request := opened[0]; request.Host.User != `CORP\alice` {
		t.Fatalf("the opener was asked for %+v", request.Host)
	}

	// The same certificate again: no question.
	session.desk.session.Close()
	state.reconnect(session)
	waitUntil(t, state, "the picture again", func() bool {
		return session.desk != nil && session.desk.session != nil && session.phase == sshconn.PhaseConnected
	})
	if state.modal == modalHostKey {
		t.Fatal("a pinned certificate was asked about again")
	}

	// A different certificate for the same server: a louder question, and
	// refusing it ends the connection without a picture.
	certificate = []byte("a different certificate")
	session.desk.session.Close()
	state.reconnect(session)
	waitUntil(t, state, "the changed-certificate question", func() bool { return state.modal == modalHostKey })
	if description := state.hostKeyDescription; !strings.Contains(description, "CHANGED") {
		t.Fatalf("a changed certificate was described as %q", description)
	}
	state.Click(hitHostKeyReject)
	waitUntil(t, state, "the failure", func() bool { return session.phase == sshconn.PhaseFailed })
	if !errors.Is(session.err, sshconn.ErrHostKeyRejected) {
		t.Fatalf("session error = %v", session.err)
	}
}

func TestRDPConsoleSessionIsAnRDPOnlySwitch(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openHostDialog()
	state.editor.setProtocol(protocolVNC)
	canvas, _ := paintAt(state, gfx.Size{Width: 1200, Height: 1100})
	if _, ok := hitByID(canvas, hitDialogConsole); ok {
		t.Fatal("a VNC host was offered a console session")
	}
	state.editor.setProtocol(protocolRDP)
	canvas, _ = paintAt(state, gfx.Size{Width: 1200, Height: 1100})
	if _, ok := hitByID(canvas, hitDialogConsole); !ok {
		t.Fatal("an RDP host was not offered a console session")
	}
	state.Click(hitDialogConsole)
	typeInto(state, hitDialogLabel, "Console")
	typeInto(state, hitDialogAddress, "console.example.com")
	typeInto(state, hitDialogUser, `CORP\alice`)
	state.Click(hitDialogSubmit)
	if state.modal != modalNone || state.dialogError != "" {
		t.Fatalf("submit: modal=%d error=%q", state.modal, state.dialogError)
	}
	index := state.hostIndexByEndpoint(Host{Protocol: protocolRDP, Address: "console.example.com", User: `CORP\alice`, Port: 3389})
	if index < 0 {
		t.Fatal("the RDP host was not added")
	}
	host := state.hosts[index]
	if !host.Console {
		t.Fatal("the console switch was not saved with the host")
	}
	var restored Host
	if !restored.applyTransport(host.transport()) || !restored.Console {
		t.Fatalf("restored = %+v", restored)
	}
}

func TestRDPSecuritySwitchesAreExclusiveAndSavedWithTheHost(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openHostDialog()
	state.editor.setProtocol(protocolVNC)
	canvas, _ := paintAt(state, gfx.Size{Width: 1200, Height: 1100})
	for _, control := range []gfx.ID{hitDialogStandardSecurity, hitDialogTLSOnly} {
		if _, ok := hitByID(canvas, control); ok {
			t.Fatal("a VNC host was offered an RDP security setting")
		}
	}
	state.editor.setProtocol(protocolRDP)
	canvas, _ = paintAt(state, gfx.Size{Width: 1200, Height: 1100})
	state.editor.form.scrollTo(100000)
	canvas, _ = paintAt(state, gfx.Size{Width: 1200, Height: 1100})
	if _, ok := hitByID(canvas, hitDialogStandardSecurity); !ok {
		t.Fatal("an RDP host was not offered standard RDP security")
	}
	if _, ok := hitByID(canvas, hitDialogTLSOnly); !ok {
		t.Fatal("an RDP host was not offered TLS without NLA")
	}
	state.Click(hitDialogTLSOnly)
	state.Click(hitDialogStandardSecurity)
	if state.editor.tlsOnly || !state.editor.standardSecurity {
		t.Fatal("selecting standard security did not clear TLS-only mode")
	}
	state.Click(hitDialogTLSOnly)
	if state.editor.standardSecurity || !state.editor.tlsOnly {
		t.Fatal("selecting TLS-only mode did not clear standard security")
	}
	state.editor.form.scrollTo(0)
	paintAt(state, gfx.Size{Width: 1200, Height: 1100})
	typeInto(state, hitDialogLabel, "Legacy")
	typeInto(state, hitDialogAddress, "legacy.example.com")
	typeInto(state, hitDialogUser, `CORP\alice`)
	state.Click(hitDialogSubmit)
	if state.modal != modalNone || state.dialogError != "" {
		t.Fatalf("submit: modal=%d error=%q", state.modal, state.dialogError)
	}
	index := state.hostIndexByEndpoint(Host{Protocol: protocolRDP, Address: "legacy.example.com", User: `CORP\alice`, Port: 3389})
	if index < 0 {
		t.Fatal("the RDP host was not added")
	}
	host := state.hosts[index]
	if host.StandardSecurity || !host.TLSOnly {
		t.Fatal("the TLS-only switch was not saved with the host")
	}
	var restored Host
	if !restored.applyTransport(host.transport()) || !restored.TLSOnly || restored.StandardSecurity {
		t.Fatalf("restored = %+v", restored)
	}
}

// Legacy TLS is an RDP-only switch: a VNC host cannot ask for it, and the
// choice is saved with the host.
func TestRDPLegacyTLSIsAnRDPOnlySwitch(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openHostDialog()
	state.editor.setProtocol(protocolVNC)
	canvas, _ := paintAt(state, gfx.Size{Width: 1200, Height: 1100})
	if _, ok := hitByID(canvas, hitDialogLegacyTLS); ok {
		t.Fatal("a VNC host was offered legacy TLS")
	}
	state.editor.setProtocol(protocolRDP)
	paintAt(state, gfx.Size{Width: 1200, Height: 1100})
	state.editor.form.scrollTo(100000)
	canvas, _ = paintAt(state, gfx.Size{Width: 1200, Height: 1100})
	if _, ok := hitByID(canvas, hitDialogLegacyTLS); !ok {
		t.Fatal("an RDP host was not offered legacy TLS")
	}
	state.Click(hitDialogLegacyTLS)
	state.editor.form.scrollTo(0)
	paintAt(state, gfx.Size{Width: 1200, Height: 1100})
	typeInto(state, hitDialogLabel, "Old Windows")
	typeInto(state, hitDialogAddress, "old.example.com")
	typeInto(state, hitDialogUser, `CORP\alice`)
	state.Click(hitDialogSubmit)
	if state.modal != modalNone || state.dialogError != "" {
		t.Fatalf("submit: modal=%d error=%q", state.modal, state.dialogError)
	}
	index := state.hostIndexByEndpoint(Host{Protocol: protocolRDP, Address: "old.example.com", User: `CORP\alice`, Port: 3389})
	if index < 0 {
		t.Fatal("the RDP host was not added")
	}
	host := state.hosts[index]
	if !host.LegacyTLS {
		t.Fatal("the legacy TLS switch was not saved with the host")
	}
	var restored Host
	if !restored.applyTransport(host.transport()) || !restored.LegacyTLS {
		t.Fatalf("restored = %+v", restored)
	}
}

// Raw NTLM is an RDP-only switch: a VNC host cannot ask for it, and the
// choice is saved with the host.
func TestRDPRawNTLMIsAnRDPOnlySwitch(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openHostDialog()
	state.editor.setProtocol(protocolVNC)
	canvas, _ := paintAt(state, gfx.Size{Width: 1200, Height: 1100})
	for _, control := range []gfx.ID{hitDialogRawNTLM, hitDialogRawNTLMHelp} {
		if _, ok := hitByID(canvas, control); ok {
			t.Fatal("a VNC host was offered the CredSSP raw NTLM mode")
		}
	}
	state.editor.setProtocol(protocolRDP)
	paintAt(state, gfx.Size{Width: 1200, Height: 1100})
	state.editor.form.scrollTo(100000)
	canvas, _ = paintAt(state, gfx.Size{Width: 1200, Height: 1100})
	if _, ok := hitByID(canvas, hitDialogRawNTLM); !ok {
		t.Fatal("an RDP host was not offered the CredSSP raw NTLM mode")
	}
	state.Click(hitDialogRawNTLM)
	if !state.editor.rawNTLM {
		t.Fatal("the raw NTLM switch did not turn on")
	}
	state.editor.form.scrollTo(0)
	paintAt(state, gfx.Size{Width: 1200, Height: 1100})
	typeInto(state, hitDialogLabel, "Raw NTLM")
	typeInto(state, hitDialogAddress, "raw.example.com")
	typeInto(state, hitDialogUser, `CORP\alice`)
	state.Click(hitDialogSubmit)
	if state.modal != modalNone || state.dialogError != "" {
		t.Fatalf("submit: modal=%d error=%q", state.modal, state.dialogError)
	}
	index := state.hostIndexByEndpoint(Host{Protocol: protocolRDP, Address: "raw.example.com", User: `CORP\alice`, Port: 3389})
	if index < 0 {
		t.Fatal("the RDP host was not added")
	}
	host := state.hosts[index]
	if !host.RawNTLM {
		t.Fatal("the raw NTLM switch was not saved with the host")
	}
	var restored Host
	if !restored.applyTransport(host.transport()) || !restored.RawNTLM {
		t.Fatalf("restored = %+v", restored)
	}
}

// A TLS handshake failure offers the legacy-suite retry: the click turns the
// host's switch on, saves it, and dials again.
func TestRDPTLSFailureOffersLegacyTLSRetry(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.options.Invalidate = func() {}
	state.connectionReconnect = reconnectOff
	var mu sync.Mutex
	var opened []desktopRequest
	state.dialDesktop = func(_ context.Context, request desktopRequest) (desktop.Session, error) {
		mu.Lock()
		opened = append(opened, request)
		first := len(opened) == 1
		mu.Unlock()
		if first {
			return nil, fmt.Errorf("%w: EOF", rdpdesktop.ErrTLSFailed)
		}
		return newPictureOnly(), nil
	}
	host := addStreamHost(state, Host{Label: "Win", Address: "win.example.com", User: "alice", Protocol: protocolRDP})
	openHost(state)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	waitUntil(t, state, "the TLS failure", func() bool { return session.phase == sshconn.PhaseFailed })
	canvas, _ := paintAt(state, gfx.Size{Width: 1200, Height: 800})
	if _, ok := hitByID(canvas, hitConnLegacyTLS); !ok {
		t.Fatal("a TLS failure did not offer the legacy retry")
	}
	if _, ok := hitByID(canvas, hitConnRetry); !ok {
		t.Fatal("a TLS failure lost the plain retry")
	}

	state.Click(hitConnLegacyTLS)
	waitUntil(t, state, "the second dial", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(opened) == 2
	})
	mu.Lock()
	second := opened[1]
	mu.Unlock()
	if !second.Host.LegacyTLS {
		t.Fatal("the second dial did not allow legacy TLS")
	}
	index := state.hostIndex(host.ID)
	if index < 0 || !state.hosts[index].LegacyTLS {
		t.Fatalf("the host was not saved with legacy TLS: %+v", state.hosts)
	}
	if !session.host.LegacyTLS {
		t.Fatal("the session kept the host without legacy TLS")
	}
}

// The legacy retry is only for a failed RDP TLS handshake that has not already
// allowed the suites; other failures keep the plain retry.
func TestLegacyTLSRetryOnlyForAnRDPTLSFailure(t *testing.T) {
	tlsFailure := fmt.Errorf("%w: EOF", rdpdesktop.ErrTLSFailed)
	tests := []struct {
		name   string
		host   Host
		err    error
		wanted bool
	}{
		{"RDP TLS failure", Host{Protocol: protocolRDP}, tlsFailure, true},
		{"RDP TLS failure with legacy allowed", Host{Protocol: protocolRDP, LegacyTLS: true}, tlsFailure, false},
		{"RDP TLS failure with standard security", Host{Protocol: protocolRDP, StandardSecurity: true}, tlsFailure, false},
		{"RDP other failure", Host{Protocol: protocolRDP}, errors.New("connection reset"), false},
		{"VNC with a TLS error", Host{Protocol: protocolVNC}, tlsFailure, false},
	}
	state := &State{}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			session := &Session{host: test.host, err: test.err, phase: sshconn.PhaseFailed}
			if got := state.offersLegacyTLSRetry(session); got != test.wanted {
				t.Fatalf("offersLegacyTLSRetry = %v, want %v", got, test.wanted)
			}
		})
	}
}

// A server that offers only standard RDP security says why on the failure page
// and offers to connect with it: the click saves the host's fallback (TLS is
// still asked for first) and dials again.
func TestRDPStandardSecurityOnlyOffersStandardSecurityRetry(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.options.Invalidate = func() {}
	state.connectionReconnect = reconnectOff
	var mu sync.Mutex
	var opened []desktopRequest
	state.dialDesktop = func(_ context.Context, request desktopRequest) (desktop.Session, error) {
		mu.Lock()
		opened = append(opened, request)
		first := len(opened) == 1
		mu.Unlock()
		if first {
			return nil, fmt.Errorf("protocol negotiation failed: %w", rdpdesktop.ErrStandardSecurityOnly)
		}
		return newPictureOnly(), nil
	}
	host := addStreamHost(state, Host{Label: "xrdp", Address: "xrdp.example.com", User: "alice", Protocol: protocolRDP})
	openHost(state)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	waitUntil(t, state, "the negotiation failure", func() bool { return session.phase == sshconn.PhaseFailed })
	if got := state.failureLine(session); got != state.messages.ConnStandardSecurityOnly {
		t.Fatalf("failure line = %q, want the standard security explanation", got)
	}
	canvas, _ := paintAt(state, gfx.Size{Width: 1200, Height: 800})
	if _, ok := hitByID(canvas, hitConnStandardSecurity); !ok {
		t.Fatal("a standard-only server did not offer to connect with standard security")
	}
	if _, ok := hitByID(canvas, hitConnLegacyTLS); ok {
		t.Fatal("a standard-only server offered the legacy TLS retry")
	}
	if _, ok := hitByID(canvas, hitConnRetry); !ok {
		t.Fatal("a standard-only server lost the plain retry")
	}

	state.Click(hitConnStandardSecurity)
	waitUntil(t, state, "the second dial", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(opened) == 2
	})
	mu.Lock()
	second := opened[1]
	mu.Unlock()
	if !second.Host.StandardFallback || second.Host.StandardSecurity {
		t.Fatalf("the second dial is %+v, want the fallback and not standard security alone", second.Host)
	}
	index := state.hostIndex(host.ID)
	if index < 0 || !state.hosts[index].StandardFallback {
		t.Fatalf("the host was not saved with the fallback: %+v", state.hosts)
	}
	var restored Host
	if !restored.applyTransport(state.hosts[index].transport()) || !restored.StandardFallback {
		t.Fatalf("restored = %+v", restored)
	}
}

// The standard security action is only for an RDP server that offers nothing
// else, on a host that allowed neither standard security nor asked for TLS only.
func TestStandardSecurityRetryOnlyForAStandardOnlyServer(t *testing.T) {
	standardOnly := fmt.Errorf("protocol negotiation failed: %w", rdpdesktop.ErrStandardSecurityOnly)
	tests := []struct {
		name   string
		host   Host
		err    error
		wanted bool
	}{
		{"standard-only server", Host{Protocol: protocolRDP}, standardOnly, true},
		{"standard security chosen", Host{Protocol: protocolRDP, StandardSecurity: true}, standardOnly, false},
		{"fallback already allowed", Host{Protocol: protocolRDP, StandardFallback: true}, standardOnly, false},
		{"TLS only host", Host{Protocol: protocolRDP, TLSOnly: true}, standardOnly, false},
		{"TLS failure", Host{Protocol: protocolRDP}, fmt.Errorf("%w: EOF", rdpdesktop.ErrTLSFailed), false},
		{"VNC", Host{Protocol: protocolVNC}, standardOnly, false},
	}
	state := &State{}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			session := &Session{host: test.host, err: test.err, phase: sshconn.PhaseFailed}
			if got := state.offersStandardSecurityRetry(session); got != test.wanted {
				t.Fatalf("offersStandardSecurityRetry = %v, want %v", got, test.wanted)
			}
		})
	}
}

// Typing a saved host's address and port in the search box opens that host,
// even when it is a remote desktop: its card prints the address without an
// ssh:// scheme, and a typed endpoint used to become an SSH connection to the
// desktop port.
func TestTypingASavedRemoteDesktopEndpointOpensThatHost(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	state.options.Invalidate = func() {}
	state.connectionReconnect = reconnectOff
	opened := make(chan desktopRequest, 1)
	state.dialDesktop = func(_ context.Context, request desktopRequest) (desktop.Session, error) {
		opened <- request
		return nil, errors.New("no server in a unit test")
	}
	host := addStreamHost(state, Host{Label: "Win", Address: "win.example.com", User: "alice", Protocol: protocolRDP})
	state.search.Insert("win.example.com:3389")
	state.connectTyped()
	waitUntil(t, state, "the desktop opener", func() bool { return len(opened) == 1 })
	request := <-opened
	if request.Host.ID != host.ID || request.Host.Protocol != protocolRDP || request.Host.User != "alice" {
		t.Fatalf("typed endpoint opened %+v, want the saved RDP host %+v", request.Host, host)
	}
	if len(world.configs) != 0 {
		t.Fatalf("typed endpoint dialed SSH: %+v", world.configs)
	}
}

// A target that says ssh:// means SSH even when a saved remote desktop sits at
// the same address and port.
func TestTypingAnSSHLinkNeverOpensASavedRemoteDesktop(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	state.options.Invalidate = func() {}
	state.connectionReconnect = reconnectOff
	opened := make(chan desktopRequest, 1)
	state.dialDesktop = func(_ context.Context, request desktopRequest) (desktop.Session, error) {
		opened <- request
		return nil, errors.New("unexpected desktop")
	}
	addStreamHost(state, Host{Label: "Win", Address: "win.example.com", User: "alice", Protocol: protocolRDP})
	state.search.Insert("ssh://win.example.com:3389")
	state.connectTyped()
	waitUntil(t, state, "the SSH dial", func() bool { return len(world.configs) == 1 })
	if config := world.configs[0]; config.Host != "win.example.com" || config.Port != 3389 {
		t.Fatalf("dialed %+v", config)
	}
	if len(opened) != 0 {
		t.Fatal("an ssh:// link opened the saved RDP host")
	}
}

// A desktop link names the server, not the Windows account: without one the
// command says what is missing instead of opening a logon that cannot succeed.
func TestTypingARemoteDesktopLinkWithoutAnAccountAsksForOne(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	state.options.Invalidate = func() {}
	before := len(state.sessions)
	state.search.Insert("rdp://win.example.com")
	state.connectTyped()
	if len(state.sessions) != before || len(world.configs) != 0 {
		t.Fatalf("an RDP link without an account opened %d sessions and dialed %d connections", len(state.sessions)-before, len(world.configs))
	}
}

// A desktop link that names only the server opens the saved host there: the
// host carries the Windows account the link leaves out.
func TestTypingARemoteDesktopLinkOpensTheSavedHostThere(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.options.Invalidate = func() {}
	state.connectionReconnect = reconnectOff
	opened := make(chan desktopRequest, 1)
	state.dialDesktop = func(_ context.Context, request desktopRequest) (desktop.Session, error) {
		opened <- request
		return nil, errors.New("no server in a unit test")
	}
	host := addStreamHost(state, Host{Label: "Win", Address: "win.example.com", User: "alice", Protocol: protocolRDP})
	state.search.Insert("rdp://win.example.com")
	state.connectTyped()
	waitUntil(t, state, "the desktop opener", func() bool { return len(opened) == 1 })
	if request := <-opened; request.Host.ID != host.ID || request.Host.User != "alice" {
		t.Fatalf("opened %+v, want the saved RDP host %+v", request.Host, host)
	}
}

// Remote audio is an RDP-only switch and is on unless the host turns it off:
// the zero value of the saved record means sound plays, so old hosts keep it.
func TestRDPRemoteAudioIsAnRDPOnlySwitch(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openHostDialog()
	state.editor.setProtocol(protocolVNC)
	canvas, _ := paintAt(state, gfx.Size{Width: 1200, Height: 1100})
	if _, ok := hitByID(canvas, hitDialogRemoteAudio); ok {
		t.Fatal("a VNC host was offered remote audio")
	}

	// A new RDP host plays the server's sound.
	state.editor.setProtocol(protocolRDP)
	canvas, _ = paintAt(state, gfx.Size{Width: 1200, Height: 1100})
	if _, ok := hitByID(canvas, hitDialogRemoteAudio); !ok {
		t.Fatal("an RDP host was not offered remote audio")
	}
	typeInto(state, hitDialogLabel, "Loud")
	typeInto(state, hitDialogAddress, "loud.example.com")
	typeInto(state, hitDialogUser, `CORP\alice`)
	state.Click(hitDialogSubmit)
	if state.modal != modalNone || state.dialogError != "" {
		t.Fatalf("submit: modal=%d error=%q", state.modal, state.dialogError)
	}
	index := state.hostIndexByEndpoint(Host{Protocol: protocolRDP, Address: "loud.example.com", User: `CORP\alice`, Port: 3389})
	if index < 0 {
		t.Fatal("the RDP host was not added")
	}
	if loud := state.hosts[index]; loud.NoAudio {
		t.Fatal("a new RDP host was muted by default")
	} else {
		var restored Host
		if !restored.applyTransport(loud.transport()) || restored.NoAudio {
			t.Fatalf("restored = %+v", restored)
		}
	}

	// Turning it off is saved with the host.
	state.openHostDialog()
	state.editor.setProtocol(protocolRDP)
	canvas, _ = paintAt(state, gfx.Size{Width: 1200, Height: 1100})
	state.Click(hitDialogRemoteAudio)
	typeInto(state, hitDialogLabel, "Quiet")
	typeInto(state, hitDialogAddress, "quiet.example.com")
	typeInto(state, hitDialogUser, `CORP\alice`)
	state.Click(hitDialogSubmit)
	if state.modal != modalNone || state.dialogError != "" {
		t.Fatalf("submit: modal=%d error=%q", state.modal, state.dialogError)
	}
	index = state.hostIndexByEndpoint(Host{Protocol: protocolRDP, Address: "quiet.example.com", User: `CORP\alice`, Port: 3389})
	if index < 0 {
		t.Fatal("the quiet RDP host was not added")
	}
	quiet := state.hosts[index]
	if !quiet.NoAudio {
		t.Fatal("the remote audio switch was not saved with the host")
	}
	var restored Host
	if !restored.applyTransport(quiet.transport()) || !restored.NoAudio {
		t.Fatalf("restored = %+v", restored)
	}
}

// A new remote desktop shares its clipboard by default, as the Windows remote
// desktop client's local clipboard redirect does: both VNC and RDP offer the
// switch, checked, and turning it off is saved with the host.
func TestNewDesktopSharesClipboardByDefault(t *testing.T) {
	for _, test := range []struct {
		name     string
		protocol hostProtocol
	}{
		{"VNC", protocolVNC},
		{"RDP", protocolRDP},
	} {
		t.Run(test.name, func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			state.openHostDialog()
			state.editor.setProtocol(test.protocol)
			if !state.editor.clipboard {
				t.Fatalf("%v: a new host does not share its clipboard by default", test.protocol)
			}
			_, _ = paintAt(state, gfx.Size{Width: 1200, Height: 1100})
			state.editor.form.scrollTo(100000)
			canvas, _ := paintAt(state, gfx.Size{Width: 1200, Height: 1100})
			hit, ok := hitByID(canvas, hitDialogClipboard)
			if !ok {
				t.Fatalf("%v: the clipboard switch was not painted", test.protocol)
			}
			if !hit.Checked {
				t.Fatalf("%v: the clipboard switch is not checked by default", test.protocol)
			}

			// The default is what the new host is saved with and reloaded as.
			host := state.editor.host(1)
			if !host.Clipboard {
				t.Fatalf("%v: the formed host does not share its clipboard", test.protocol)
			}
			host.finish()
			var restored Host
			if !restored.applyTransport(host.transport()) || !restored.Clipboard {
				t.Fatalf("%v: restored clipboard = %v, want sharing", test.protocol, restored.Clipboard)
			}
		})
	}

	// Turning sharing off is saved with the host, not reset to the default.
	state := newTestState(t, testOptions(t))
	state.openHostDialog()
	state.editor.setProtocol(protocolRDP)
	state.editor.clipboard = false
	host := state.editor.host(2)
	host.finish()
	var restored Host
	if !restored.applyTransport(host.transport()) || restored.Clipboard {
		t.Fatalf("restored clipboard = %v, want it off", restored.Clipboard)
	}
}

// Microphone forwarding is an RDP-only switch and is off by default:
// existing hosts keep it off until turned on.
func TestRDPMicrophoneIsAnRDPOnlySwitch(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openHostDialog()
	state.editor.setProtocol(protocolVNC)
	canvas, _ := paintAt(state, gfx.Size{Width: 1200, Height: 1100})
	if _, ok := hitByID(canvas, hitDialogMicrophone); ok {
		t.Fatal("a VNC host was offered microphone forwarding")
	}

	// A new RDP host leaves microphone forwarding off by default.
	state.editor.setProtocol(protocolRDP)
	canvas, _ = paintAt(state, gfx.Size{Width: 1200, Height: 1100})
	if _, ok := hitByID(canvas, hitDialogMicrophone); !ok {
		t.Fatal("an RDP host was not offered microphone forwarding")
	}
	typeInto(state, hitDialogLabel, "MutedMic")
	typeInto(state, hitDialogAddress, "muted-mic.example.com")
	typeInto(state, hitDialogUser, `CORP\alice`)
	state.Click(hitDialogSubmit)
	if state.modal != modalNone || state.dialogError != "" {
		t.Fatalf("submit: modal=%d error=%q", state.modal, state.dialogError)
	}
	index := state.hostIndexByEndpoint(Host{Protocol: protocolRDP, Address: "muted-mic.example.com", User: `CORP\alice`, Port: 3389})
	if index < 0 {
		t.Fatal("the RDP host was not added")
	}
	if muted := state.hosts[index]; muted.Microphone {
		t.Fatal("a new RDP host had microphone forwarding enabled by default")
	} else {
		var restored Host
		if !restored.applyTransport(muted.transport()) || restored.Microphone {
			t.Fatalf("restored = %+v", restored)
		}
	}

	// Turning it on is saved with the host and survives incremental persistence.
	state.openHostDialog()
	state.editor.setProtocol(protocolRDP)
	canvas, _ = paintAt(state, gfx.Size{Width: 1200, Height: 1100})
	state.Click(hitDialogMicrophone)
	typeInto(state, hitDialogLabel, "LiveMic")
	typeInto(state, hitDialogAddress, "live-mic.example.com")
	typeInto(state, hitDialogUser, `CORP\alice`)
	state.Click(hitDialogSubmit)
	if state.modal != modalNone || state.dialogError != "" {
		t.Fatalf("submit: modal=%d error=%q", state.modal, state.dialogError)
	}
	index = state.hostIndexByEndpoint(Host{Protocol: protocolRDP, Address: "live-mic.example.com", User: `CORP\alice`, Port: 3389})
	if index < 0 {
		t.Fatal("the microphone RDP host was not added")
	}
	live := state.hosts[index]
	if !live.Microphone {
		t.Fatal("the microphone switch was not saved with the host")
	}
	var restored Host
	if !restored.applyTransport(live.transport()) || !restored.Microphone {
		t.Fatalf("restored = %+v", restored)
	}
}

// Using all monitors is an RDP-only switch, off by default, saved with the host.
func TestRDPAllMonitorsIsAnRDPOnlySwitchSavedWithTheHost(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openHostDialog()
	state.editor.setProtocol(protocolVNC)
	canvas, _ := paintAt(state, gfx.Size{Width: 1200, Height: 1100})
	if _, ok := hitByID(canvas, hitDialogAllMonitors); ok {
		t.Fatal("a VNC host was offered all monitors")
	}
	state.editor.setProtocol(protocolRDP)
	canvas, _ = paintAt(state, gfx.Size{Width: 1200, Height: 1100})
	if _, ok := hitByID(canvas, hitDialogAllMonitors); !ok {
		t.Fatal("an RDP host was not offered all monitors")
	}
	if state.editor.allMonitors {
		t.Fatal("a new RDP host uses all monitors by default")
	}
	state.Click(hitDialogAllMonitors)
	typeInto(state, hitDialogLabel, "Wide")
	typeInto(state, hitDialogAddress, "wide.example.com")
	typeInto(state, hitDialogUser, `CORP\alice`)
	state.Click(hitDialogSubmit)
	if state.modal != modalNone || state.dialogError != "" {
		t.Fatalf("submit: modal=%d error=%q", state.modal, state.dialogError)
	}
	index := state.hostIndexByEndpoint(Host{Protocol: protocolRDP, Address: "wide.example.com", User: `CORP\alice`, Port: 3389})
	if index < 0 || !state.hosts[index].AllMonitors {
		t.Fatal("the all monitors switch was not saved with the host")
	}
	var restored Host
	if !restored.applyTransport(state.hosts[index].transport()) || !restored.AllMonitors {
		t.Fatalf("restored = %+v", restored)
	}
}

// rdpPasswordState opens an RDP host whose server asks for the certificate
// and then the password, in the order the real handshake does, and accepts
// whatever password it is given.
func rdpPasswordState(t *testing.T) (*State, *Session, Host) {
	t.Helper()
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.options.Invalidate = func() {}
	state.connectionReconnect = reconnectOff
	state.dialDesktop = func(_ context.Context, request desktopRequest) (desktop.Session, error) {
		if err := request.Verify("win.example.com:3389", []byte("certificate")); err != nil {
			return nil, err
		}
		if _, err := request.Ask(); err != nil {
			return nil, err
		}
		return newPictureOnly(), nil
	}
	host := addStreamHost(state, Host{Label: "Win", Address: "win.example.com", User: "administrator", Protocol: protocolRDP})
	openHost(state)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	return state, session, host
}

func TestRDPPasswordSavedAtThePromptAnswersTheNextConnection(t *testing.T) {
	state, session, host := rdpPasswordState(t)
	waitUntil(t, state, "the certificate question", func() bool { return state.modal == modalHostKey })
	state.Click(hitHostKeyTrust)
	waitUntil(t, state, "the password question", func() bool { return state.modal == modalPassword })
	state.secrets.save = true
	state.passwordFields[0].Insert("hunter2")
	state.submitPassword()
	waitUntil(t, state, "the picture", func() bool { return session.phase == sshconn.PhaseConnected })
	name := hostSecretName(host.CatalogID, hostPasswordPart)
	waitUntil(t, state, "the saved password", func() bool {
		_, found, err := state.secrets.vault.Get(name)
		return err == nil && found
	})
	if value, _, _ := state.secrets.vault.Get(name); value != "hunter2" {
		t.Fatalf("saved %q", value)
	}
	// The save is answered where the user can see it: the main window does not
	// paint state.status.
	if len(state.fileNotices.items) == 0 {
		t.Fatal("saving the password told the user nothing they can see")
	}
	// The next connection to the host answers its own password question.
	state.closeSession(session.ID)
	openHost(state)
	again, _ := state.sessionByIDPointer(state.activeSessionID)
	waitUntil(t, state, "the second connection", func() bool {
		return state.modal == modalPassword || again.phase == sshconn.PhaseConnected
	})
	if state.modal == modalPassword {
		t.Fatal("the saved RDP password was asked for again")
	}
}

func TestDesktopKeepAliveConfig(t *testing.T) {
	if got := desktopKeepAliveConfig(0); got.Interval != 0 || got.CountMax != nil {
		t.Fatalf("desktopKeepAliveConfig(0) = %+v, want disabled", got)
	}
	got30 := desktopKeepAliveConfig(30 * time.Second)
	if got30.Interval != 30*time.Second || got30.Timeout != 5*time.Second || got30.CountMax == nil || *got30.CountMax != 3 {
		t.Fatalf("desktopKeepAliveConfig(30s) = %+v", got30)
	}
	got3 := desktopKeepAliveConfig(3 * time.Second)
	if got3.Interval != 3*time.Second || got3.Timeout != 3*time.Second || got3.CountMax == nil || *got3.CountMax != 3 {
		t.Fatalf("desktopKeepAliveConfig(3s) = %+v", got3)
	}
}

func TestNewDesktopConnPropagatesKeepAlive(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.connectionKeepAlive = 30 * time.Second
	captured := make(chan time.Duration, 1)
	state.dialDesktop = func(_ context.Context, request desktopRequest) (desktop.Session, error) {
		captured <- request.KeepAlive
		return newPictureOnly(), nil
	}
	addStreamHost(state, Host{Label: "Win", Address: "win.example.com", User: "administrator", Protocol: protocolRDP})
	openHost(state)
	select {
	case got := <-captured:
		if got != 30*time.Second {
			t.Fatalf("request.KeepAlive = %v, want 30s", got)
		}
	case <-time.After(time.Second):
		t.Fatal("dialDesktop was not called")
	}
}

// H.264 is on by default and an RDP-only switch: turning it off is saved with
// the host, and a VNC host is never offered it.
func TestRDPH264IsAnRDPOnlySwitchThatIsOnByDefault(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openHostDialog()
	state.editor.setProtocol(protocolVNC)
	canvas, _ := paintAt(state, gfx.Size{Width: 1200, Height: 1100})
	for _, control := range []gfx.ID{hitDialogH264, hitDialogH264Help} {
		if _, ok := hitByID(canvas, control); ok {
			t.Fatal("a VNC host was offered the H.264 switch")
		}
	}
	state.editor.setProtocol(protocolRDP)
	paintAt(state, gfx.Size{Width: 1200, Height: 1100})
	state.editor.form.scrollTo(100000)
	canvas, _ = paintAt(state, gfx.Size{Width: 1200, Height: 1100})
	if _, ok := hitByID(canvas, hitDialogH264); !ok {
		t.Fatal("an RDP host was not offered the H.264 switch")
	}
	if state.editor.noH264 {
		t.Fatal("H.264 starts off")
	}
	state.Click(hitDialogH264)
	if !state.editor.noH264 {
		t.Fatal("the H.264 switch did not turn it off")
	}
	state.editor.form.scrollTo(0)
	paintAt(state, gfx.Size{Width: 1200, Height: 1100})
	typeInto(state, hitDialogLabel, "No H264")
	typeInto(state, hitDialogAddress, "noh264.example.com")
	typeInto(state, hitDialogUser, `CORP\alice`)
	state.Click(hitDialogSubmit)
	if state.modal != modalNone || state.dialogError != "" {
		t.Fatalf("submit: modal=%d error=%q", state.modal, state.dialogError)
	}
	index := state.hostIndexByEndpoint(Host{Protocol: protocolRDP, Address: "noh264.example.com", User: `CORP\alice`, Port: 3389})
	if index < 0 {
		t.Fatal("the RDP host was not added")
	}
	host := state.hosts[index]
	if !host.NoH264 {
		t.Fatal("turning H.264 off was not saved with the host")
	}
	var restored Host
	if !restored.applyTransport(host.transport()) || !restored.NoH264 {
		t.Fatalf("restored = %+v", restored)
	}
}

// An edit keeps the standard security fallback the failure page saved, and
// the TLS-only switch, which asks for no fallback, clears it.
func TestEditorKeepsTheStandardSecurityFallback(t *testing.T) {
	state := newTestState(t, testOptions(t))
	host := Host{Label: "xrdp", Address: "xrdp.example.com", Port: 3389, Protocol: protocolRDP, StandardFallback: true}
	state.editor.load(host)
	if edited := state.editor.host(1); !edited.StandardFallback {
		t.Fatalf("an edit dropped the fallback: %+v", edited)
	}
	state.editor.load(host)
	state.editor.tlsOnly = true
	if edited := state.editor.host(1); edited.StandardFallback {
		t.Fatal("a TLS-only host kept the standard security fallback")
	}
	state.editor.reset()
	if state.editor.standardFallback {
		t.Fatal("a new host starts with the fallback")
	}
}

// The host form shows the fallback, so a host that allowed it can turn it off;
// TLS only, which asks for no fallback, and the fallback turn each other off.
func TestHostFormTogglesTheStandardSecurityFallback(t *testing.T) {
	state := newTestState(t, testOptions(t))
	clickHostAction(state, hitAddHost)
	state.editor.load(Host{Label: "xrdp", Address: "xrdp.example.com", Port: 3389, Protocol: protocolRDP, StandardFallback: true})
	state.editor.advancedOpen = true
	canvas, _ := paintAt(state, gfx.Size{Width: 1200, Height: 2400})
	if _, ok := hitByID(canvas, hitDialogStandardFallback); !ok {
		t.Fatal("the RDP host form has no box for the standard security fallback")
	}
	state.clickHostProtocol(hitDialogStandardFallback)
	if state.editor.host(1).StandardFallback {
		t.Fatal("unchecking the box kept the fallback")
	}
	state.clickHostProtocol(hitDialogStandardFallback)
	state.clickHostProtocol(hitDialogTLSOnly)
	if state.editor.standardFallback || !state.editor.tlsOnly {
		t.Fatal("TLS only did not turn the fallback off")
	}
	state.clickHostProtocol(hitDialogStandardFallback)
	if !state.editor.standardFallback || state.editor.tlsOnly {
		t.Fatal("the fallback did not turn TLS only off")
	}
}

// A TLS-only host is not offered standard security, so its failure line is
// the server's refusal rather than the explanation of an action it lacks.
func TestTLSOnlyHostKeepsTheRawStandardOnlyError(t *testing.T) {
	err := fmt.Errorf("protocol negotiation failed: %w", rdpdesktop.ErrStandardSecurityOnly)
	state := &State{messages: i18n.For(i18n.English)}
	session := &Session{host: Host{Protocol: protocolRDP, TLSOnly: true}, err: err, phase: sshconn.PhaseFailed}
	if got := state.failureLine(session); got != err.Error() {
		t.Fatalf("failure line = %q, want the raw error", got)
	}
}
