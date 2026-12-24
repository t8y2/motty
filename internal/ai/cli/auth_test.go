package cli

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestOfficialLoginCommandsUseSelectedExecutableAndNoShell(t *testing.T) {
	path, _ := os.Executable()
	for _, tc := range []struct {
		kind   string
		device bool
		want   []string
	}{
		{"claude-code-cli", false, []string{"auth", "login"}},
		{"codex-cli", false, []string{"login"}},
		{"codex-cli", true, []string{"login", "--device-auth"}},
		{"opencode-cli", false, []string{"auth", "login"}},
		{"qoder-cli", false, []string{"login"}},
		{"cursor-cli", false, []string{"login"}},
		{"antigravity-cli", false, []string{"login"}},
		{"kiro-cli", false, []string{"login"}},
		{"kiro-cli", true, []string{"login", "--use-device-flow"}},
		{"omp-cli", false, []string{"login"}},
		{"codebuddy-cli", false, nil},
	} {
		cmd, err := LoginCommand(tc.kind, path, tc.device)
		if err != nil || cmd.Program != path || !reflect.DeepEqual(cmd.Args, tc.want) {
			t.Fatal(tc.kind, cmd, err)
		}
	}
	if _, err := LoginCommand("opencode-cli", path, true); err == nil {
		t.Fatal("unsupported device flow")
	}
}
func TestOnlyCodexLoginClearsExistingCredentials(t *testing.T) {
	if !LoginClearsCredentials("codex-cli") {
		t.Fatal("Codex login must be treated as clearing existing credentials")
	}
	for _, kind := range []string{"claude-code-cli", "opencode-cli", "qoder-cli", "cursor-cli", "pi-cli", "codebuddy-cli", "antigravity-cli", "kiro-cli", "omp-cli"} {
		if LoginClearsCredentials(kind) {
			t.Fatalf("%s login does not clear credentials; asking before login would be noise", kind)
		}
	}
}

func TestHasStoredCredentialsChecksOnlyCodexAuthFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CODEX_HOME", dir)
	if HasStoredCredentials("codex-cli") {
		t.Fatal("empty CODEX_HOME reported credentials")
	}
	if err := os.WriteFile(filepath.Join(dir, "auth.json"), []byte(`{"token":"present"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if !HasStoredCredentials("codex-cli") {
		t.Fatal("present auth.json was not detected")
	}
	if HasStoredCredentials("claude-code-cli") {
		t.Fatal("only Codex credentials are checked")
	}
}

func TestAuthStatusClassificationDoesNotExposeDetails(t *testing.T) {
	tests := []struct {
		kind           string
		stdout, stderr string
		failed         bool
		want           AuthState
	}{
		{"claude-code-cli", `{"loggedIn":true,"email":"PRIVATE"}`, "", false, AuthConfigured},
		{"claude-code-cli", `{"loggedIn":false}`, "", true, AuthSignedOut},
		{"codex-cli", "", "Logged in using an API key - PRIVATE", false, AuthConfigured},
		{"codex-cli", "", "Not logged in", true, AuthSignedOut},
		{"codex-cli", "", "network failed", true, AuthUnknown},
		{"opencode-cli", "provider config exists", "", false, AuthUnknown},
		{"qoder-cli", `{"logged_in":true,"version":"1.1.89"}`, "", false, AuthConfigured},
		{"qoder-cli", `{"logged_in":false,"version":"1.1.89"}`, "", false, AuthSignedOut},
		{"qoder-cli", `not json`, "", true, AuthUnknown},
		{"cursor-cli", `{"status":"authenticated","isAuthenticated":true,"hasAccessToken":true}`, "", false, AuthConfigured},
		{"cursor-cli", `{"status":"unauthenticated","isAuthenticated":false}`, "", false, AuthSignedOut},
		{"cursor-cli", `not json`, "", true, AuthUnknown},
		{"antigravity-cli", "Signed in as user@example.com (Google OAuth).\n", "", false, AuthConfigured},
		{"antigravity-cli", "", "Error: not signed in; run 'agy login' to sign in\n", true, AuthSignedOut},
		{"antigravity-cli", "unexpected", "", true, AuthUnknown},
		{"kiro-cli", "{\"accountType\":\"IamIdentityCenter\",\"region\":\"us-east-1\"}\n\nProfile:\nDefault\n", "", false, AuthConfigured},
		{"kiro-cli", "", "error: Not logged in, please log in with kiro-cli login\n", true, AuthSignedOut},
		{"kiro-cli", "{\"accountType\":\"IamIdentityCenter\"}", "", true, AuthUnknown},
		{"kiro-cli", "{\"account\":null}\n", "", true, AuthSignedOut},
	}
	for _, tc := range tests {
		got := classifyAuth(tc.kind, []byte(tc.stdout), []byte(tc.stderr), tc.failed)
		if got != tc.want {
			t.Fatal(tc.kind, got, tc.want)
		}
	}
}

func TestOpenCodeAuthStatusClassification(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want AuthState
	}{
		{"configured", `[{"id":"opencode","name":"OpenCode","connections":[{"type":"credential","label":"Account"}]}]`, AuthConfigured},
		{"environment", `[{"id":"openai","name":"OpenAI","connections":[{"type":"env","name":"OPENAI_API_KEY"}]}]`, AuthConfigured},
		{"signed out", `[]`, AuthSignedOut},
		{"invalid", `not json`, AuthUnknown},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := classifyOpenCodeAuth([]byte(tc.raw)); got != tc.want {
				t.Fatalf("classifyOpenCodeAuth = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestLoginReservationSerializesAcrossWindows(t *testing.T) {
	path, _ := os.Executable()
	release, err := ReserveLogin("codex-cli", path)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if other, err := ReserveLogin("codex-cli", path); err == nil {
		other()
		t.Fatal("duplicate auth process allowed")
	}
	release()
	again, err := ReserveLogin("codex-cli", path)
	if err != nil {
		t.Fatal("reservation not released", err)
	}
	again()
}
