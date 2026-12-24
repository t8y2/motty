package workbench

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"golang.org/x/crypto/ssh"
	"motty/internal/ai/gate"
	"motty/internal/ai/mcp"
	"motty/internal/i18n"
	"motty/internal/sshconn"
)

type testBastion struct {
	logins, shells, dials atomic.Int32
	server                *agentServer
	state                 *State
	hub                   *AIHub
}

func newTestBastion(t *testing.T) *testBastion {
	t.Helper()
	b := &testBastion{}
	challenge := func(_ ssh.ConnMetadata, ask ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
		b.logins.Add(1)
		answers, err := ask("", "", []string{"Password: ", "Verification code: "}, []bool{false, false})
		if err != nil || len(answers) != 2 || answers[0] != "test-password" || answers[1] != "123456" {
			return nil, fmt.Errorf("wrong test answer")
		}
		return nil, nil
	}
	shellHandler := func(ch ssh.Channel) {
		n := b.shells.Add(1)
		fmt.Fprintf(ch, "Bastion %d\r\nOpt> ", n)
		reader := bufio.NewReader(ch)
		for {
			line, err := reader.ReadString('\r')
			if err != nil {
				return
			}
			fmt.Fprintf(ch, "\r\npty-%d@%s$ ", n, strings.TrimSuffix(line, "\r"))
		}
	}
	server := startAgentServerWith(t, challenge, shellHandler)
	h := Host{ID: 7, CatalogID: "bastion", Label: "Bastion", Address: "127.0.0.1", Port: server.port, User: "ops", InteractiveOnly: true}
	options := Options{KnownHostsPath: filepath.Join(t.TempDir(), "known_hosts"), Invalidate: func() {}, Dial: func(config sshconn.Config) Connection {
		b.dials.Add(1)
		return realConn{sshconn.Dial(config)}
	}}
	s := &State{
		options: options.withDefaults(), messages: i18n.For(i18n.English), nextSessionID: 1,
		shareConnections: shareConnectionsOn, terminalScrollback: 1000, terminalFontSize: termFontSize,
		notes: notesUI{noteDraft: &noteDraft{}},
	}
	s.viewport = gfx.Size{Width: 1200, Height: 800}
	s.cellWidth, s.cellHeight = 8, 16
	s.connectionTimeout = 3 * time.Second
	s.hosts = []Host{h}
	s.agentHosts = map[string]bool{h.CatalogID: true}
	s.ai.backend = &aiBackend{state: s}
	s.ai.inbox = &aiInbox{}
	source := s.newHostSession(h)
	t.Cleanup(func() {
		for !s.closed && len(s.sessions) > 0 {
			s.closeSession(s.sessions[0].ID)
		}
	})
	waitUntil(t, s, "host key", func() bool { return source.phase == sshconn.PhaseHostKeyPrompt })
	source.conn.TrustHostKey(false)
	waitUntil(t, s, "manual login", func() bool { return source.phase == sshconn.PhasePasswordPrompt })
	source.conn.SubmitAnswers([]string{"test-password", "123456"})
	waitUntil(t, s, "bastion", func() bool { return strings.Contains(screenText(s, 0), "Opt>") })
	s.closeModal()
	// Saving a login command after the manual login must not make the new
	// PTYs select an asset before the client gets to read their menus.
	s.hosts[0].LoginCommand = "unexpected-selection"
	source.host = s.hosts[0]
	hub := &AIHub{windows: []*hubWindow{{id: 1, state: s}}, mode: gate.ModeAllowAll, calls: t.Context()}
	b.server, b.state, b.hub = server, s, hub
	return b
}

