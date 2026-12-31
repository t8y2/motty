package workbench

import (
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"motty/internal/i18n"
	"motty/internal/sshconn"
)

func TestGlobalLoginFormFollowsLanguage(t *testing.T) {
	opts := withSystemLanguages(freshOptions(t), "en")
	opts.Group = NewGroup()
	first := newTestState(t, opts)
	opts.WindowID = 2
	second := newTestState(t, opts)
	first.Click(hitSettings)
	first.selectSettingsCategory(settingsConnection)
	first.Click(hitSettingsGlobalLogin)
	draft := strings.Repeat("x", maxLoginCommand+1)
	first.form.set(0, draft)
	first.Click(hitFormSubmit)
	if first.form.dialogError != first.messages.Tools.ErrLoginCommand {
		t.Fatal("oversized command did not show a validation error")
	}
	driver := modalEventDriverSize(t, first, 1400, 900)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	field := hitFormFieldList.At(0)
	clickPaintedHit(t, driver, field)
	editor := &first.form.fields[0].editor
	editor.SetSelection(text.Range{Start: 19, End: 3})
	selection, caret := editor.Selection(), editor.Caret()

	second.Click(hitSettings)
	clickSettingsChoice(t, second, "Русский")
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	snapshot := driver.Snapshot()
	if first.modal != modalForm || first.form.value(0) != draft || snapshot.Focused != field || editor.Selection() != selection || editor.Caret() != caret {
		t.Fatal("language change lost the draft, focus or selection")
	}
	m := i18n.For(i18n.Russian)
	if first.form.description != m.Tools.GlobalLoginDescription || first.form.fields[0].placeholder != m.Tools.LoginCommandPlaceholder || first.form.dialogError != m.Tools.ErrLoginCommand {
		t.Fatal("description, placeholder or validation error did not follow the language change")
	}
	labels := make(map[string]bool)
	for _, label := range snapshot.Labels {
		if label.Layer >= dialogLayer+4 {
			labels[label.Value] = true
		}
	}
	for _, want := range []string{m.Tools.GlobalLoginCommand, m.Tools.LoginCommandField, m.KeySavePassphraseSubmit, m.Cancel} {
		if !labels[want] {
			t.Errorf("dialog missing %q", want)
		}
	}
}

func TestGlobalLoginAndSnippetBindingPersist(t *testing.T) {
	_, opts := newWorld(t)
	state := newTestState(t, opts)
	state.openGlobalLoginForm()
	state.form.set(0, strings.Repeat("x", maxLoginCommand+1))
	state.submitForm()
	if state.globalLoginCommand != "" || state.form.dialogError == "" {
		t.Fatal("accepted an oversized global command")
	}
	state.form.set(0, "export X=1\nexport Y=2")
	state.submitForm()
	state.hosts[0].SkipGlobalLogin = true
	id := state.hosts[0].CatalogID
	state.snippets.list = []snippet{{Name: "Check", Command: "pwd", BoundHost: id, Run: true}}
	state.save()
	state.Close()
	again := newTestState(t, opts)
	if id == "" || !again.hosts[0].SkipGlobalLogin || again.globalLoginCommand != "export X=1\nexport Y=2" || len(again.snippets.list) != 1 || again.snippets.list[0].BoundHost != id {
		t.Fatalf("restore: skip=%t script=%q snippets=%+v", again.hosts[0].SkipGlobalLogin, again.globalLoginCommand, again.snippets.list)
	}
}

func TestGlobalLoginOnlySavedShell(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.globalLoginCommand = "pwd"
	s := &state.sessions[0]
	host := s.host
	if state.globalLoginFor(s) != "pwd" {
		t.Fatal("saved SSH host did not inherit")
	}
	for name, change := range map[string]func(*Host){
		"disabled": func(h *Host) { h.SkipGlobalLogin = true },
		"unsaved":  func(h *Host) { h.ID = 0 },
		"quick":    func(h *Host) { h.quickConnect = true },
		"menu":     func(h *Host) { h.InteractiveOnly = true },
		"device":   func(h *Host) { h.DeviceConsole = true },
		"steps":    func(h *Host) { h.loginSteps.Draft = "pending" },
		"changed":  func(h *Host) { h.Address = "other.example.com" },
		"local":    func(h *Host) { h.ID = localHostID },
		"telnet":   func(h *Host) { h.Protocol = protocolTelnet },
	} {
		s.host = host
		change(&s.host)
		if state.globalLoginFor(s) != "" {
			t.Errorf("%s inherited commands", name)
		}
	}
	s.host = host
	s.containerCommand = "sh"
	if state.globalLoginFor(s) != "" {
		t.Fatal("container inherited")
	}
	s.containerCommand = ""
	state.hosts[0].SkipGlobalLogin = true
	if state.globalLoginFor(s) != "" {
		t.Fatal("ignored opt-out during connection")
	}
}

