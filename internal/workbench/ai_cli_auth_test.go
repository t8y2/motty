package workbench

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"motty/internal/ai/agent"
	"motty/internal/ai/cli"
	"motty/internal/ai/store"
	"motty/internal/localshell"

	"github.com/vivaui/viva/gfx"
)

// TestCLILoginPrompt limits the sign-in action to providers with a built-in launcher.
func TestCLILoginPrompt(t *testing.T) {
	for _, kind := range []string{store.KindACP, store.KindKiroCLI} {
		state := &State{}
		run := &aiRun{providerID: "test", providerKind: kind}
		state.ai.run = run
		state.aiEvent(run, agent.Event{Kind: agent.EventError, Text: "cli: login_required"})
		if (state.ai.needLogin == run.providerID) != (kind == store.KindKiroCLI) {
			t.Fatalf("%s: login target = %q", kind, state.ai.needLogin)
		}
	}
}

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
// starts, so Motty must ask before launching it when credentials exist or
// their state is unknown.
func TestCodexLoginConfirmsBeforeClearingCredentials(t *testing.T) {
	for _, tc := range []struct {
		name   string
		auth   cli.AuthState
		device bool
		hit    gfx.ID
	}{
		{"configured", cli.AuthConfigured, false, hitAICLILogin},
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

// TestCLILoginStartsWithoutConfirmationWhenSafe guards both directions: a
// signed-out Codex user and providers whose login keeps credentials must go
// straight to the login terminal.
func TestCLILoginStartsWithoutConfirmationWhenSafe(t *testing.T) {
	for _, tc := range []struct {
		name string
		kind string
		auth cli.AuthState
	}{
		{"codex signed out", store.KindCodexCLI, cli.AuthSignedOut},
		{"other provider configured", store.KindClaudeCLI, cli.AuthConfigured},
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
