package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"motty/internal/ai/store"
)

type AuthState string

const (
	AuthUnknown    AuthState = "unknown"
	AuthSignedOut  AuthState = "signed_out"
	AuthConfigured AuthState = "configured"
	AuthChecking   AuthState = "checking"
	AuthSigningIn  AuthState = "signing_in"
	AuthFailed     AuthState = "failed"
	AuthCanceled   AuthState = "canceled"
)

// AuthCommand is an explicit user-initiated local operation, not an AI tool.
type AuthCommand struct {
	Program string
	Args    []string
}

var loginReservations = struct {
	sync.Mutex
	active map[string]bool
}{active: make(map[string]bool)}

// ReserveLogin serializes official auth operations across windows sharing a
// CLI home. The returned release is idempotent, including stale completions.
func ReserveLogin(kind, path string) (func(), error) {
	c, err := resolve(kind, path)
	if err != nil {
		return nil, err
	}
	program := c.program
	if canonical, err := filepath.EvalSymlinks(program); err == nil {
		program = canonical
	}
	key := jsonString([]string{kind, program, jsonString(c.args), os.Getenv("HOME"), os.Getenv("CODEX_HOME"), os.Getenv("CLAUDE_CONFIG_DIR"), os.Getenv("QODER_CONFIG_DIR"), os.Getenv("XDG_CONFIG_HOME"), os.Getenv("XDG_DATA_HOME")})
	loginReservations.Lock()
	defer loginReservations.Unlock()
	if loginReservations.active[key] {
		return nil, errors.New("cli: login_in_progress")
	}
	loginReservations.active[key] = true
	var once sync.Once
	return func() {
		once.Do(func() { loginReservations.Lock(); delete(loginReservations.active, key); loginReservations.Unlock() })
	}, nil
}

func LoginCommand(kind, path string, device bool) (AuthCommand, error) {
	c, err := resolve(kind, path)
	if err != nil {
		return AuthCommand{}, err
	}
	args := []string{"auth", "login"}
	if kind == store.KindCodexCLI || kind == store.KindQoderCLI || kind == store.KindCursorCLI || kind == store.KindAntigravityCLI || kind == store.KindKiroCLI || kind == store.KindOmpCLI {
		// omp's login picks a provider interactively when none is named.
		args = []string{"login"}
	}
	if device {
		switch kind {
		case store.KindCodexCLI:
			args = append(args, "--device-auth")
		case store.KindKiroCLI:
			args = append(args, "--use-device-flow")
		default:
			return AuthCommand{}, errors.New("cli: unsupported_auth")
		}
	}
	if kind == store.KindPiCLI || kind == store.KindCodeBuddyCLI {
		// Pi's `auth login` requires a provider on the command line, and
		// CodeBuddy has no login subcommand: both sign in from their own
		// interface. Starting the CLI opens that UI, so the embedded terminal
		// can run /login.
		args = nil
	}
	return AuthCommand{Program: c.program, Args: append(c.args, args...)}, nil
}

// LoginClearsCredentials reports whether starting the CLI's official login
// deletes the account's existing credentials and tries to revoke the token
// before the new authorization completes. Codex CLI does this in both the
// browser and device-code flows, so an unfinished login still signs the user
// out; callers must not start it without confirming with the user.
func LoginClearsCredentials(kind string) bool {
	return kind == store.KindCodexCLI
}

// HasStoredCredentials reports whether a login-clearing CLI has its local
// credential file on disk. A cached CheckAuth result can go stale when the
// user signs in from another terminal; the file itself is current. Only its
// presence is checked, never its contents.
func HasStoredCredentials(kind string) bool {
	if kind != store.KindCodexCLI {
		return false
	}
	dir := os.Getenv("CODEX_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return false
		}
		dir = filepath.Join(home, ".codex")
	}
	info, err := os.Stat(filepath.Join(dir, "auth.json"))
	return err == nil && !info.IsDir() && info.Size() > 0
}