func TestGlobalLoginBeforeHostAndWorkspace(t *testing.T) {
	state, _, _, shell := liveSession(t)
	s := &state.sessions[0]
	state.globalLoginCommand = "# ignored\nexport A=1\n\nexport B=2"
	s.host.LoginCommand = "cd /tmp"
	s.workspaceCommand = WorkspaceCommand{Command: "pwd"}
	s.term.armInitialization(state, s)
	s.term.commandReporting = true
	token := s.term.folderToken
	want := ""
	for i, line := range []string{"export A=1", "export B=2", "cd /tmp", "pwd"} {
		if i > 0 {
			promptMark(shell, token, "C")
			shell.say("\r\n")
			promptMark(shell, token, "D;0")
		}
		promptMark(shell, token, "A")
		shell.say("deploy@prod:~$ ")
		promptMark(shell, token, "B")
		state.Wake()
		want += line + "\r"
		if got := shell.typed(); got != want {
			t.Fatalf("step %d input = %q, want %q", i, got, want)
		}
	}
}

func TestBoundSnippetDedicatedShellWithoutBroadcast(t *testing.T) {
	state, w, _, other := liveSession(t)
	now := time.Second
	state.options.Now = func() time.Duration { return now }
	state.globalLoginCommand = "export A=1"
	state.hosts[1].LoginCommand = "cd /tmp"
	state.snippets.list = []snippet{{recordID: "check", Name: "Check", Command: "pwd\nls", Run: true, Lines: true, BoundHost: state.hosts[1].CatalogID}}
	state.sendSnippetFromPage(0, gfx.Point{})
	if len(w.conns) != 2 || w.configs[1].Host != state.hosts[1].Address {
		t.Fatalf("wrong target, dials=%d", len(w.conns))
	}
	w.conns[1].set(func(st *sshconn.Status) { st.Phase = sshconn.PhaseConnected })
	state.Wake()
	target := w.conns[1].shell(t)
	state.broadcastAll = true
	state.activeSessionID = state.sessions[0].ID
	want := ""
	for _, line := range []string{"export A=1", "cd /tmp", "pwd"} {
		target.say("\r\ndeploy@staging:~$ ")
		state.Wake()
		if got := target.typed(); got != want {
			t.Fatalf("early input %q before %q", got, line)
		}
		now += loginCommandGrace + time.Second
		state.Wake()
		want += line + "\r"
		if got := target.typed(); got != want {
			t.Fatalf("input %q, want %q", got, want)
		}
	}
	now += pasteLineGap + time.Second
	state.Wake()
	target.say("\r\ndeploy@staging:~$ ")
	now += loginCommandGrace + time.Second
	state.Wake()
	if target.typed() != want+"ls\r" || other.typed() != "" {
		t.Fatalf("target=%q unrelated=%q", target.typed(), other.typed())
	}
}