// Exercise real HTTP, SSH authentication, PTYs and the desktop tab model
// without opening a native window or a profile database.
func TestDesktopMCPDuplicateBastion(t *testing.T) {
	bastion := newTestBastion(t)
	s, hub, server := bastion.state, bastion.hub, bastion.server
	token := strings.Repeat("x", mcp.MinTokenLen)
	endpoint, err := mcp.New(mcp.Config{Token: token, Tools: hub.catalog(hub.mode), Dispatch: hub.dispatch})
	if err != nil {
		t.Fatal(err)
	}
	defer endpoint.Shutdown(context.Background())
	httpServer := httptest.NewServer(endpoint.Handler())
	defer httpServer.Close()
	post := desktopHTTPPost(t, s, httpServer.URL+"/mcp", token)
	const initialize = `{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"bastion","version":"1"}}`
	init := post("", "initialize", initialize)
	if init.sid == "" {
		t.Fatal("no MCP session")
	}
	call := func(name, args string) string {
		t.Helper()
		res := post(init.sid, "tools/call", fmt.Sprintf(`{"name":%q,"arguments":%s}`, name, args))
		if res.isError {
			t.Fatalf("%s: %s", name, res.text)
		}
		return res.text
	}
	original := hubHandle(1, sessionHandle(s.sessions[0].ID))
	duplicate := func() string {
		t.Helper()
		result := call("terminal_duplicate", fmt.Sprintf(`{"session":%q}`, original))
		var copy desktopSessionStatus
		if json.Unmarshal([]byte(result), &copy) != nil || copy.Status != "opened" || copy.SessionID == "" || copy.SessionID == original {
			t.Fatalf("duplicate: %s", result)
		}
		return copy.SessionID
	}
	if list := call("list_sessions", "{}"); !strings.Contains(list, original) {
		t.Fatal(list)
	}
	read := func(id, want string) {
		t.Helper()
		var text string
		waitUntil(t, s, "screen "+want, func() bool {
			text = call("terminal_read", fmt.Sprintf(`{"session":%q}`, id))
			return strings.Contains(text, want)
		})
		t.Logf("%s %q", id, text)
	}
	// The server starts each menu in its own goroutine. Wait for the
	// first one to identify itself before asking for another.
	a := duplicate()
	read(a, "Bastion 2")
	b := duplicate()
	read(b, "Bastion 3")
	for _, tab := range s.sessions[1:] {
		if tab.sharedFrom != s.sessions[0].ID || tab.term.initializing() || tab.host.LoginCommand != "unexpected-selection" {
			t.Fatal("copy changed the saved host, started login automation or borrowed the wrong connection")
		}
	}
	// A fourth session exceeds the simulated server's capacity. No new
	// connection, stray tab or premature success is allowed.
	server.refuseSession.Store(true)
	refused := post(init.sid, "tools/call", fmt.Sprintf(`{"name":"terminal_duplicate","arguments":{"session":%q}}`, original))
	if !refused.isError || !strings.Contains(refused.text, "refused") {
		t.Fatalf("channel refusal: %+v", refused)
	}
	t.Logf("fourth channel: %s", refused.text)
	server.refuseSession.Store(false)
	list := call("list_sessions", "{}")
	if a == b || len(s.workspaceTabs) != 3 || !strings.Contains(list, a) || !strings.Contains(list, b) {
		t.Fatal(list)
	}
	call("terminal_send", fmt.Sprintf(`{"session":%q,"data":"web-01","enter":true}`, a))
	s.activateWorkspace(s.workspaceTabs[0].ID)
	if s.activeSessionID != s.sessions[0].ID {
		t.Fatal("did not switch to source tab")
	}
	call("terminal_send", fmt.Sprintf(`{"session":%q,"data":"db-02","enter":true}`, b))
	read(a, "pty-2@web-01")
	read(b, "pty-3@db-02")
	other := post("", "initialize", initialize)
	if other.sid == "" || other.sid == init.sid {
		t.Fatal("missing second client")
	}
	for _, trial := range []struct{ sid, id string }{{other.sid, a}, {init.sid, original}} {
		rejected := post(trial.sid, "tools/call", fmt.Sprintf(`{"name":"session_close","arguments":{"session_id":%q}}`, trial.id))
		if !rejected.isError {
			t.Fatal("closed a tab created by someone else")
		}
	}
	call("session_close", fmt.Sprintf(`{"session_id":%q}`, a))
	call("terminal_send", fmt.Sprintf(`{"session":%q,"data":"still-live","enter":true}`, b))
	read(b, "pty-3@still-live")
	if text := call("terminal_read", fmt.Sprintf(`{"session":%q}`, original)); text != "Bastion 1\nOpt>" {
		t.Fatalf("source changed: %q", text)
	}
	conns, live := server.counts()
	t.Logf("dials=%d auth=%d connections=%d live=%d shells=%d remaining tabs=%d", bastion.dials.Load(), bastion.logins.Load(), conns, live, bastion.shells.Load(), len(s.workspaceTabs))
	if bastion.dials.Load() != 1 || bastion.logins.Load() != 1 || conns != 1 || live != 1 || bastion.shells.Load() != 3 || len(s.workspaceTabs) != 2 {
		t.Fatal("unexpected connection or tab count")
	}
}

func TestDesktopMCPDuplicateGuards(t *testing.T) {
	const valid = `{"session":"w1:2"}`
	for _, tc := range []struct {
		name, args string
		change     func(*AIHub, *State)
	}{
		{"missing", `{}`, nil},
		{"incomplete", `{"session":"w1:"}`, nil},
		{"local id", `{"session":"2"}`, nil},
		{"missing tab", `{"session":"w1:99"}`, nil},
		{"extra argument", `{"session":"w1:2","share_connection":false}`, nil},
		{"observe", valid, func(h *AIHub, _ *State) { h.mode = gate.ModeObserve }},
		{"unauthorized", valid, func(_ *AIHub, s *State) { s.agentHosts = nil }},
		{"disabled", valid, func(_ *AIHub, s *State) { s.shareConnections = shareConnectionsOff }},
		{"disconnected", valid, func(_ *AIHub, s *State) { s.sessions[1].disconnected = true }},
		{"changed endpoint", valid, func(_ *AIHub, s *State) { s.hosts[0].Address = "other.test" }},
		{"pending split", valid, func(_ *AIHub, s *State) { s.pendingSplitFrom = 1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hub, s, _, _ := desktopSendFixture(t)
			s.messages = i18n.For(i18n.English)
			if tc.change != nil {
				tc.change(hub, s)
			}
			res := hub.dispatch(t.Context(), mcpTerminalDuplicate, []byte(tc.args))
			if !res.IsError || res.Text == errNoSession.Error() && tc.args == valid || len(s.sessions) != 2 {
				t.Fatalf("unexpected result: %+v", res)
			}
		})
	}
}

