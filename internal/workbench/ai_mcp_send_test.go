package workbench

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"motty/internal/ai/gate"
	"motty/internal/ai/mcp"
	"motty/internal/ai/tools"
	"motty/internal/shellkind"
	"motty/internal/sshconn"
)

// Two tabs on one authorized host. No real window, database or SSH server.
func desktopSendFixture(t *testing.T) (*AIHub, *State, *fakeShell, *fakeShell) {
	t.Helper()
	s := &State{activeSessionID: 1}
	s.SetPost(func(fn func()) { fn() })
	s.initAI()
	h := Host{ID: 7, CatalogID: "bastion", Address: "gateway.test", User: "ops"}
	endpoint := sshconn.Endpoint{Host: h.Address, Port: port22(h.Port), User: h.User}
	s.hosts = []Host{h}
	s.agentHosts = map[string]bool{h.CatalogID: true}
	tab := func(id uint32) *fakeShell {
		sh := &fakeShell{done: make(chan struct{})}
		tr := newTerminal(80, 12)
		tr.shell, tr.live = sh, true
		tr.screen.Write([]byte("Opt> "))
		s.sessions = append(s.sessions, Session{ID: id, Title: "Gateway", HostID: h.ID, host: h,
			endpoint: endpoint, dialedTarget: endpoint, role: sshconn.EndpointTarget,
			conn: &fakeConn{status: sshconn.Status{Phase: sshconn.PhaseConnected}}, phase: sshconn.PhaseConnected, term: tr})
		return sh
	}
	a, b := tab(1), tab(2)
	hub := &AIHub{windows: []*hubWindow{{id: 1, state: s}}, mode: gate.ModeAllowAll, calls: t.Context()}
	return hub, s, a, b
}

