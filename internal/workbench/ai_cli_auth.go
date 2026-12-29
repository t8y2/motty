package workbench

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/ai/cli"
	"motty/internal/ai/store"
	"motty/internal/localshell"
	"motty/internal/term"
)

var (
	hitAICLILogin         = tree.ID(aiSettingsHits, "ai-cli-login")
	hitAICLIDevice        = tree.ID(aiSettingsHits, "ai-cli-device-login")
	hitAICLIRecheck       = tree.ID(aiSettingsHits, "ai-cli-recheck")
	hitAICLILoginTerminal = tree.ID(aiSettingsHits, "ai-cli-login-terminal")
)

type aiCLILogin struct {
	provider store.Provider
	term     *terminal
	timer    *time.Timer
	cancel   context.CancelFunc
	release  func()
	cleanup  func()
	dir      string
	finished bool
	geometry terminalGeometry
}
type aiCLIAuthCheck struct {
	provider store.Provider
	cancel   context.CancelFunc
	// done, when set, runs with the result once the check is current.
	done func(*State, cli.AuthState)
}

// aiCheckAuth is cli.CheckAuth; tests replace it, so a check runs no real CLI.
var aiCheckAuth = cli.CheckAuth

func (s *State) aiSetAuth(id string, status cli.AuthState) {
	if s.ai.auth == nil {
		s.ai.auth = make(map[string]cli.AuthState)
	}
	s.ai.auth[id] = status
}

// aiResetCLIAuth cancels an in-flight status check and clears the cached status
// of the old executable. A path edit must not leave "checking" behind, because
// that state disables the Check status action.
func (s *State) aiResetCLIAuth(id string) {
	if check := s.ai.authChecks[id]; check != nil {
		check.cancel()
		delete(s.ai.authChecks, id)
	}
	s.aiSetAuth(id, cli.AuthUnknown)
}

func (s *State) aiCheckCLIAuth(p store.Provider) {
	s.aiCheckCLIAuthThen(p, nil)
}