func TestDesktopMCPDuplicateDuringApproval(t *testing.T) {
	for _, name := range []string{"denied", "revoked", "reconnected"} {
		t.Run(name, func(t *testing.T) {
			hub, s, _, _ := desktopSendFixture(t)
			hub.mode = gate.ModeAsk
			s.SetPost(func(fn func()) {
				fn()
				if len(s.ai.approvals) == 0 {
					return
				}
				if s.ai.approvals[0].request.Session != "w1:2" {
					t.Fatal("approval targeted the active tab")
				}
				switch name {
				case "revoked":
					s.agentHosts = nil
				case "reconnected":
					s.sessions[1].conn = &fakeConn{status: sshconn.Status{Phase: sshconn.PhaseConnected}}
				}
				s.aiAnswerApproval(name != "denied")
			})
			res := hub.dispatch(t.Context(), mcpTerminalDuplicate, []byte(`{"session":"w1:2"}`))
			if !res.IsError || res.Text == errNoSession.Error() || len(s.sessions) != 2 {
				t.Fatalf("unexpected result: %+v", res)
			}
		})
	}
}

// Drain only the UI requests, holding the SSH reply until the test chooses
// to collect it. This exercises both orders without network timing sleeps.
func TestDesktopMCPDuplicateLifecycle(t *testing.T) {
	for _, scenario := range []string{"close window", "close tab", "move tab", "cancel before collection", "cancel before cleanup"} {
		t.Run(scenario, func(t *testing.T) {
			b := newTestBastion(t)
			s, hub := b.state, b.hub
			hub.windows = append(hub.windows, &hubWindow{id: 2, state: &State{}})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan gate.Result, 1)
			go func() {
				done <- hub.dispatch(ctx, mcpTerminalDuplicate, []byte(`{"session":"w1:1"}`))
			}()
			deadline := time.After(3 * time.Second)
			tick := time.NewTicker(time.Millisecond)
			defer tick.Stop()
			for len(s.sessions) < 2 {
				select {
				case r := <-done:
					t.Fatalf("unexpected early result: %+v", r)
				case <-deadline:
					t.Fatal("copy was not created")
				case <-tick.C:
					s.drainAI()
				}
			}
			copy := &s.sessions[1]
			// The result has arrived from the network, but the UI hasn't taken it.
			for len(copy.term.opening) == 0 {
				select {
				case <-deadline:
					t.Fatal("no SSH reply")
				case <-tick.C:
				}
			}
			receive := func() gate.Result {
				t.Helper()
				select {
				case r := <-done:
					return r
				case <-deadline:
					t.Fatal("MCP call still waiting")
					return gate.Result{}
				}
			}
			switch scenario {
			case "close window":
				hub.Remove(s)
				s.Close()
				if r := receive(); !r.IsError || r.Text != errAIClosed.Error() {
					t.Fatalf("window close: %+v", r)
				}
			case "close tab":
				s.closeSession(copy.ID)
				if r := receive(); !r.IsError || r.Text != errNoSession.Error() {
					t.Fatalf("tab close: %+v", r)
				}
			case "move tab":
				tab := s.deck.ActiveWorkspace()
				if _, moved := s.detachWorkspace(tab); moved {
					t.Fatal("moved a pending copy")
				}
				s.collectShell(copy)
				if _, moved := s.detachWorkspace(tab); moved {
					t.Fatal("moved copy before the result was accepted")
				}
				r := receive()
				var status desktopSessionStatus
				if r.IsError || json.Unmarshal(r.Structured, &status) != nil || status.SessionID != hubHandle(1, sessionHandle(copy.ID)) {
					t.Fatalf("copy: %+v", r)
				}
				s.drainAI()
				if payload, moved := s.detachWorkspace(tab); !moved {
					t.Fatal("finished copy cannot move")
				} else if !s.attachPayload(payload, tabDrop{kind: dropReorder}) {
					t.Fatal("could not reattach copy")
				}
			default:
				cancel()
				if r := receive(); !r.IsError || r.Text != context.Canceled.Error() {
					t.Fatalf("cancel: %+v", r)
				}
				if scenario == "cancel before cleanup" {
					// Process the successful SSH reply before the queued cancellation.
					s.collectShell(copy)
				}
				s.drainAI()
				if len(s.sessions) != 1 || s.sessions[0].ID != 1 || len(s.workspaceTabs) != 1 {
					t.Fatal("canceled copy left a stray tab")
				}
			}
		})
	}
}