func TestDesktopSSHSendHTTP(t *testing.T) {
	hub, s, active, target := desktopSendFixture(t)
	token := strings.Repeat("x", mcp.MinTokenLen)
	server, err := mcp.New(mcp.Config{Token: token, Tools: hub.catalog(hub.mode), Dispatch: hub.dispatch})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Shutdown(context.Background())
	call := func(name, args string) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"`+name+`","arguments":`+args+`}}`))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		server.Handler().ServeHTTP(w, req)
		var out struct{ Result mcpHTTPTestResult }
		if json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Result.IsError || len(out.Result.Content) == 0 {
			t.Fatal(w.Body.String())
		}
		return out.Result.Content[0].Text
	}
	if got := call("terminal_read", `{"session":"w1:2"}`); got != "Opt>" {
		t.Fatal(got)
	}
	var writes []string
	target.onWrite = func(p []byte) { writes = append(writes, string(p)) }
	got := call("terminal_send", `{"session":"w1:2","data":"web-01","enter":true}`)
	if got != "sent 7 bytes" || active.typed() != "" || target.typed() != "web-01\r" || len(writes) != 2 || writes[0] != "web-01" {
		t.Fatalf("result=%s active=%q writes=%q", got, active.typed(), writes)
	}
	s.sessions[1].term.screen.Write([]byte("web-01\r\nops@web-01:~$ "))
	if got := call("terminal_read", `{"session":"w1:2"}`); !strings.Contains(got, "ops@web-01") {
		t.Fatal(got)
	}
	// A full-screen picker redraws in place and takes keys one at a time.
	screen := s.sessions[1].term.screen
	screen.Write([]byte("\x1b[?1049h\x1b[H> api\r\n  worker"))
	call("terminal_send", `{"session":"w1:2","data":"\u001b[B"}`)
	screen.Write([]byte("\x1b[H  api\r\n> worker"))
	if got := call("terminal_read", `{"session":"w1:2"}`); !strings.Contains(got, "> worker") {
		t.Fatal(got)
	}
	call("terminal_send", `{"session":"w1:2","enter":true}`)
	if target.typed() != "web-01\r\x1b[B\r" {
		t.Fatal(target.typed())
	}
}

func TestDesktopSSHSendApproval(t *testing.T) {
	hub, s, active, target := desktopSendFixture(t)
	g := hub.gate()
	g.Mode = gate.ModeAsk
	asked := false
	g.Approver = func(_ context.Context, r gate.Request) (bool, string, error) {
		asked = true
		if r.Session != "w1:2" || !strings.Contains(r.SessionLabel, "Gateway") || r.Summary != `"1\r"` || target.typed() != "" {
			t.Fatalf("approval %+v", r)
		}
		s.activeSessionID = 1
		return true, "", nil
	}
	s.activeSessionID = 2
	res := g.Run(t.Context(), tools.NameTerminalSend, []byte(`{"session":"w1:2","data":"1","enter":true}`))
	if !asked || res.IsError || active.typed() != "" || target.typed() != "1\r" {
		t.Fatalf("asked=%v result=%+v", asked, res)
	}
}

func TestDesktopSSHSendRequiresSession(t *testing.T) {
	hub, _, active, other := desktopSendFixture(t)
	for _, args := range []string{`{"enter":true}`, `{"session":"w1:","data":"x"}`, `{"session":"2","data":"x"}`, `{"session":"w1:99","data":"x"}`} {
		if res := hub.gate().Run(t.Context(), tools.NameTerminalSend, []byte(args)); !res.IsError || active.typed() != "" || other.typed() != "" {
			t.Fatalf("accepted %s: %+v", args, res)
		}
	}
}

func TestDesktopSSHSendGuards(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*State, *Session, *terminal)
	}{
		{"unauthorized", func(s *State, _ *Session, _ *terminal) { s.agentHosts = nil }},
		{"changed port", func(s *State, _ *Session, _ *terminal) {
			edited := s.hosts[0]
			edited.Port = 2222
			s.replaceHost(0, s.hosts[0], edited)
		}},
		{"changed inherited login", func(s *State, tab *Session, _ *terminal) {
			s.hosts[0].User, s.hosts[0].Credential = "", "shared"
			tab.host = s.hosts[0]
			s.credentials = []credential{{ID: "shared", User: "other"}}
		}},
		{"local", func(_ *State, s *Session, _ *terminal) { s.HostID = localHostID }},
		{"disconnected", func(_ *State, s *Session, _ *terminal) { s.disconnected = true }},
		{"closed shell", func(_ *State, _ *Session, tr *terminal) { close(tr.shell.(*fakeShell).done) }},
		{"connection closed", func(_ *State, s *Session, _ *terminal) { s.conn.(*fakeConn).status = sshconn.Status{} }},
		{"editing", func(_ *State, _ *Session, tr *terminal) { tr.autofill.Typed([]byte("partial")) }},
		{"paste", func(_ *State, _ *Session, tr *terminal) { tr.pasteQueue.active = true }},
		{"login", func(_ *State, _ *Session, tr *terminal) { tr.login.running = true }},
		{"transfer", func(_ *State, _ *Session, tr *terminal) { tr.transferHoldsInput = true }},
		{"running command", func(_ *State, _ *Session, tr *terminal) { tr.exec = &aiExec{} }},
		{"stopping command", func(_ *State, _ *Session, tr *terminal) { tr.execUnsettled = true }},
		{"password", func(_ *State, _ *Session, tr *terminal) { tr.screen.Write([]byte("\r\nPassword: ")) }},
		{"otp", func(_ *State, _ *Session, tr *terminal) { tr.screen.Write([]byte("\r\n请输入验证码：")) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hub, s, active, target := desktopSendFixture(t)
			tc.change(s, &s.sessions[1], s.sessions[1].term)
			res := hub.gate().Run(t.Context(), tools.NameTerminalSend, []byte(`{"session":"w1:2","enter":true}`))
			if !res.IsError || active.typed() != "" || target.typed() != "" {
				t.Fatalf("unexpected send: %+v", res)
			}
		})
	}
}

func TestDesktopSSHSendDuringApproval(t *testing.T) {
	for _, name := range []string{"denied", "revoked", "reconnected", "edited login", "menu redraw", "queued prompt", "manual input", "concurrent send"} {
		t.Run(name, func(t *testing.T) {
			hub, s, active, target := desktopSendFixture(t)
			g := hub.gate()
			g.Mode = gate.ModeAsk
			tr := s.sessions[1].term
			var asked bool
			want := ""
			g.Approver = func(_ context.Context, _ gate.Request) (bool, string, error) {
				asked = true
				switch name {
				case "denied":
					return false, "", nil
				case "revoked":
					s.agentHosts = nil
				case "reconnected":
					s.sessions[1].conn = &fakeConn{status: sshconn.Status{Phase: sshconn.PhaseConnected}}
				case "edited login":
					edited := s.hosts[0]
					edited.User = "other"
					s.replaceHost(0, s.hosts[0], edited)
				case "menu redraw":
					tr.screen.Write([]byte("\x1b[2;1Hnew list\x1b[1;6H"))
				case "queued prompt":
					tr.takeOutput = func() { tr.screen.Write([]byte("\r\nPassword: ")) }
				case "manual input":
					want = "2\r"
					tr.sendInput([]byte(want), false, true)
				case "concurrent send":
					want = "3\r"
					hub.gate().Run(t.Context(), tools.NameTerminalSend, []byte(`{"session":"w1:2","data":"3","enter":true}`))
				}
				return true, "", nil
			}
			res := g.Run(t.Context(), tools.NameTerminalSend, []byte(`{"session":"w1:2","data":"1","enter":true}`))
			if !asked || !res.IsError || active.typed() != "" || target.typed() != want {
				t.Fatalf("asked=%v result=%+v sent=%q", asked, res, target.typed())
			}
		})
	}
}

func TestDesktopSSHSendPartialWrite(t *testing.T) {
	hub, _, _, target := desktopSendFixture(t)
	target.onWrite = func([]byte) { target.refuse = true }
	res := hub.gate().Run(t.Context(), tools.NameTerminalSend, []byte(`{"session":"w1:2","data":"web","enter":true}`))
	if !res.IsError || !strings.Contains(res.Text, "Enter failed") || target.typed() != "web" {
		t.Fatalf("result=%+v sent=%q", res, target.typed())
	}
}

func TestDesktopSSHSendScope(t *testing.T) {
	hub, s, active, _ := desktopSendFixture(t)
	if _, err := s.ai.backend.Send(t.Context(), tools.TerminalSendArgs{Session: "1", Enter: true}); err != errTerminalSendShell {
		t.Fatalf("in-app send: %v", err)
	}
	if active.typed() != "" {
		t.Fatal("in-app assistant wrote to SSH")
	}
	for _, protocol := range []hostProtocol{protocolSerial, protocolTelnet} {
		s.sessions[0].host.Protocol = protocol
		s.sessions[0].term.shell = kindShell{active, shellkind.Console}
		res := hub.gate().Run(t.Context(), tools.NameTerminalSend, []byte(`{"enter":true}`))
		if res.IsError {
			t.Fatal(res)
		}
	}
	if active.typed() != "\r\r" {
		t.Fatal(active.typed())
	}
}

func TestDesktopSSHSendEditedHost(t *testing.T) {
	hub, s, _, target := desktopSendFixture(t)
	edited := s.hosts[0]
	edited.Address = "other.test"
	s.replaceHost(0, s.hosts[0], edited)
	if s.sessions[1].host.Address != edited.Address {
		t.Fatal("host edit did not reach the open tab")
	}
	res := hub.gate().Run(t.Context(), tools.NameTerminalSend, []byte(`{"session":"w1:2","data":"1"}`))
	if !res.IsError || target.typed() != "" {
		t.Fatalf("input sent to stale connection: %+v", res)
	}
}

func TestDesktopSSHSendPromptedUser(t *testing.T) {
	hub, s, _, target := desktopSendFixture(t)
	s.hosts[0].User = ""
	s.sessions[1].host = hostWithAskedUser(s.hosts[0], "ops")
	res := hub.gate().Run(t.Context(), tools.NameTerminalSend, []byte(`{"session":"w1:2","enter":true}`))
	if res.IsError || target.typed() != "\r" {
		t.Fatalf("unchanged prompted login: %+v", res)
	}
}

func TestDesktopSSHSendUnconfirmedInputAfterNestedExit(t *testing.T) {
	hub, s, active, target := desktopSendFixture(t)
	session := &s.sessions[1]
	tr := session.term
	s.applyOutputPart(session, []byte("\r\n[target@server ~]$ "), false, false)
	if !tr.send([]byte{4}) {
		t.Fatal("manual EOF failed")
	}
	s.applyOutputPart(session, []byte("logout\r\nConnection to server closed.\r\n[ops@gateway]# "), false, false)

	g := hub.gate()
	const args = `{"session":"w1:2","data":"pwd","enter":true}`
	res := g.Run(t.Context(), tools.NameTerminalSend, []byte(args))
	if !res.IsError || !strings.Contains(res.Text, "the terminal input state is unknown") ||
		!strings.Contains(res.Text, "finish or cancel") || target.typed() != "\x04" || active.typed() != "" {
		t.Fatalf("result=%+v active=%q target=%q", res, active.typed(), target.typed())
	}
	if !tr.send([]byte{3}) {
		t.Fatal("manual interrupt failed")
	}
	res = g.Run(t.Context(), tools.NameTerminalSend, []byte(args))
	if res.IsError || target.typed() != "\x04\x03pwd\r" {
		t.Fatalf("after interrupt: result=%+v target=%q", res, target.typed())
	}
}

func TestDesktopSSHSendAfterCtrlU(t *testing.T) {
	hub, s, _, target := desktopSendFixture(t)
	tr := s.sessions[1].term
	// Taking over a line from MCP must also end its right to continue typing.
	if res := hub.gate().Run(t.Context(), tools.NameTerminalSend, []byte(`{"session":"w1:2","data":"web-"}`)); res.IsError {
		t.Fatal(res)
	}
	// Ctrl-U deletes up to the cursor, leaving the final character.
	for _, key := range []string{"12", "\x1b[D", "\x15"} {
		if !tr.send([]byte(key)) {
			t.Fatal("manual input failed")
		}
	}
	before := target.typed()
	res := hub.gate().Run(t.Context(), tools.NameTerminalSend, []byte(`{"session":"w1:2","enter":true}`))
	if !res.IsError || target.typed() != before {
		t.Fatalf("submitted the user's remaining text: %+v", res)
	}
	if !tr.send([]byte{3}) {
		t.Fatal("manual interrupt failed")
	}
	if res := hub.gate().Run(t.Context(), tools.NameTerminalSend, []byte(`{"session":"w1:2","data":"3","enter":true}`)); res.IsError {
		t.Fatal(res)
	}
}

func TestDesktopSSHSendPartialLineBlocksExec(t *testing.T) {
	hub, s, _, target := desktopSendFixture(t)
	send := func(raw string) {
		t.Helper()
		if res := hub.gate().Run(t.Context(), tools.NameTerminalSend, []byte(raw)); res.IsError {
			t.Fatal(res)
		}
	}
	send(`{"session":"w1:2","data":"web-"}`)
	args := tools.TerminalExecArgs{Session: "2", Command: "pwd"}
	if _, err := s.beginExec(args); err == nil || s.sessions[1].term.exec != nil || target.typed() != "web-" {
		t.Fatalf("command appended to pending text: %q, err=%v", target.typed(), err)
	}
	if _, err := s.startJob("client", args, t.Context()); err == nil || target.typed() != "web-" {
		t.Fatalf("background command appended to pending text: %q, err=%v", target.typed(), err)
	}
	send(`{"session":"w1:2","data":"01","enter":true}`)
	if target.typed() != "web-01\r" {
		t.Fatal(target.typed())
	}
	if exec, err := s.beginExec(args); err != nil || !exec.sent {
		t.Fatalf("exec after submit: %v", err)
	}
}