func CheckAuth(parent context.Context, kind, path string) (AuthState, error) {
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	c, err := resolve(kind, path)
	if err != nil {
		return AuthUnknown, err
	}
	switch kind {
	case store.KindClaudeCLI:
		c.args = append(c.args, "auth", "status", "--json")
	case store.KindCodexCLI:
		c.args = append(c.args, "login", "status")
	case store.KindQoderCLI:
		c.args = append(c.args, "status", "-o", "json")
	case store.KindCursorCLI:
		// Read the user's real login: status only inspects credentials and runs
		// no tools, so it needs no private runtime.
		c.args = append(c.args, "status", "--format", "json")
	case store.KindAntigravityCLI:
		c.args = append(c.args, "login", "--status")
	case store.KindKiroCLI:
		c.args = append(c.args, "whoami", "--format", "json")
	case store.KindOpenCodeCLI:
		if err := probe(ctx, kind, &c); err != nil {
			return AuthUnknown, err
		}
		if c.flavor != openCodeV2 {
			return AuthUnknown, nil
		}
		c.args = append(c.args, "--standalone", "auth", "list", "--format", "json")
		c.env = append(c.env, "OPENCODE_CONFIG_CONTENT={}", "OPENCODE_DISABLE_PROJECT_CONFIG=1",
			"OPENCODE_DISABLE_CLAUDE_CODE=1", "OPENCODE_DISABLE_AUTOUPDATE=1")
	case store.KindCodeBuddyCLI:
		// CodeBuddy reports its account only inside a session and has no status
		// subcommand; its interactive /login is the source of truth.
		return AuthUnknown, nil
	case store.KindPiCLI, store.KindOmpCLI:
		// Pi and omp check credentials for a named provider, and this provider
		// entry selects only "default", so there is no account state to report.
		return AuthUnknown, nil
	default:
		return AuthUnknown, errors.New("cli: unsupported_provider")
	}
	out := &boundedWriter{limit: 1 << 20, strict: true, cancel: cancel}
	stderr, err := runCommand(ctx, c, out)
	if ctx.Err() != nil {
		return AuthUnknown, ctx.Err()
	}
	if err != nil && err.Error() == "cli: login_required" {
		return AuthSignedOut, nil
	}
	state := classifyAuth(kind, out.data, stderr, err != nil)
	return state, nil
}

func classifyAuth(kind string, stdout, stderr []byte, failed bool) AuthState {
	if kind == store.KindOpenCodeCLI {
		if failed {
			return AuthUnknown
		}
		return classifyOpenCodeAuth(stdout)
	}
	if kind == store.KindClaudeCLI {
		var status struct {
			LoggedIn *bool `json:"loggedIn"`
		}
		if json.Unmarshal(stdout, &status) == nil && status.LoggedIn != nil {
			if *status.LoggedIn && !failed {
				return AuthConfigured
			}
			if !*status.LoggedIn {
				return AuthSignedOut
			}
		}
	}
	if kind == store.KindCodexCLI {
		text := strings.ToLower(string(stdout) + string(stderr))
		if strings.Contains(text, "not logged in") {
			return AuthSignedOut
		}
		if !failed && strings.Contains(text, "logged in using") {
			return AuthConfigured
		}
	}
	if kind == store.KindQoderCLI {
		var status struct {
			LoggedIn *bool `json:"logged_in"`
		}
		if json.Unmarshal(stdout, &status) == nil && status.LoggedIn != nil {
			if *status.LoggedIn && !failed {
				return AuthConfigured
			}
			if !*status.LoggedIn {
				return AuthSignedOut
			}
		}
	}
	if kind == store.KindCursorCLI {
		var status struct {
			Authenticated *bool  `json:"isAuthenticated"`
			Status        string `json:"status"`
		}
		if json.Unmarshal(stdout, &status) == nil {
			if status.Authenticated != nil {
				if *status.Authenticated && !failed {
					return AuthConfigured
				}
				if !*status.Authenticated {
					return AuthSignedOut
				}
			}
			if strings.EqualFold(status.Status, "authenticated") && !failed {
				return AuthConfigured
			}
		}
	}
	if kind == store.KindKiroCLI {
		// whoami prints the account as JSON, followed by the profile in
		// plain text; signed out, it says so and fails.
		// Signed out, it prints {"account":null} and fails.
		var account map[string]json.RawMessage
		if start := strings.IndexByte(string(stdout), '{'); start >= 0 {
			decoder := json.NewDecoder(strings.NewReader(string(stdout[start:])))
			if decoder.Decode(&account) == nil {
				var kind string
				if json.Unmarshal(account["accountType"], &kind) == nil && kind != "" && !failed {
					return AuthConfigured
				}
				if raw, ok := account["account"]; ok && string(raw) == "null" {
					return AuthSignedOut
				}
			}
		}
		if strings.Contains(strings.ToLower(string(stdout)+string(stderr)), "not logged in") {
			return AuthSignedOut
		}
	}
	if kind == store.KindAntigravityCLI {
		text := strings.ToLower(string(stdout) + string(stderr))
		if strings.Contains(text, "not signed in") {
			return AuthSignedOut
		}
		if !failed && strings.Contains(text, "signed in as") {
			return AuthConfigured
		}
	}
	return AuthUnknown
}

func classifyOpenCodeAuth(raw []byte) AuthState {
	var integrations []struct {
		Connections []json.RawMessage `json:"connections"`
	}
	if json.Unmarshal(raw, &integrations) != nil {
		return AuthUnknown
	}
	for _, integration := range integrations {
		if len(integration.Connections) > 0 {
			return AuthConfigured
		}
	}
	return AuthSignedOut
}
