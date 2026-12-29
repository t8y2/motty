package workbench

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"motty/internal/ai/agent"
	"motty/internal/ai/cli"
	"motty/internal/ai/llm"
	"motty/internal/ai/store"
	"motty/internal/localshell"

	"github.com/vivaui/viva/gfx"
)

// aiCLILoginTestState prepares the AI settings page with one CLI provider
// whose executable is the test binary, so login commands resolve without
// running a real CLI. start replaces the login terminal's process launch.
func aiCLILoginTestState(t *testing.T, kind string, auth cli.AuthState, start func(localshell.Config) (Shell, error)) (*State, string) {
	t.Helper()
	// Keep Codex's real credential file out of the decision under test.
	t.Setenv("CODEX_HOME", t.TempDir())
	options := testOptions(t)
	options.CLIAuthStart = start
	state := newTestState(t, options)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	db, err := state.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	id := "p-" + kind
	if err := db.SaveProvider(store.Provider{ID: id, Name: kind, Kind: kind, CLIPath: exe, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()
	state.activeSection = sectionSettings
	state.settingsCategory = settingsAssistant
	state.previewSettingsTab(settingsTabAIProviders)
	state.ai.cfg.selected = id
	state.aiSetAuth(id, auth)
	return state, id
}

func testCLILoginStart(t *testing.T) (chan localshell.Config, func(localshell.Config) (Shell, error)) {
	t.Helper()
	started := make(chan localshell.Config, 1)
	return started, func(cfg localshell.Config) (Shell, error) {
		started <- cfg
		return nil, errors.New("test stop")
	}
}

// TestCodexLoginConfirmsBeforeClearingCredentials is the regression for #3487:
// Codex CLI clears and revokes an existing login as soon as `codex login`
// starts, so Motty must ask before launching it when credentials may exist.
// A signed-in status is checked again before any login instead (see
// TestSignInChecksAgainBeforeLoggingInWhenSignedIn).
func TestCodexLoginConfirmsBeforeClearingCredentials(t *testing.T) {
	for _, tc := range []struct {
		name   string
		auth   cli.AuthState
		device bool
		hit    gfx.ID
	}{
		{"unknown", cli.AuthUnknown, false, hitAICLILogin},
		{"unknown device", cli.AuthUnknown, true, hitAICLIDevice},
	} {
		t.Run(tc.name, func(t *testing.T) {
			started, start := testCLILoginStart(t)
			state, id := aiCLILoginTestState(t, store.KindCodexCLI, tc.auth, start)

			state.aiSettingsClick(tc.hit)
			if state.ai.cfg.dialog != aiDialogCLIConfirm {
				t.Fatalf("dialog = %v, want the credential-clear confirmation", state.ai.cfg.dialog)
			}
			if state.ai.login != nil {
				t.Fatal("login started before the user confirmed")
			}
			var canvas gfx.Canvas
			state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
			var texts []string
			for _, painted := range canvas.Texts() {
				texts = append(texts, painted.Value)
			}
			m := state.messages.AISettings
			if !contains(texts, m.CLIAuthReplaceTitle) || !contains(texts, m.CLIAuthReplaceConfirm) {
				t.Fatalf("confirmation dialog did not paint its title and action; texts: %q", texts)
			}
			select {
			case cfg := <-started:
				t.Fatalf("CLI started before confirmation: %v", cfg.Args)
			default:
			}

			// Canceling leaves the existing credentials and starts nothing.
			state.aiSettingsClick(hitAISetConfirmCancel)
			if state.ai.cfg.dialog != aiDialogNone || state.ai.login != nil {
				t.Fatalf("after cancel: dialog=%v login=%v", state.ai.cfg.dialog, state.ai.login != nil)
			}
			select {
			case cfg := <-started:
				t.Fatalf("canceled login started the CLI: %v", cfg.Args)
			default:
			}

			// Confirming runs the exact sign-in the button asked for.
			state.aiSettingsClick(tc.hit)
			state.aiSettingsClick(hitAISetConfirmAction)
			want := []string{"login"}
			if tc.device {
				want = []string{"login", "--device-auth"}
			}
			select {
			case cfg := <-started:
				if !reflect.DeepEqual(cfg.Args, want) {
					t.Fatalf("login args = %v, want %v", cfg.Args, want)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("confirmed login did not start")
			}
			pumpUntil(t, state, "login start failure to settle", func() bool { return state.ai.login == nil })
			if got := state.ai.auth[id]; got != cli.AuthFailed {
				t.Fatalf("auth after failed start = %q, want %q", got, cli.AuthFailed)
			}
		})
	}
}

// TestCodexLoginConfirmsWhenSignedOutStatusIsStale keeps the guard honest when
// CheckAuth last reported no login but the user signed in from a terminal
// afterward: the credential file is still present and would be cleared.
func TestCodexLoginConfirmsWhenSignedOutStatusIsStale(t *testing.T) {
	_, start := testCLILoginStart(t)
	state, _ := aiCLILoginTestState(t, store.KindCodexCLI, cli.AuthSignedOut, start)
	if err := os.WriteFile(filepath.Join(os.Getenv("CODEX_HOME"), "auth.json"), []byte(`{"token":"present"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	state.aiSettingsClick(hitAICLILogin)
	if state.ai.cfg.dialog != aiDialogCLIConfirm {
		t.Fatalf("dialog = %v, want confirmation for a present credential file", state.ai.cfg.dialog)
	}
	if state.ai.login != nil {
		t.Fatal("login started without confirming")
	}
	state.aiSettingsClick(hitAISetConfirmCancel)
}

// TestCodexSignInRecheckStillConfirms covers a stale signed-in status: the
// status is checked again, and once the CLI reports no login, a credential
// file left on disk still gets the clear confirmation before codex login runs.
func TestCodexSignInRecheckStillConfirms(t *testing.T) {
	fakeCLIAuth(t, cli.AuthSignedOut)
	started, start := testCLILoginStart(t)
	state, id := aiCLILoginTestState(t, store.KindCodexCLI, cli.AuthConfigured, start)
	if err := os.WriteFile(filepath.Join(os.Getenv("CODEX_HOME"), "auth.json"), []byte(`{"token":"present"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	state.aiSettingsClick(hitAICLILogin)
	pumpUntil(t, state, "the status check", func() bool { return state.ai.authChecks[id] == nil })
	if state.ai.cfg.dialog != aiDialogCLIConfirm {
		t.Fatalf("dialog = %v, want the credential-clear confirmation", state.ai.cfg.dialog)
	}
	select {
	case cfg := <-started:
		t.Fatalf("CLI started before confirmation: %v", cfg.Args)
	default:
	}
	state.aiSettingsClick(hitAISetConfirmCancel)
}

func TestCLIErrorMapsStartFailures(t *testing.T) {
	state := newTestState(t, testOptions(t))
	m := state.messages.AISettings
	for _, tc := range []struct {
		code string
		want string
	}{
		{"cli: start_timeout", m.CLIErrStartTimeout},
		{"cli: mcp_start_failed", m.CLIErrMCPStart},
	} {
		if got := state.aiCLIError(tc.code); got != tc.want {
			t.Errorf("aiCLIError(%q) = %q, want %q", tc.code, got, tc.want)
		}
	}
}

// fakeCLIAuth replaces the CLI status check with one that answers status and
// counts how often it ran, so no real CLI is started.
func fakeCLIAuth(t *testing.T, status cli.AuthState) *atomic.Int32 {
	t.Helper()
	var calls atomic.Int32
	old := aiCheckAuth
	aiCheckAuth = func(context.Context, string, string) (cli.AuthState, error) {
		calls.Add(1)
		return status, nil
	}
	t.Cleanup(func() { aiCheckAuth = old })
	return &calls
}

// TestLoginErrorOffersSignInOnlyWhenTheCLIIsSignedOut is the regression for a
// Kiro or Cursor turn that fails with a login error while the CLI is still
// signed in: after an update, the panel offered Sign in, and Kiro's login
// then refused because it was already logged in. The CLI's own status decides;
// a CLI that cannot report one (CodeBuddy, Pi, omp) keeps Sign in.
func TestLoginErrorOffersSignInUnlessTheCLIIsSignedIn(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status cli.AuthState
		want   bool
	}{
		{"still signed in", cli.AuthConfigured, false},
		{"signed out", cli.AuthSignedOut, true},
		{"status unknown", cli.AuthUnknown, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := fakeCLIAuth(t, tc.status)
			state, id := aiCLILoginTestState(t, store.KindKiroCLI, cli.AuthUnknown, nil)
			run := &aiRun{open: -1, providerID: id, cancel: func() {}}
			state.ai.run = run
			state.aiEvent(run, agent.Event{Kind: agent.EventError, Text: "cli: login_required"})
			pumpUntil(t, state, "the status check", func() bool { return state.ai.authChecks[id] == nil })
			if calls.Load() != 1 {
				t.Fatalf("status checks = %d, want 1", calls.Load())
			}
			if got := state.ai.needLogin == id; got != tc.want {
				t.Fatalf("Sign in offered = %v, want %v", got, tc.want)
			}
			if got := state.ai.auth[id]; got != tc.status {
				t.Fatalf("auth = %v, want %v", got, tc.status)
			}
		})
	}
}

// TestLoginErrorSurvivesANewerStatusCheck covers a second check for the same
// provider starting while the first is in flight, as when two conversations
// fail at once or the user clicks Check status: the newer check must still
// offer Sign in to the conversation that failed first.
func TestLoginErrorSurvivesANewerStatusCheck(t *testing.T) {
	release := make(chan struct{})
	var calls atomic.Int32
	old := aiCheckAuth
	aiCheckAuth = func(ctx context.Context, _, _ string) (cli.AuthState, error) {
		calls.Add(1)
		select {
		case <-release:
		case <-ctx.Done():
		}
		return cli.AuthSignedOut, nil
	}
	t.Cleanup(func() { aiCheckAuth = old })
	state, id := aiCLILoginTestState(t, store.KindKiroCLI, cli.AuthUnknown, nil)
	run := &aiRun{open: -1, providerID: id, cancel: func() {}}
	state.ai.run = run
	state.aiEvent(run, agent.Event{Kind: agent.EventError, Text: "cli: login_required"})
	p, _ := state.aiProviderByID(id)
	state.aiCheckCLIAuth(p)
	close(release)
	pumpUntil(t, state, "the status check", func() bool { return state.ai.authChecks[id] == nil })
	if calls.Load() != 2 {
		t.Fatalf("status checks = %d, want 2", calls.Load())
	}
	if state.ai.needLogin != id {
		t.Fatal("the newer check dropped the failed conversation's Sign in")
	}
}

// TestSignInChecksAgainBeforeLoggingInWhenSignedIn keeps Sign in from running
// a login the CLI refuses: a status of signed in, or one still being checked,
// is checked again first, and the login starts unless the CLI is signed in.
func TestSignInChecksAgainBeforeLoggingInWhenSignedIn(t *testing.T) {
	for _, tc := range []struct {
		name    string
		initial cli.AuthState
		status  cli.AuthState
		login   bool
	}{
		{"still signed in", cli.AuthConfigured, cli.AuthConfigured, false},
		{"signed out since", cli.AuthConfigured, cli.AuthSignedOut, true},
		{"status unknown since", cli.AuthConfigured, cli.AuthUnknown, true},
		{"clicked while checking, signed in", cli.AuthChecking, cli.AuthConfigured, false},
		{"clicked while checking, signed out", cli.AuthChecking, cli.AuthSignedOut, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := fakeCLIAuth(t, tc.status)
			started, start := testCLILoginStart(t)
			state, id := aiCLILoginTestState(t, store.KindKiroCLI, tc.initial, start)
			state.aiSettingsClick(hitAICLILogin)
			if state.ai.login != nil {
				t.Fatal("login started before the status was checked again")
			}
			pumpUntil(t, state, "the status check", func() bool { return state.ai.authChecks[id] == nil })
			if calls.Load() != 1 {
				t.Fatalf("status checks = %d, want 1", calls.Load())
			}
			if !tc.login {
				if state.ai.login != nil || state.ai.cfg.dialog == aiDialogCLILogin {
					t.Fatal("login started though the CLI is signed in")
				}
				if got := state.ai.auth[id]; got != cli.AuthConfigured {
					t.Fatalf("auth = %v, want configured", got)
				}
				return
			}
			select {
			case <-started:
			case <-time.After(10 * time.Second):
				t.Fatal("login did not start after the CLI reported no login")
			}
			pumpUntil(t, state, "login start failure to settle", func() bool { return state.ai.login == nil })
		})
	}
}

// TestCLILoginStartsWithoutConfirmationWhenSafe guards both directions: a
// signed-out Codex user and providers whose login keeps credentials must go
// straight to the login terminal. A signed-in status is checked again first
// (TestSignInChecksAgainBeforeLoggingInWhenSignedIn).
func TestCLILoginStartsWithoutConfirmationWhenSafe(t *testing.T) {
	for _, tc := range []struct {
		name string
		kind string
		auth cli.AuthState
	}{
		{"codex signed out", store.KindCodexCLI, cli.AuthSignedOut},
		{"other provider status unknown", store.KindClaudeCLI, cli.AuthUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, start := testCLILoginStart(t)
			state, _ := aiCLILoginTestState(t, tc.kind, tc.auth, start)
			state.aiSettingsClick(hitAICLILogin)
			if state.ai.cfg.dialog != aiDialogCLILogin {
				t.Fatalf("dialog = %v, want the login terminal", state.ai.cfg.dialog)
			}
			if state.ai.login == nil {
				t.Fatal("login did not start")
			}
			pumpUntil(t, state, "login start failure to settle", func() bool { return state.ai.login == nil })
		})
	}
}

func TestCLILoginCheckCannotReplaceProviderForm(t *testing.T) {
	fakeCLIAuth(t, cli.AuthSignedOut)
	_, start := testCLILoginStart(t)
	s, id := aiCLILoginTestState(t, store.KindKiroCLI, cli.AuthConfigured, start)
	s.aiSettingsClick(hitAICLILogin)
	s.aiSettingsClick(hitAISetProviderAdd)
	s.ai.cfg.name.Insert("new provider")
	pumpUntil(t, s, "login check", func() bool { return s.ai.authChecks[id] == nil })
	if s.ai.login != nil || s.ai.cfg.dialog != aiDialogProvider || s.ai.cfg.name.String() != "new provider" {
		t.Fatal("a delayed login replaced the provider draft")
	}
}

func TestCLILoginCheckExpiresOnNavigation(t *testing.T) {
	fakeCLIAuth(t, cli.AuthSignedOut)
	_, start := testCLILoginStart(t)
	s, id := aiCLILoginTestState(t, store.KindKiroCLI, cli.AuthConfigured, start)
	s.aiSettingsClick(hitAICLIDevice)
	s.selectSettingsTab(settingsTabAIBehavior)
	s.selectSettingsTab(settingsTabAIProviders)
	pumpUntil(t, s, "login check", func() bool { return s.ai.authChecks[id] == nil })
	if s.ai.login != nil || s.ai.cfg.dialog != aiDialogNone || s.ai.auth[id] != cli.AuthSignedOut {
		t.Fatal("returning to the provider should update the status without starting login")
	}
}

func TestLoginErrorExpiresOnNextTurn(t *testing.T) {
	s, id := aiCLILoginTestState(t, store.KindKiroCLI, cli.AuthUnknown, nil)
	wait := make(chan struct{})
	old := aiCheckAuth
	aiCheckAuth = func(ctx context.Context, _, _ string) (cli.AuthState, error) {
		select {
		case <-ctx.Done():
		case <-wait:
		}
		return cli.AuthSignedOut, nil
	}
	t.Cleanup(func() { aiCheckAuth = old })
	s.options.AIProvider = func(store.Provider) llm.Provider { return quietModel{"success"} }
	s.aiConfirmLoginRequired(s.ai.selected, id)
	s.ai.input.Insert("try again")
	if !s.aiSend() {
		close(wait)
		t.Fatal("send", s.ai.notice)
	}
	pumpUntil(t, s, "new turn", func() bool { return s.ai.run == nil })
	close(wait)
	pumpUntil(t, s, "login check", func() bool { return s.ai.authChecks[id] == nil })
	if len(s.ai.items) == 0 || s.ai.items[len(s.ai.items)-1].text != "success" || s.ai.needLogin != "" {
		t.Fatal("the old sign-in prompt must not reappear after a successful turn")
	}
}