func TestBoundSnippetNoFallbackOrReplay(t *testing.T) {
	for _, mode := range []string{"missing", "edited", "redirected", "typed", "menu", "password", "failure", "disconnect", "variables"} {
		t.Run(mode, func(t *testing.T) {
			w, opts := newWorld(t)
			now := time.Second
			opts.Now = func() time.Duration { return now }
			state := newTestState(t, opts)
			state.snippets.list = []snippet{{recordID: "check", Name: "Check", Command: "echo private", Run: true, BoundHost: state.hosts[0].CatalogID}}
			switch mode {
			case "missing":
				state.snippets.list[0].BoundHost = "deleted"
				if state.sendSnippet(0) || len(w.conns) != 0 {
					t.Fatal("opened a missing host")
				}
				return
			case "variables":
				state.snippets.list[0].Command = "echo {{value:test}}"
				if !state.sendSnippet(0) || len(w.conns) != 0 {
					t.Fatal("dialed before confirmation")
				}
				state.snippets.list[0].BoundHost = state.hosts[1].CatalogID
				state.submitSnippetVariables()
				if len(w.conns) != 0 || state.snippetPrompt.dialogError == "" {
					t.Fatal("sent after a rebind")
				}
				return
			case "failure":
				state.hosts[0].LoginCommand = "false"
			}
			if !state.sendSnippet(0) || len(w.conns) != 1 {
				t.Fatal("missing dial")
			}
			conn := w.conns[0]
			if mode == "disconnect" {
				conn.set(func(st *sshconn.Status) { st.Phase = sshconn.PhaseFailed })
				state.Wake()
				if state.sessions[0].pendingSnippet != nil {
					t.Fatal("pending send survived connection failure")
				}
				return
			}
			conn.set(func(st *sshconn.Status) { st.Phase = sshconn.PhaseConnected })
			state.Wake()
			shell := conn.shell(t)
			term := state.sessions[0].term
			switch mode {
			case "edited":
				state.snippets.list[0].Command = "other"
			case "redirected":
				state.hosts[0].Address = "other.example.com"
			case "typed":
				term.sendInput([]byte("mine"), false, true)
			case "menu", "password":
				if mode == "menu" {
					shell.say("Select a server: ")
				} else {
					shell.say("Password: ")
				}
				state.Wake()
				now += loginCommandGrace + time.Second
				state.Wake()
				if shell.typed() != "" {
					t.Fatalf("sent into prompt %q", shell.typed())
				}
				now += loginCommandExecTimeout
				state.Wake()
			case "failure":
				term.commandReporting = true
				promptMark(shell, term.folderToken, "A")
				shell.say("$ ")
				promptMark(shell, term.folderToken, "B")
				state.Wake()
				if shell.typed() != "false\r" {
					t.Fatalf("initial input %q", shell.typed())
				}
				promptMark(shell, term.folderToken, "C")
				promptMark(shell, term.folderToken, "D;1")
				state.Wake()
			}
			shell.say("\r\ndeploy@prod:~$ ")
			state.Wake()
			now += loginCommandGrace + time.Second
			state.Wake()
			if term.login.bound != nil || strings.Contains(shell.typed(), "private") {
				t.Fatalf("input %q, still bound=%t", shell.typed(), term.login.bound != nil)
			}
		})
	}
}

func TestGlobalLoginCustomPromptAndOptOut(t *testing.T) {
	state, _, _, shell := liveSession(t)
	s := &state.sessions[0]
	now := time.Second
	state.options.Now = func() time.Duration { return now }
	state.globalLoginCommand = "pwd"
	state.editor.load(s.host)
	if !state.showGlobalLoginChoice() || !state.hostLoginPromptShown() {
		t.Fatal("missing controls for inherited command")
	}
	state.clickHostProtocol(hitDialogGlobalLogin)
	if !state.editor.skipGlobalLogin || state.hostLoginPromptShown() {
		t.Fatal("host did not opt out")
	}
	s.host.LoginPrompt = "READY *$"
	s.term.armInitialization(state, s)
	for _, row := range []string{"deploy@prod:~$ ", "READY "} {
		shell.say("\r\n" + row)
		state.Wake()
		now += loginCommandGrace + time.Second
		state.Wake()
		if row != "READY " && shell.typed() != "" {
			t.Fatal("ignored custom prompt")
		}
	}
	if shell.typed() != "pwd\r" {
		t.Fatalf("input = %q", shell.typed())
	}
}

func TestGlobalLoginDoesNotUseHostPassword(t *testing.T) {
	state, _, _, shell := liveSession(t)
	s := &state.sessions[0]
	state.globalLoginCommand = "su"
	s.term.armInitialization(state, s)
	state.sendInitializationCommand(s)
	if shell.typed() != "su\r" || s.term.loginPassword.open {
		t.Fatal("global command armed the host password")
	}
	s.host.SkipGlobalLogin = true
	s.host.LoginCommand = "su"
	s.term.armInitialization(state, s)
	state.sendInitializationCommand(s)
	if !s.term.loginPassword.open {
		t.Fatal("host command no longer arms its own password")
	}
}
