package workbench

import (
	"errors"
	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/ai/agent"
	"motty/internal/ai/cli"
	"motty/internal/ai/store"
	"motty/internal/localshell"
	"os"
	"strings"
	"testing"
	"time"
)

// waitForCLILoginStart waits for the login terminal to adopt its shell. The
// first CLI process of the test process reads the login shell's PATH before it
// starts, and the cli package bounds that read by cli.LoginPathTimeout.
func waitForCLILoginStart(t *testing.T, s *State) {
	t.Helper()
	deadline := time.Now().Add(cli.LoginPathTimeout + waitBudget())
	for time.Now().Before(deadline) {
		s.Wake()
		if s.ai.login != nil && s.ai.login.term.shell != nil {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("CLI login did not start")
}

func TestCLILoginIsExplicitLocalSensitiveAndCancelable(t *testing.T) {
	w := newSettingsWorld(t, newLister("default"))
	s := w.state
	path, _ := os.Executable()
	db, _ := s.aiStore()
	if err := db.SaveProvider(store.Provider{ID: "auth", Name: "Auth", Kind: "codex-cli", CLIPath: path, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	s.reloadAI()
	starts := 0
	shell := &fakeShell{done: make(chan struct{})}
	s.options.CLIAuthStart = func(c localshell.Config) (Shell, error) {
		starts++
		if c.Shell != path || strings.Join(c.Args, " ") != "login" {
			t.Error("wrong local command", c.Shell, c.Args)
		}
		return shell, nil
	}
	w.paint()
	if starts != 0 {
		t.Fatal("paint started login")
	}
	before := len(s.sessions)
	s.aiStartCLILogin("auth", false)
	s.aiStartCLILogin("auth", false)
	waitForCLILoginStart(t, s)
	if starts != 1 || len(s.sessions) != before || s.ai.login == nil {
		t.Fatal("not isolated/duplicate login", starts)
	}
	shell.say("PRIVATE_AUTH_URL CODE=1234")
	s.Wake()
	if !strings.Contains(s.ai.login.term.screen.Text(), "PRIVATE_AUTH_URL") {
		t.Fatal("login output not displayed")
	}
	if strings.Contains(s.aiContext(), "PRIVATE_AUTH_URL") || strings.Contains(s.aiSessionSummary(s.aiTarget()), "Auth") {
		t.Fatal("auth output leaked to AI")
	}
	input := s.TerminalInput(app.TextInputContext{ID: hitAICLILoginTerminal, Terminal: true})
	if input == nil {
		t.Fatal("login has no native terminal input")
	}
	input.OnEvent(app.TextEvent{Kind: app.TextInsert, Text: "code"})
	s.aiSettingsKey(gfx.KeyEvent{Target: hitAICLILoginTerminal, Key: gfx.KeyEnter})
	if string(shell.input) != "code\r" {
		t.Fatal("interactive input not delivered")
	}
	s.aiStopCLILogin()
	if !shell.closed || s.ai.login != nil {
		t.Fatal("login not closed")
	}
	if len(s.ai.history) != 0 || s.ai.run != nil {
		t.Fatal("auth replayed model request")
	}
}
func TestDeletingProviderCancelsSensitiveLogin(t *testing.T) {
	w := newSettingsWorld(t, newLister())
	s := w.state
	path, _ := os.Executable()
	db, _ := s.aiStore()
	db.SaveProvider(store.Provider{ID: "auth", Kind: "codex-cli", CLIPath: path, Enabled: true})
	s.reloadAI()
	shell := &fakeShell{done: make(chan struct{})}
	s.options.CLIAuthStart = func(localshell.Config) (Shell, error) { return shell, nil }
	s.aiStartCLILogin("auth", false)
	waitForCLILoginStart(t, s)
	s.aiDeleteProvider("auth")
	s.Wake()
	if s.ai.login != nil || !shell.closed {
		t.Fatal("provider deletion left login alive")
	}
}

func TestLoginPasteShortcutCannotReachActiveSSHSession(t *testing.T) {
	w := newSettingsWorld(t, newLister())
	s := w.state
	remote := &fakeShell{done: make(chan struct{})}
	normal := newTerminal(80, 24)
	normal.shell = remote
	s.sessions = append(s.sessions, Session{ID: 919, term: normal})
	s.activeSessionID = 919
	auth := &fakeShell{done: make(chan struct{})}
	local := newTerminal(80, 24)
	local.shell = auth
	s.ai.login = &aiCLILogin{provider: store.Provider{ID: "auth"}, term: local, cancel: func() {}}
	s.ai.cfg.dialog = aiDialogCLILogin
	s.options.ClipboardText = func() (string, error) { return "sensitive-login-code", nil }
	chord := s.shortcuts.chords.Chord(shortcutPaste)
	s.Shortcut(gfx.KeyEvent{Target: hitAICLILoginTerminal, Modifiers: chord.Modifiers, Text: string(chord.Char)})
	if remote.typed() != "" {
		t.Fatal("login clipboard was sent to the active SSH session")
	}
	if auth.typed() != "sensitive-login-code" {
		t.Fatal("login terminal did not receive clipboard")
	}
}

func TestCLILoginErrorProvidesExplicitProviderActionWithoutAutoLogin(t *testing.T) {
	w := newSettingsWorld(t, newLister("default"))
	s := w.state
	path, _ := os.Executable()
	db, _ := s.aiStore()
	p := store.Provider{ID: "auth", Name: "CLI", Kind: "codex-cli", CLIPath: path, Enabled: true}
	db.SaveProvider(p)
	db.SaveModels(p.ID, []store.Model{{ProviderID: p.ID, Name: "default", Enabled: true}})
	db.SetDefaultModel(p.ID, "default")
	s.reloadAI()
	run := &aiRun{providerID: p.ID, cancel: func() {}, open: -1}
	s.ai.run = run
	s.ai.open = true
	s.aiEvent(run, agent.Event{Kind: agent.EventError, Text: "cli: login_required"})
	s.aiFinished(run, nil, errors.New("cli: login_required"))
	if s.ai.login != nil || s.ai.needLogin != p.ID {
		t.Fatal("login required state is wrong")
	}
	canvas, _ := w.paint()
	if _, ok := hitByID(canvas, hitAISetup); !ok {
		t.Fatal("no explicit login action in assistant")
	}
	s.options.CLIAuthStart = func(localshell.Config) (Shell, error) { return &fakeShell{done: make(chan struct{})}, nil }
	s.Click(hitAISetup)
	// The login reservation is process-wide. Wait until the local process owns
	// it, then release it before another test reuses the same test executable.
	waitForCLILoginStart(t, s)
	t.Cleanup(s.aiStopCLILogin)
	if s.ai.login == nil || s.ai.login.provider.ID != p.ID || s.ai.cfg.selected != p.ID {
		t.Fatal("login action did not target failed provider")
	}
}

func TestSyncDeletionCancelsLoginWhileLocalProcessIsStarting(t *testing.T) {
	w := newSettingsWorld(t, newLister())
	s := w.state
	path, _ := os.Executable()
	db, _ := s.aiStore()
	db.SaveProvider(store.Provider{ID: "pending", Kind: "codex-cli", CLIPath: path, Enabled: true})
	s.reloadAI()
	entered := make(chan struct{})
	resume := make(chan struct{})
	defer close(resume)
	shell := &fakeShell{done: make(chan struct{})}
	s.options.CLIAuthStart = func(localshell.Config) (Shell, error) { close(entered); <-resume; return shell, nil }
	s.aiStartCLILogin("pending", false)
	select {
	case <-entered:
	case <-time.After(cli.LoginPathTimeout + waitBudget()):
		t.Fatal("auth did not start")
	}
	db.DeleteProvider("pending")
	s.reloadAI()
	s.Wake()
	if s.ai.login != nil {
		t.Fatal("synced provider deletion left pending login alive")
	}
}

func TestWindowCloseReclaimsQueuedLoginProcess(t *testing.T) {
	w := newSettingsWorld(t, newLister())
	s := w.state
	path, _ := os.Executable()
	db, _ := s.aiStore()
	db.SaveProvider(store.Provider{ID: "queued", Kind: "codex-cli", CLIPath: path, Enabled: true})
	s.reloadAI()
	shell := &fakeShell{done: make(chan struct{})}
	s.options.CLIAuthStart = func(localshell.Config) (Shell, error) { return shell, nil }
	s.aiStartCLILogin("queued", false)
	deadline := time.Now().Add(cli.LoginPathTimeout + waitBudget())
	for time.Now().Before(deadline) {
		s.ai.inbox.mu.Lock()
		queued := len(s.ai.inbox.queue) > 0
		s.ai.inbox.mu.Unlock()
		if queued {
			break
		}
		time.Sleep(time.Millisecond)
	}
	s.Close()
	for time.Now().Before(deadline) {
		shell.mu.Lock()
		closed := shell.closed
		shell.mu.Unlock()
		if closed {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("window close dropped the queued auth callback and leaked its process")
}

func TestAuthTimeoutStopsProcessWithoutUIWake(t *testing.T) {
	w := newSettingsWorld(t, newLister())
	s := w.state
	path, _ := os.Executable()
	db, _ := s.aiStore()
	db.SaveProvider(store.Provider{ID: "timeout", Kind: "codex-cli", CLIPath: path, Enabled: true})
	s.reloadAI()
	shell := &fakeShell{done: make(chan struct{})}
	s.options.CLIAuthStart = func(localshell.Config) (Shell, error) { return shell, nil }
	s.aiStartCLILogin("timeout", false)
	waitForCLILoginStart(t, s)
	s.ai.login.timer.Reset(time.Millisecond)
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		shell.mu.Lock()
		closed := shell.closed
		shell.mu.Unlock()
		if closed {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("auth timeout waited for the UI inbox before stopping the process")
}

func TestCLILoginAnswersTerminalQueries(t *testing.T) {
	w := newSettingsWorld(t, newLister())
	s := w.state
	path, _ := os.Executable()
	db, _ := s.aiStore()
	if err := db.SaveProvider(store.Provider{ID: "auth", Name: "Auth", Kind: "codex-cli", CLIPath: path, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	s.reloadAI()
	shell := &fakeShell{done: make(chan struct{})}
	s.options.CLIAuthStart = func(localshell.Config) (Shell, error) { return shell, nil }
	s.aiStartCLILogin("auth", false)
	waitForCLILoginStart(t, s)
	shell.say("\x1b[c")
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		s.Wake()
		if shell.typed() != "" {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if got := shell.typed(); got == "" || got == "\x1b[c" {
		t.Fatalf("login terminal did not answer DA1: %q", got)
	}
	s.aiStopCLILogin()
}

func TestCLIAuthActionsStayReachableInNarrowSettings(t *testing.T) {
	w := newSettingsWorld(t, newLister())
	s := w.state
	path, _ := os.Executable()
	db, _ := s.aiStore()
	if err := db.SaveProvider(store.Provider{ID: "auth", Name: "Auth", Kind: "codex-cli", CLIPath: path, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	s.reloadAI()
	s.aiSelectProvider(0)
	for _, width := range []float32{800, 900, 1000, 1200} {
		var canvas gfx.Canvas
		s.Paint(&canvas, gfx.Size{Width: width, Height: 900})
		for _, id := range []gfx.ID{hitAICLIRecheck, hitAICLIDevice, hitAICLILogin} {
			hit, ok := hitByID(&canvas, id)
			if !ok || hit.Bounds.Width < 20 || hit.Bounds.X < 0 || hit.Bounds.X+hit.Bounds.Width > width {
				t.Fatalf("width %.0f: auth control %d missing or clipped: %+v, %t", width, id, hit.Bounds, ok)
			}
		}
	}
}

func TestResetCLIAuthClearsACheckingState(t *testing.T) {
	w := newSettingsWorld(t, newLister())
	s := w.state
	canceled := false
	s.ai.authChecks = map[string]*aiCLIAuthCheck{"auth": &aiCLIAuthCheck{cancel: func() { canceled = true }}}
	s.aiSetAuth("auth", cli.AuthChecking)
	s.aiResetCLIAuth("auth")
	if !canceled || s.ai.auth["auth"] != cli.AuthUnknown || s.ai.authChecks["auth"] != nil {
		t.Fatalf("reset auth canceled=%t state=%q checks=%v", canceled, s.ai.auth["auth"], s.ai.authChecks)
	}
}

// Closing the sign-in dialog through its real pointer path stops the login in
// the middle of a paint pass. The dialog's terminal is painted after that
// decision in the same pass, so it must not reach a terminal already released.
func TestClosingCLILoginDialogDoesNotPaintReleasedTerminal(t *testing.T) {
	w := newSettingsWorld(t, newLister("default"))
	s := w.state
	path, _ := os.Executable()
	db, _ := s.aiStore()
	if err := db.SaveProvider(store.Provider{ID: "auth", Name: "Auth", Kind: "codex-cli", CLIPath: path, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	s.reloadAI()
	s.options.CLIAuthStart = func(localshell.Config) (Shell, error) { return &fakeShell{done: make(chan struct{})}, nil }
	s.Click(hitSettings)
	s.selectSettingsCategory(settingsAssistant)
	s.aiStartCLILogin("auth", false)
	waitForCLILoginStart(t, s)
	driver := modalEventDriver(t, s)
	clickPaintedHit(t, driver, hitAISetFormClose)
	if s.ai.login != nil {
		t.Fatal("closing the dialog did not stop the login")
	}
}

func TestCLILoginModifyOtherKeysEnablesRawKeysAndEmitsSequences(t *testing.T) {
	w := newSettingsWorld(t, newLister("default"))
	s := w.state
	s.terminalOption = terminalOptionMeta
	var invalidator app.Invalidator
	s.options.Invalidate = invalidator.Invalidate

	path, _ := os.Executable()
	db, _ := s.aiStore()
	if err := db.SaveProvider(store.Provider{ID: "auth", Name: "Auth", Kind: "codex-cli", CLIPath: path, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	s.reloadAI()
	shell := &fakeShell{done: make(chan struct{})}
	s.options.CLIAuthStart = func(localshell.Config) (Shell, error) { return shell, nil }
	s.Click(hitSettings)
	s.selectSettingsCategory(settingsAssistant)
	s.aiStartCLILogin("auth", false)
	waitForCLILoginStart(t, s)
	t.Cleanup(s.aiStopCLILogin)

	var field app.TextInput
	config := app.Config{
		Title: "Motty CLI login MOK", Width: 1280, Height: 900, Tree: Tree(),
		Invalidator: &invalidator, OnWake: s.Wake, Paint: s.Paint,
		OnPointer: s.Pointer, OnKey: s.Key, OnShortcut: s.Shortcut,
		OnScroll: s.Scroll, OnResize: s.Resize,
		TextInput: func(c app.TextInputContext) *app.TextInput {
			if input := s.TerminalInput(c); input != nil {
				return input
			}
			if editor := s.EditorFor(c.ID); editor != nil {
				field = app.TextInput{Editor: editor}
				return &field
			}
			return nil
		},
	}
	view, err := headless.Open(s.WindowConfig(config), nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(view.Close)
	driver := view.Driver()
	clickPaintedHit(t, driver, hitAICLILoginTerminal)

	pressChord := func(modifiers []gfx.Key, target gfx.Key, ch string) {
		t.Helper()
		for _, mod := range modifiers {
			if err := driver.KeyDown(mod, ""); err != nil {
				t.Fatal(err)
			}
		}
		if err := driver.KeyDown(target, ch); err != nil {
			t.Fatal(err)
		}
		if err := driver.KeyUp(target, ch); err != nil {
			t.Fatal(err)
		}
		for i := len(modifiers) - 1; i >= 0; i-- {
			if err := driver.KeyUp(modifiers[i], ""); err != nil {
				t.Fatal(err)
			}
		}
	}

	// Before negotiation: legacy mode, no raw-key request, Shift+Enter stays CR.
	if input := s.TerminalInput(app.TextInputContext{ID: hitAICLILoginTerminal, Terminal: true}); input == nil || input.KeyReleases {
		t.Fatalf("legacy login terminal input unexpectedly requested raw keys: %+v", input)
	}
	if driver.HoldsKeys() {
		t.Fatal("driver unexpectedly holds raw keys before login modifyOtherKeys negotiation")
	}
	shell.input = nil
	pressChord([]gfx.Key{gfx.KeyShiftLeft}, gfx.KeyEnter, "")
	if got := string(shell.input); got != "\r" {
		t.Fatalf("legacy login Shift+Enter = %q, want %q", got, "\r")
	}

	// Negotiate modifyOtherKeys level 2 and verify query reply, KeyReleases, and emitted sequences.
	shell.input = nil
	shell.say("\x1b[>4;2m\x1b[?4m")
	s.Wake()
	if got := string(shell.input); got != "\x1b[>4;2m" {
		t.Fatalf("login modifyOtherKeys query reply = %q, want %q", got, "\x1b[>4;2m")
	}
	invalidator.Invalidate()
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	if input := s.TerminalInput(app.TextInputContext{ID: hitAICLILoginTerminal, Terminal: true}); input == nil || !input.KeyReleases {
		t.Fatalf("login modifyOtherKeys=2 did not request raw keys: %+v", input)
	}
	if !driver.HoldsKeys() {
		t.Fatal("driver did not enable raw key delivery for login modifyOtherKeys=2")
	}

	shell.input = nil
	pressChord([]gfx.Key{gfx.KeyShiftLeft}, gfx.KeyEnter, "")
	pressChord([]gfx.Key{gfx.KeyShiftLeft}, gfx.KeySpace, "")    // Linux named-key path
	pressChord([]gfx.Key{gfx.KeyShiftLeft}, gfx.KeyUnknown, " ") // Windows/macOS text-key path
	pressChord([]gfx.Key{gfx.KeyControlLeft, gfx.KeyShiftLeft}, gfx.KeyUnknown, "u")
	pressChord([]gfx.Key{gfx.KeyAltLeft}, gfx.KeyUnknown, "x")
	pressChord([]gfx.Key{gfx.KeyShiftLeft}, gfx.KeyUnknown, "a")
	pressChord(nil, gfx.KeyUnknown, "a")
	want := "\x1b[27;2;13~" + "\x1b[27;2;32~" + "\x1b[27;2;32~" + "\x1b[27;6;85~" + "\x1b[27;3;120~" + "A" + "a"
	if got := string(shell.input); got != want {
		t.Fatalf("login modifyOtherKeys=2 input = %q, want %q", got, want)
	}

	// Disable modifyOtherKeys via CSI > 4 n and verify raw-key delivery turns back off.
	shell.say("\x1b[>4n")
	s.Wake()
	invalidator.Invalidate()
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	if input := s.TerminalInput(app.TextInputContext{ID: hitAICLILoginTerminal, Terminal: true}); input == nil || input.KeyReleases {
		t.Fatalf("login reset modifyOtherKeys still requests raw keys: %+v", input)
	}
	if driver.HoldsKeys() {
		t.Fatal("driver still holds raw keys after login modifyOtherKeys reset")
	}
	shell.input = nil
	pressChord([]gfx.Key{gfx.KeyShiftLeft}, gfx.KeyEnter, "")
	if got := string(shell.input); got != "\r" {
		t.Fatalf("login post-reset Shift+Enter = %q, want %q", got, "\r")
	}
}