// aiCheckCLIAuthThen checks p's login and, once the result is current, passes
// it to done. A newer check for the same provider takes over the older one's
// done, so a caller waiting on the result still gets it; a changed executable
// drops done with the result.
func (s *State) aiCheckCLIAuthThen(p store.Provider, done func(*State, cli.AuthState)) {
	if !store.IsCLIKind(p.Kind) {
		return
	}
	if s.ai.authChecks == nil {
		s.ai.authChecks = make(map[string]*aiCLIAuthCheck)
	}
	if old := s.ai.authChecks[p.ID]; old != nil {
		old.cancel()
		if prev := old.done; prev != nil {
			if done == nil {
				done = prev
			} else {
				next := done
				done = func(s *State, status cli.AuthState) { prev(s, status); next(s, status) }
			}
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	check := &aiCLIAuthCheck{provider: p, cancel: cancel, done: done}
	s.ai.authChecks[p.ID] = check
	s.aiSetAuth(p.ID, cli.AuthChecking)
	go func() {
		status, err := aiCheckAuth(ctx, p.Kind, p.CLIPath)
		s.aiPost(func(s *State) {
			if s.ai.authChecks[p.ID] != check {
				return
			}
			delete(s.ai.authChecks, p.ID)
			cancel()
			current, ok := s.aiProviderByID(p.ID)
			if !ok {
				return
			}
			if current.Kind != p.Kind || current.CLIPath != p.CLIPath {
				// The executable changed while this check ran. If another check
				// has already started, leave its Checking state alone; otherwise
				// clear the stale state so the action becomes reachable again.
				if s.ai.authChecks[p.ID] == nil {
					s.aiSetAuth(p.ID, cli.AuthUnknown)
				}
				return
			}
			s.aiSetAuth(p.ID, status)
			if err != nil {
				s.ai.cfg.notice = s.aiCLIError(err.Error())
			}
			if check.done != nil {
				check.done(s, status)
			}
		})
	}()
}

// aiConfirmLoginRequired handles a run that failed with a login error. A
// failed turn alone does not mean the CLI is signed out: an expired token the
// CLI refreshes on its next start, or stderr that only mentions
// authentication, reports the same error. Hide Sign in only when the CLI's
// own status check says it is signed in, so the user is not sent to a login
// the CLI refuses. A CLI that cannot report its login (CodeBuddy, Pi, omp)
// answers unknown and keeps Sign in, its only way to recover.
func (s *State) aiConfirmLoginRequired(c *aiConversation, providerID string) {
	p, ok := s.aiProviderByID(providerID)
	if !ok {
		return
	}
	s.aiCheckCLIAuthThen(p, func(s *State, status cli.AuthState) {
		// A conversation closed meanwhile is gone from the window: setting its
		// field would show nothing and keep it from being released.
		if status != cli.AuthConfigured && (c == s.ai.selected || slices.Contains(s.ai.background, c)) {
			c.needLogin = providerID
		}
	})
}

// aiStartCLILogin starts the official CLI sign-in for a provider. A CLI whose
// login clears existing credentials first is destructive as soon as it starts,
// so unless the CLI reports signed out and no credential file remains, ask
// before launching it.
func (s *State) aiStartCLILogin(id string, device bool) {
	if s.ai.login != nil {
		return
	}
	p, ok := s.aiProviderByID(id)
	if !ok || !store.IsCLIKind(p.Kind) {
		return
	}
	if status := s.ai.auth[p.ID]; status == cli.AuthConfigured || status == cli.AuthChecking {
		// Kiro refuses to log in while signed in, and other CLIs would start a
		// login nobody needs. A signed-in status may be stale, and one being
		// checked is not known yet, so wait for a fresh answer: any answer but
		// signed in continues to the login; signed in shows as such.
		s.aiCheckCLIAuthThen(p, func(s *State, status cli.AuthState) {
			if status != cli.AuthConfigured {
				s.aiStartCLILogin(id, device)
			}
		})
		return
	}
	if cli.LoginClearsCredentials(p.Kind) && (s.ai.auth[p.ID] != cli.AuthSignedOut || cli.HasStoredCredentials(p.Kind)) {
		s.ai.cfg.loginID, s.ai.cfg.loginDevice = p.ID, device
		s.ai.cfg.dialog = aiDialogCLIConfirm
		return
	}
	s.aiBeginCLILogin(id, device)
}

func (s *State) aiBeginCLILogin(id string, device bool) {
	if s.ai.login != nil {
		return
	}
	p, ok := s.aiProviderByID(id)
	if !ok || !store.IsCLIKind(p.Kind) {
		return
	}
	s.aiCloseDialog()
	ctx, cancel := context.WithCancel(context.Background())
	login := &aiCLILogin{provider: p, term: newTerminalWithScrollback(90, 16, 200), cancel: cancel}
	login.term.screen.SetCellPixels(s.cellPixelWidth, s.cellPixelHeight)
	s.reportTerminalColors(login.term)
	login.term.screen.SetImageWake(func() {
		if s.options.Invalidate != nil {
			s.options.Invalidate()
		}
	})
	s.ai.login = login
	s.ai.cfg.dialog = aiDialogCLILogin
	s.aiSetAuth(id, cli.AuthSigningIn)
	login.timer = time.AfterFunc(15*time.Minute, func() {
		cancel()
		s.aiPost(func(s *State) {
			if s.ai.login != login || login.finished {
				return
			}
			s.aiStopCLILogin()
			s.aiSetAuth(id, cli.AuthFailed)
			s.ai.cfg.notice = s.messages.AISettings.CLIAuthTimeout
		})
	})
	start := s.options.CLIAuthStart
	go func() {
		release, err := cli.ReserveLogin(p.Kind, p.CLIPath)
		if err != nil {
			s.aiPost(func(s *State) {
				if s.ai.login == login {
					s.aiStopCLILogin()
					s.ai.cfg.notice = s.aiCLIError(err.Error())
				}
			})
			return
		}
		command, err := cli.LoginCommand(p.Kind, p.CLIPath, device)
		var shell Shell
		dir := ""
		if err == nil {
			dir, err = os.MkdirTemp("", "motty-cli-login-")
		}
		if err == nil && ctx.Err() == nil {
			config := localshell.Config{Shell: command.Program, Args: command.Args, Dir: dir, Env: cli.PathEnv(), Cols: 90, Rows: 16, Notify: func() { s.aiPost(func(s *State) { s.aiPumpCLILogin() }) }}
			if start != nil {
				shell, err = start(config)
			} else {
				shell, err = localshell.Start(config)
			}
		}
		var cleanupOnce sync.Once
		cleanup := func() {
			cleanupOnce.Do(func() {
				if shell != nil {
					shell.Close()
				}
				if dir != "" {
					_ = os.RemoveAll(dir)
				}
				release()
			})
		}
		// A queued inbox callback may be discarded when its window closes.
		// Cancellation owns the process even before the UI adopts it.
		context.AfterFunc(ctx, cleanup)
		accepted := s.aiPost(func(s *State) {
			current, exists := s.aiProviderByID(p.ID)
			if s.ai.login != login || !exists || current.Kind != p.Kind || current.CLIPath != p.CLIPath || ctx.Err() != nil {
				if s.ai.login == login {
					s.aiStopCLILogin()
				}
				cleanup()
				return
			}
			if err != nil || shell == nil {
				s.aiStopCLILogin()
				s.aiSetAuth(id, cli.AuthFailed)
				s.ai.cfg.notice = s.messages.AISettings.CLIAuthFailed
				cleanup()
				return
			}
			login.dir, login.release = dir, release
			login.cleanup = cleanup
			login.term.shell = shell
			login.term.screen.SetIsolatedScreenReflow(isolatedScreenReflowShell(shell))
			// A login TUI may ask the terminal for DA1, cursor-position or color
			// reports. The normal terminal answers them; this private terminal must
			// too, or the provider waits forever for a reply. Do not wire the
			// clipboard or notification callbacks into a sensitive terminal.
			login.term.screen.SetReply(func(reply []byte) {
				if s.ai.login == login && !login.finished {
					shell.Write(reply)
				}
			})
			s.aiPumpCLILogin()
		})
		if !accepted {
			cancel()
			cleanup()
		}
	}()
}
func (s *State) aiPumpCLILogin() {
	login := s.ai.login
	if login == nil {
		return
	}
	login.term.screen.ApplyImages()
	current, ok := s.aiProviderByID(login.provider.ID)
	if !ok || current.Kind != login.provider.Kind || current.CLIPath != login.provider.CLIPath {
		s.aiStopCLILogin()
		return
	}
	if login.term.shell == nil || login.finished {
		return
	}
	t := login.term
	t.rx = t.shell.Drain(t.rx[:0])
	if len(t.rx) > 0 {
		t.screen.Write(t.rx)
		clear(t.rx)
		t.rx = t.rx[:0]
	}
	select {
	case <-t.shell.Done():
		login.finished = true
		login.timer.Stop()
		if login.release != nil {
			login.release()
		}
		if t.shell.Err() != nil {
			s.aiSetAuth(login.provider.ID, cli.AuthFailed)
			s.ai.cfg.notice = s.messages.AISettings.CLIAuthFailed
		} else {
			s.aiCheckCLIAuth(login.provider)
		}
	default:
	}
}
func (s *State) aiStopCLILogin() {
	login := s.ai.login
	if login == nil {
		return
	}
	s.ai.login = nil
	login.cancel()
	if login.timer != nil {
		login.timer.Stop()
	}
	if login.cleanup != nil {
		login.cleanup()
	} else if login.term.shell != nil {
		login.term.shell.Close()
	}
	if login.release != nil {
		login.release()
	}
	if !login.finished {
		s.aiSetAuth(login.provider.ID, cli.AuthCanceled)
	}
	login.term = nil
	if s.ai.cfg.dialog == aiDialogCLILogin {
		s.ai.cfg.dialog = aiDialogNone
	}
}
func (s *State) aiCLILoginKey(event gfx.KeyEvent) gfx.EventResult {
	login := s.ai.login
	if login != nil && event.Target == hitAICLILoginTerminal && login.term.shell != nil && !login.finished {
		if event.Modifiers&gfx.ModifierMeta != 0 {
			return gfx.EventResult{}
		}
		input, _ := login.term.encodeTerminalKey(event)
		if len(input) > 0 {
			login.term.shell.Write(input)
		}
	}
	return gfx.EventResult{Handled: true, Repaint: true}
}
func (s *State) aiCLILoginInput(context app.TextInputContext) *app.TextInput {
	login := s.ai.login
	if login == nil || !s.aiSettingsVisible() || s.ai.cfg.dialog != aiDialogCLILogin || login.finished {
		return nil
	}
	t := login.term
	c := t.screen.Cursor()
	t.input.Bounds = gfx.Rect{X: login.geometry.left + float32(c.X)*s.cellWidth, Y: login.geometry.top + float32(c.Y)*s.cellHeight, Width: s.cellWidth, Height: s.cellHeight}
	t.input.FontSize = s.terminalFontSize
	t.input.MonoFace = s.terminalFontFace
	t.input.Color = s.termPal.termFG
	t.input.State = t.preedit
	t.input.AltSendsEscape = s.terminalOption == terminalOptionMeta
	t.input.KeyReleases = t.keyReleases()
	t.input.OnEvent = func(e app.TextEvent) (app.TextState, error) {
		if s.ai.login != login || t.shell == nil || login.finished {
			return app.TextState{}, nil
		}
		switch e.Kind {
		case app.TextInsert, app.TextPaste:
			t.preedit = app.TextState{}
			input := []byte(e.Text)
			if e.Kind == app.TextPaste {
				input = term.EncodePaste(e.Text, t.screen.Modes().BracketedPaste)
			}
			t.shell.Write(input)
		case app.TextSetMarked:
			t.preedit = app.TextState{Value: e.Text, Selection: e.MarkedSelection, Composition: app.TextRange{End: utf8.RuneCountInString(e.Text)}, Composing: e.Text != ""}
		case app.TextUnmark:
			t.preedit = app.TextState{}
		}
		result := t.preedit
		result.Redraw = true
		return result, nil
	}
	return &t.input
}

// declareAICLILogin declares the assistant's CLI sign-in in the window page.
// The terminal it shows stays the canvas control it was; the dialog shell, its
// focus and its Cancel are the page's.
func (s *State) declareAICLILogin() {
	login := s.ai.login
	if login == nil {
		return
	}
	m := s.messages.AISettings
	viewport := gfx.Rect{Width: ui.PageBounds().Width, Height: ui.PageBounds().Height}
	width := min(float32(920), max(float32(320), viewport.Width-40))
	height := min(float32(420), max(float32(180), viewport.Height-230))
	description := m.CLIAuthSensitive
	dialog := ui.Dialog(ui.DialogSpec{
		Title: m.CLIAuthTitle + " · " + login.provider.Name, Description: description, Width: width,
		Layer: dialogLayer, Scope: dialogScope,
		DismissID: hitAISetFormDismiss, CloseID: hitAISetFormClose, InitialFocusID: hitAICLILoginTerminal,
	})
	dialog.Body(func() {
		ui.Slot().Height(height).Draw(func(d *ui.DrawContext) {
			// Dismissing the dialog stops the login, and the body is painted
			// after that decision in the same pass. A stopped login has released
			// its terminal, so there is nothing left to draw.
			term := login.term
			if term == nil {
				return
			}
			area := d.Rect
			cols := max(20, int(area.Width/max(s.cellWidth, 1)))
			rows := max(5, int(area.Height/max(s.cellHeight, 1)))
			if columns, lines := term.screen.Size(); columns != cols || lines != rows {
				if term.shell != nil {
					term.screen.SetIsolatedScreenReflow(isolatedScreenReflowShell(term.shell))
				}
				term.screen.Resize(cols, rows)
				if term.shell != nil {
					s.tellShellSize(term, s.terminalSize(cols, rows))
				}
			}
			login.geometry = terminalGeometry{area: area, left: area.X, top: area.Y, cols: cols, rows: rows}
			d.Canvas.Fill(area, s.termPal.terminal)
			s.paintGridWithID(d.Canvas, &Session{Title: m.CLIAuthTitle, Address: m.CLIAuthTitle, term: term}, login.geometry, hitAICLILoginTerminal, true)
		})
	})
	dialog.Footer(func() {
		label := s.messages.Cancel
		if login.finished {
			label = m.FormSave
		}
		if ui.Button(label).Secondary().Shrink(0).Clicked() {
			ui.After(func() { s.aiDialogClick(hitAISetFormCancel) })
		}
	})
	if dialog.Dismissed() {
		s.aiStopCLILogin()
	}
}

// settingsCLIAuthAnchor names the sign-in row of a CLI provider to the
// search. The row shows the provider's name, which the user chose and which
// may be the name of any other row on the page.
const settingsCLIAuthAnchor = "\x00cli-auth"

// settingsModelsAnchor names the row of the chosen provider's models for the
// search, which shows the provider's name, so a rename keeps the row's place.
const settingsModelsAnchor = "\x00models"

// settingsModelFilterAnchor names the models' filter row for the search when a
// narrow page puts it on a row of its own, which has no name.
const settingsModelFilterAnchor = "\x00model-filter"

// cliHasDeviceLogin reports whether the CLI's sign-in offers a device-code
// flow, as shown by the sign-in row and included in settings search.
func cliHasDeviceLogin(kind string) bool {
	return kind == store.KindCodexCLI || kind == store.KindKiroCLI
}

func (s *State) paintAICLIAuth(page *settingsPage) {
	p, ok := s.aiSelectedProvider()
	if !ok || !store.IsCLIKind(p.Kind) {
		return
	}
	m := s.messages.AISettings
	status := m.CLIAuthUnknown
	switch s.ai.auth[p.ID] {
	case cli.AuthSignedOut:
		status = m.CLIAuthSignedOut
	case cli.AuthConfigured:
		status = m.CLIAuthConfigured
	case cli.AuthChecking:
		status = m.CLIAuthChecking
	case cli.AuthSigningIn:
		status = m.CLIAuthSigningIn
	case cli.AuthFailed:
		status = m.CLIAuthFailed
	case cli.AuthCanceled:
		if cli.LoginClearsCredentials(p.Kind) {
			status = m.CLIAuthCanceledCleared
		} else {
			status = m.CLIAuthCanceled
		}
	}
	page.group(m.CLIAuthTitle, func() {
		page.aiFrameAt(settingsCLIAuthAnchor, settingsRowHeight, p.Name, status, s.pal.muted, func() {
			// The authentication controls are actions, not flexible labels. If
			// they shrink with the card, the primary Sign in button disappears on
			// ordinary narrow windows; keep their intrinsic width and let the
			// status words wrap instead.
			ui.Row().Gap(8).Shrink(0).Children(func() {
				page.button(hitAICLIRecheck, m.CLIAuthRecheck, aiButtonOutline, s.ai.auth[p.ID] == cli.AuthChecking)
				if cliHasDeviceLogin(p.Kind) {
					page.button(hitAICLIDevice, m.CLIAuthDevice, aiButtonOutline, s.ai.login != nil)
				}
				page.button(hitAICLILogin, m.CLIAuthLogin, aiButtonPrimary, s.ai.login != nil)
			})
		})
	})
}
func (s *State) aiCLIError(message string) string {
	if !strings.HasPrefix(message, "cli:") {
		return message
	}
	m := s.messages.AISettings
	if diagnostic, ok := cli.ParseCompatibilityDiagnostic(message); ok {
		var reason string
		switch diagnostic.Reason {
		case "unavailable":
			reason = m.CLIErrCheckUnavailable
		case "invalid_output":
			reason = m.CLIErrCheckInvalid
		case "missing_capability":
			reason = fmt.Sprintf(m.CLIErrCapabilityFmt, diagnostic.Detail)
		case "not_applied":
			reason = fmt.Sprintf(m.CLIErrIsolationFmt, diagnostic.Detail)
		}
		if reason != "" {
			if diagnostic.Version == "" {
				diagnostic.Version = m.CLIVersionUnknown
			}
			name := strings.TrimSpace(diagnostic.Program + " " + diagnostic.Version)
			return fmt.Sprintf(m.CLIErrCompatibilityFmt, name, reason, diagnostic.Command)
		}
	}
	switch strings.TrimSpace(strings.TrimPrefix(message, "cli:")) {
	case "not_installed", "invalid_path", "node_required", "unsupported_launcher":
		return m.CLIErrInstall
	case "unsupported_version", "invalid_version", "unsafe_config_unverifiable":
		return m.CLIErrVersion
	case "login_required":
		return m.CLIErrLogin
	case "start_timeout":
		return m.CLIErrStartTimeout
	case "mcp_start_failed":
		return m.CLIErrMCPStart
	case "images_unsupported":
		return m.CLIErrImagesUnsupported
	case "model_discovery_failed":
		return m.CLIErrModels
	default:
		return fmt.Sprintf(m.CLIErrRunFmt, strings.TrimPrefix(message, "cli: "))
	}
}
